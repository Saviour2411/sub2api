package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

func validateResellerSettlement(action string, in ResellerChange) error {
	if action == "settle" || action == "member-settle" {
		if in.SettlementID <= 0 || in.UserID != 0 || in.BindingID != 0 || in.Cutoff != "" {
			return resellerInvalid("请使用预览生成的结算单确认")
		}
		return nil
	}
	if action == "member-preview" {
		if in.UserID <= 0 || in.BindingID <= 0 {
			return resellerInvalid("请选择当前绑定的用户")
		}
	} else if in.UserID != 0 || in.BindingID != 0 {
		return resellerInvalid("整体结算不能指定用户")
	}
	if in.Cutoff != "" {
		_, err := time.Parse(time.DateOnly, in.Cutoff)
		if err != nil || in.Cutoff >= time.Now().In(time.FixedZone("北京时间", 8*3600)).Format(time.DateOnly) {
			return resellerInvalid("请选择昨天或更早的完整自然日")
		}
	}
	return nil
}

func runResellerSettlement(ctx context.Context, tx *sql.Tx, a ResellerAccess, action string, in ResellerChange, op int64) (map[string]any, error) {
	if action == "preview" || action == "member-preview" {
		result, err := previewReseller(ctx, tx, a, in)
		if err != nil {
			return nil, err
		}
		return result, lockSettlementScope(ctx, tx, a, in.BindingID, in.UserID)
	}
	err := settleReseller(ctx, tx, a, in.SettlementID, action == "member-settle")
	return map[string]any{"operation_id": op}, err
}

