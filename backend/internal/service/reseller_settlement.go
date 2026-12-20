package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

// 预览与确认使用同一份事务可见性快照。单纯保存最大流水号会混入先取号、后提交的请求。
func previewReseller(ctx context.Context, tx *sql.Tx, a ResellerAccess, in ResellerChange) (map[string]any, error) {
	cutoff := in.Cutoff
	if cutoff != "" {
		_, err := time.Parse(time.DateOnly, cutoff)
		if err != nil || cutoff >= time.Now().In(time.FixedZone("北京时间", 8*3600)).Format(time.DateOnly) {
			return nil, resellerInvalid("请选择昨天或更早的完整自然日")
		}
	}
	if in.BindingID != 0 {
		var ok int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM reseller_bindings
            WHERE id=$1 AND reseller_id=$2 AND user_id=$3 AND ended_at IS NULL FOR SHARE`,
			in.BindingID, a.ResellerID, in.UserID).Scan(&ok)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, resellerInvalid("用户绑定关系已变化，请刷新后重新预览")
		}
		if err != nil {
			return nil, err
		}
	}
	var id, users, groups, requests int64
	var first, last string
	var amount, spend decimal.Decimal
	err := tx.QueryRowContext(ctx, `WITH pending AS (
        SELECT min(l.day) lo,max(l.day) hi,count(*) n,sum(l.earning) earned,sum(l.amount) spent,
               count(DISTINCT user_id) users_count,count(DISTINCT group_id) groups_count
        FROM reseller_usage_ledger l
        WHERE l.reseller_id=$1 AND l.earning>0 AND (nullif($3,'') IS NULL OR l.day<=nullif($3,'')::date)
        AND ($4::bigint=0 OR (l.binding_id=$4 AND l.user_id=$5))
        AND NOT EXISTS(SELECT 1 FROM reseller_settlement_items i WHERE i.usage_id=l.id)
    )
    , member_totals AS (
        SELECT coalesce(sum(exact_amount),0) settled_exact,coalesce(sum(amount),0) paid
        FROM reseller_settlements WHERE reseller_id=$1 AND binding_id=$4 AND confirmed_at IS NOT NULL
    )
    INSERT INTO reseller_settlements(reseller_id,actor_id,cutoff,snapshot,revision,amount,exact_amount,
           spend,users_count,groups_count,requests,first_day,last_day,binding_id)
    SELECT $1,$2,nullif($3,'')::date,pg_current_snapshot(),p.revision,
           CASE WHEN $4<>0 THEN round(m.settled_exact+x.earned,8)-m.paid
                ELSE round(p.settled_exact+x.earned,8)-p.paid END,
           x.earned,x.spent,x.users_count,x.groups_count,x.n,x.lo,x.hi,nullif($4,0)
    FROM pending x JOIN reseller_profiles p ON p.reseller_id=$1 CROSS JOIN member_totals m WHERE x.n>0
    RETURNING id,amount,spend,users_count,groups_count,requests,first_day::text,last_day::text`,
		a.ResellerID, a.ActorID, cutoff, in.BindingID, in.UserID).Scan(&id, &amount, &spend, &users, &groups, &requests, &first, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, resellerInvalid("该范围内没有待结算收益")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "amount": amount, "spend": spend, "users_count": users, "groups_count": groups, "requests": requests, "first_day": first, "last_day": last}, nil
}

func settleReseller(ctx context.Context, tx *sql.Tx, a ResellerAccess, id int64, member bool) error {
	// 与转绑、解绑互斥。目标只从预览单读取，先锁绑定再更新代理余额。
	var userID int64
	if member {
		err := tx.QueryRowContext(ctx, `SELECT b.user_id FROM reseller_settlements s
            JOIN reseller_bindings b ON b.id=s.binding_id AND b.reseller_id=s.reseller_id
            WHERE s.id=$1 AND s.reseller_id=$2 AND s.actor_id=$3 AND b.ended_at IS NULL
            FOR SHARE OF b`, id, a.ResellerID, a.ActorID).Scan(&userID)
		if errors.Is(err, sql.ErrNoRows) {
			return resellerInvalid("结算单或用户绑定已失效，请刷新后重新预览")
		}
		if err != nil {
			return err
		}
	}
	var amount decimal.Decimal
	var count int64
	err := tx.QueryRowContext(ctx, `UPDATE reseller_profiles p SET revision=p.revision+1,paid=p.paid+s.amount,
        settled_exact=p.settled_exact+s.exact_amount FROM reseller_settlements s
        WHERE s.id=$1 AND p.reseller_id=$2 AND s.reseller_id=p.reseller_id AND s.actor_id=$3
        AND s.revision=p.revision AND s.confirmed_at IS NULL AND (s.binding_id IS NOT NULL)=$4
        RETURNING s.amount,s.requests`, id, a.ResellerID, a.ActorID, member).Scan(&amount, &count)
	if errors.Is(err, sql.ErrNoRows) {
		return resellerInvalid("预览已失效或已结算，请重新预览")
	}
	if err != nil {
		return err
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO reseller_settlement_items(settlement_id,usage_id)
        SELECT s.id,l.id FROM reseller_settlements s JOIN reseller_usage_ledger l ON l.reseller_id=s.reseller_id
        WHERE s.id=$1 AND l.earning>0 AND (s.cutoff IS NULL OR l.day<=s.cutoff)
        AND (s.binding_id IS NULL OR (l.binding_id=s.binding_id AND l.user_id=$2))
        AND pg_visible_in_snapshot(l.booked_xid,s.snapshot)
        AND NOT EXISTS (SELECT 1 FROM reseller_settlement_items i WHERE i.usage_id=l.id)`, id, userID)
	if err != nil {
		return err
	}
	if n, e := r.RowsAffected(); e != nil || n != count {
		return resellerInvalid("结算明细与预览不一致，已取消入账")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE reseller_settlements SET confirmed_at=clock_timestamp() WHERE id=$1`, id); err != nil {
		return err
	}
	return writeResellerFunds(ctx, tx, a, amount, "settlement", nil, nil, nil, fmt.Sprintf("结算单 #%d", id))
}
