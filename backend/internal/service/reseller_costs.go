package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/shopspring/decimal"
)

// 全局成本按分组增量保存。提交时比较管理员打开页面时的旧价，避免覆盖他人的调价。
func configureGlobalCosts(ctx context.Context, tx *sql.Tx, in ResellerChange, repriced map[int64]struct{}) (int64, error) {
	if len(in.Costs) == 0 || len(in.Costs) != len(in.PreviousCosts) {
		return 0, resellerInvalid("请提交变更分组的原成本和新成本")
	}
	var adjusted int64
	var raised []int64
	for _, gid := range slices.Sorted(maps.Keys(in.Costs)) {
		var ceiling decimal.Decimal
		var old decimal.NullDecimal
		err := tx.QueryRowContext(ctx, `SELECT g.rate_multiplier,c.cost FROM groups g
            LEFT JOIN reseller_global_costs c ON c.group_id=g.id
            WHERE g.id=$1 AND g.deleted_at IS NULL AND g.subscription_type='standard'
            FOR SHARE OF g`, gid).Scan(&ceiling, &old)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, resellerInvalid(fmt.Sprintf("余额分组 #%d 不存在", gid))
		}
		if err != nil {
			return 0, err
		}
		prev, ok := in.PreviousCosts[gid]
		if !ok || !sameResellerCost(prev, old) {
			return 0, resellerInvalid(fmt.Sprintf("分组 #%d 全局成本已变更，请刷新后重试", gid))
		}
		raw := in.Costs[gid]
		if raw == "" {
			// 删除仅级联到明确选择跟随的分组。下次重新配置时需要重新选择。
			if _, err = tx.ExecContext(ctx, "DELETE FROM reseller_global_costs WHERE group_id=$1", gid); err != nil {
				return 0, err
			}
			continue
		}
		cost, err := resellerNumber(raw, 4, "999999.9999")
		if err != nil || cost.IsNegative() || cost.GreaterThan(ceiling) {
			return 0, resellerInvalid(fmt.Sprintf("分组 #%d 成本应为 0～%s，最多四位小数", gid, ceiling))
		}
		if old.Valid && cost.Equal(old.Decimal) {
			continue
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO reseller_global_costs(group_id,cost) VALUES($1,$2)
            ON CONFLICT(group_id) DO UPDATE SET cost=excluded.cost`, gid, cost); err != nil {
			return 0, err
		}
		if !old.Valid || !cost.GreaterThan(old.Decimal) {
			continue
		}
		// 也处理暂时停用或尚未获准使用的分组，避免将来恢复时留下低于成本的价格。保留独立 RPM 和权限。
		rows, err := tx.QueryContext(ctx, `UPDATE user_group_rate_multipliers r
            SET rate_multiplier=$2,updated_at=now()
            FROM reseller_bindings b JOIN reseller_group_costs c ON c.reseller_id=b.reseller_id
            WHERE b.ended_at IS NULL AND c.global_group_id=$1
              AND r.user_id=b.user_id AND r.group_id=$1 AND r.rate_multiplier<$2
            RETURNING r.user_id`, gid, cost)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var uid int64
			if err = rows.Scan(&uid); err != nil {
				_ = rows.Close()
				return 0, err
			}
			repriced[uid] = struct{}{}
			adjusted++
		}
		if err = rows.Err(); err != nil {
			return 0, err
		}
		raised = append(raised, gid)
	}
	// 即使本次没有低价行，也与管理端并发修改用户专属价、权限的延迟校验串行核对。
	for _, gid := range raised {
		if _, err := tx.ExecContext(ctx, "SELECT reseller_validate_rates(NULL,$1,NULL)", gid); err != nil {
			return 0, err
		}
	}
	return adjusted, nil
}

func sameResellerCost(input string, old decimal.NullDecimal) bool {
	if !old.Valid {
		return input == ""
	}
	n, err := resellerNumber(input, 4, "999999.9999")
	return err == nil && n.Equal(old.Decimal)
}
