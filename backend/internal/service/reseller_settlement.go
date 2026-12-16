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
func previewReseller(ctx context.Context, tx *sql.Tx, a ResellerAccess, cutoff string) (map[string]any, error) {
	if cutoff != "" {
		_, err := time.Parse(time.DateOnly, cutoff)
		if err != nil || cutoff >= time.Now().In(time.FixedZone("北京时间", 8*3600)).Format(time.DateOnly) {
			return nil, resellerInvalid("请选择昨天或更早的完整自然日")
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
        AND NOT EXISTS(SELECT 1 FROM reseller_settlement_items i WHERE i.usage_id=l.id)
    )
    INSERT INTO reseller_settlements(reseller_id,actor_id,cutoff,snapshot,revision,amount,exact_amount,
           spend,users_count,groups_count,requests,first_day,last_day)
    SELECT $1,$2,nullif($3,'')::date,pg_current_snapshot(),p.revision,round(p.settled_exact+x.earned,8)-p.paid,
           x.earned,x.spent,x.users_count,x.groups_count,x.n,x.lo,x.hi
    FROM pending x JOIN reseller_profiles p ON p.reseller_id=$1 WHERE x.n>0
    RETURNING id,amount,spend,users_count,groups_count,requests,first_day::text,last_day::text`,
		a.ResellerID, a.ActorID, cutoff).Scan(&id, &amount, &spend, &users, &groups, &requests, &first, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, resellerInvalid("该范围内没有待结算收益")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "amount": amount, "spend": spend, "users_count": users, "groups_count": groups, "requests": requests, "first_day": first, "last_day": last}, nil
}

func settleReseller(ctx context.Context, tx *sql.Tx, a ResellerAccess, id int64) error {
	var amount decimal.Decimal
	var count int64
	err := tx.QueryRowContext(ctx, `UPDATE reseller_profiles p SET revision=p.revision+1,paid=p.paid+s.amount,
        settled_exact=p.settled_exact+s.exact_amount FROM reseller_settlements s
        WHERE s.id=$1 AND p.reseller_id=$2 AND s.reseller_id=p.reseller_id AND s.actor_id=$3
        AND s.revision=p.revision AND s.confirmed_at IS NULL
        RETURNING s.amount,s.requests`, id, a.ResellerID, a.ActorID).Scan(&amount, &count)
	if errors.Is(err, sql.ErrNoRows) {
		return resellerInvalid("预览已失效或已结算，请重新预览")
	}
	if err != nil {
		return err
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO reseller_settlement_items(settlement_id,usage_id)
        SELECT s.id,l.id FROM reseller_settlements s JOIN reseller_usage_ledger l ON l.reseller_id=s.reseller_id
        WHERE s.id=$1 AND l.earning>0 AND (s.cutoff IS NULL OR l.day<=s.cutoff)
        AND pg_visible_in_snapshot(l.booked_xid,s.snapshot)
        AND NOT EXISTS (SELECT 1 FROM reseller_settlement_items i WHERE i.usage_id=l.id)`, id)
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