// 聚合和写明细期间不锁 users 或绑定。提交前再次校验并短暂锁定，防止撤权、转绑与入账交错。
func lockSettlementScope(ctx context.Context, tx *sql.Tx, a ResellerAccess, binding, user int64) error {
	if _, err := a.checkChange(ctx, tx, true); err != nil || binding == 0 {
		return err
	}
	var ok int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM reseller_bindings
		WHERE id=$1 AND reseller_id=$2 AND user_id=$3 AND ended_at IS NULL FOR SHARE`,
		binding, a.ResellerID, user).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return resellerInvalid("用户绑定关系已变化，请刷新后重新预览")
	}
	return err
}

// 预览与确认使用同一份事务可见性快照。单纯保存最大流水号会混入先取号、后提交的请求。
func previewReseller(ctx context.Context, tx *sql.Tx, a ResellerAccess, in ResellerChange) (map[string]any, error) {
	var id, users, groups, requests int64
	var first, last string
	var amount, spend decimal.Decimal
	// 绑定只限制本单流水。按代理累计精确收益统一舍入，避免跨用户拆单重复进位。
	err := tx.QueryRowContext(ctx, `WITH pending AS (
        SELECT min(l.day) lo,max(l.day) hi,count(*) n,sum(l.earning) earned,sum(l.amount) spent,
               count(DISTINCT user_id) users_count,count(DISTINCT group_id) groups_count
        FROM reseller_usage_ledger l
        WHERE l.reseller_id=$1 AND l.earning>0 AND (nullif($3,'') IS NULL OR l.day<=nullif($3,'')::date)
        AND ($4::bigint=0 OR (l.binding_id=$4 AND l.user_id=$5))
        AND NOT EXISTS(SELECT 1 FROM reseller_settlement_items i WHERE i.usage_id=l.id)
    )
    INSERT INTO reseller_settlements(reseller_id,actor_id,cutoff,snapshot,revision,amount,exact_amount,
           spend,users_count,groups_count,requests,first_day,last_day,binding_id)
    SELECT $1,$2,nullif($3,'')::date,pg_current_snapshot(),p.revision,round(p.settled_exact+x.earned,8)-p.paid,
           x.earned,x.spent,x.users_count,x.groups_count,x.n,x.lo,x.hi,nullif($4,0)
    FROM pending x JOIN reseller_profiles p ON p.reseller_id=$1 WHERE x.n>0
    RETURNING id,amount,spend,users_count,groups_count,requests,first_day::text,last_day::text`,
		a.ResellerID, a.ActorID, in.Cutoff, in.BindingID, in.UserID).Scan(&id, &amount, &spend, &users, &groups, &requests, &first, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, resellerInvalid("该范围内没有待结算收益")
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "amount": amount, "spend": spend, "users_count": users, "groups_count": groups, "requests": requests, "first_day": first, "last_day": last}, nil
}

func settleReseller(ctx context.Context, tx *sql.Tx, a ResellerAccess, id int64, member bool) error {
	var binding, user, count int64
	var first, last string
	err := tx.QueryRowContext(ctx, `SELECT coalesce(s.binding_id,0),coalesce(b.user_id,0),s.requests,s.first_day::text,s.last_day::text
		FROM reseller_settlements s JOIN reseller_profiles p USING(reseller_id)
		LEFT JOIN reseller_bindings b ON b.id=s.binding_id AND b.reseller_id=s.reseller_id AND b.ended_at IS NULL
		WHERE s.id=$1 AND s.reseller_id=$2 AND s.actor_id=$3 AND s.confirmed_at IS NULL
		AND s.revision=p.revision AND (s.binding_id IS NOT NULL)=$4 AND (NOT $4 OR b.id IS NOT NULL)`,
		id, a.ResellerID, a.ActorID, member).Scan(&binding, &user, &count, &first, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return resellerInvalid("预览已失效或已结算，请重新预览")
	}
	if err != nil {
		return err
	}

	// 以流水主键翻页，限制每条语句积累的外键检查。分批不分事务，明细、余额与审计一起提交。
	const batchSize = 20000
	var after, written int64
	for {
		var n int64
		err = tx.QueryRowContext(ctx, `WITH inserted AS (
			INSERT INTO reseller_settlement_items(settlement_id,usage_id)
			SELECT $1,l.id FROM reseller_usage_ledger l
			WHERE l.reseller_id=$2 AND l.earning>0 AND l.day BETWEEN $5::date AND $6::date
			AND ($7::bigint=0 OR (l.binding_id=$7 AND l.user_id=$8))
			AND pg_visible_in_snapshot(l.booked_xid,(SELECT snapshot FROM reseller_settlements WHERE id=$1)) AND l.id>$3
			AND NOT EXISTS (SELECT 1 FROM reseller_settlement_items i WHERE i.usage_id=l.id AND i.usage_id>$3)
			ORDER BY l.id LIMIT $4 RETURNING usage_id
		) SELECT count(*),coalesce(max(usage_id),0) FROM inserted`, id, a.ResellerID, after, batchSize, first, last, binding, user).Scan(&n, &after)
		if err != nil {
			return err
		}
		written += n
		if n < batchSize {
			break
		}
	}
	if written != count {
		return resellerInvalid("结算明细与预览不一致，已取消入账")
	}
	if err = lockSettlementScope(ctx, tx, a, binding, user); err != nil {
		return err
	}
	var amount decimal.Decimal
	err = tx.QueryRowContext(ctx, `UPDATE reseller_profiles p SET revision=p.revision+1,paid=p.paid+s.amount,
		settled_exact=p.settled_exact+s.exact_amount FROM reseller_settlements s
		WHERE s.id=$1 AND p.reseller_id=$2 AND s.reseller_id=p.reseller_id AND s.actor_id=$3
		AND s.revision=p.revision AND s.confirmed_at IS NULL AND (s.binding_id IS NOT NULL)=$4
		RETURNING s.amount`, id, a.ResellerID, a.ActorID, member).Scan(&amount)
	if errors.Is(err, sql.ErrNoRows) {
		return resellerInvalid("预览已失效或已结算，请重新预览")
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE reseller_settlements SET confirmed_at=clock_timestamp() WHERE id=$1`, id); err != nil {
		return err
	}
	return writeResellerFunds(ctx, tx, a, amount, "settlement", nil, nil, nil, fmt.Sprintf("结算单 #%d", id))
}
