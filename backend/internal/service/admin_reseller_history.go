package service

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/shopspring/decimal"
)

const (
	BalanceHistoryResellerGrant   = "reseller_grant"
	BalanceHistoryResellerRecover = "reseller_recover"
)

type UserBalanceHistory struct {
	Items                  []BalanceHistoryEntry
	Total                  int64
	TotalRecharged         float64
	TotalResellerGranted   decimal.Decimal
	TotalResellerRecovered decimal.Decimal
}

// 只在管理员余额历史附带代理信息，不改变普通用户的兑换记录。
type BalanceHistoryEntry struct {
	RedeemCode
	Reseller *ResellerBalanceDetail
}

type ResellerBalanceDetail struct {
	ID         int64
	Email      string
	Delta      decimal.Decimal
	UserBefore *decimal.Decimal
	UserAfter  *decimal.Decimal
}

// 按流水原绑定查找，保留已解绑及转绑记录。账本金额是代理视角，用户侧符号相反。
// 汇总与明细使用同一条语句，即使筛选无结果或页码越界也返回全时段汇总。
func (s *adminServiceImpl) resellerBalanceHistory(ctx context.Context, userID int64, params pagination.PaginationParams, codeType string) (*UserBalanceHistory, error) {
	history := &UserBalanceHistory{}
	if s.entClient == nil || userID <= 0 {
		return history, nil
	}
	offset, limit := params.Offset(), params.Limit()
	if codeType == "" {
		// 混排需要各来源从第一条到当前页末尾的记录，最后统一分页。
		offset, limit = 0, offset+limit
	}
	rows, err := s.entClient.QueryContext(ctx, `
WITH movements AS (
    SELECT l.id, l.reseller_id, l.created_at, l.note, l.user_before, l.user_after,
           'reseller_' || l.kind AS kind, -l.amount AS delta
    FROM reseller_bindings b
    JOIN reseller_balance_ledger l ON l.binding_id=b.id AND l.reseller_id=b.reseller_id
    WHERE b.user_id=$1 AND l.kind IN ('grant','recover')
), totals AS (
    SELECT count(*) FILTER (WHERE $2='' OR kind=$2) AS records,
           coalesce(sum(delta) FILTER (WHERE kind='reseller_grant'),0) AS granted,
           coalesce(sum(-delta) FILTER (WHERE kind='reseller_recover'),0) AS recovered
    FROM movements
), page AS (
    SELECT * FROM movements WHERE $2='' OR kind=$2
    ORDER BY created_at DESC, id DESC LIMIT $3 OFFSET $4
)
SELECT t.records, t.granted, t.recovered, p.id, p.kind, p.created_at, p.note,
       p.reseller_id, coalesce(u.email,''), p.delta, p.user_before, p.user_after
FROM totals t LEFT JOIN page p ON true LEFT JOIN users u ON u.id=p.reseller_id
ORDER BY p.created_at DESC, p.id DESC`, userID, codeType, limit, offset)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, resellerID *int64
		var kind, note *string
		var at *time.Time
		var delta, before, after *decimal.Decimal
		var email string
		if err := rows.Scan(&history.Total, &history.TotalResellerGranted, &history.TotalResellerRecovered,
			&id, &kind, &at, &note, &resellerID, &email, &delta, &before, &after); err != nil {
			return nil, err
		}
		if id == nil {
			continue
		}
		history.Items = append(history.Items, BalanceHistoryEntry{
			RedeemCode: RedeemCode{
				ID: *id, Type: *kind, Value: delta.InexactFloat64(), Status: StatusUsed,
				UsedBy: &userID, UsedAt: at, CreatedAt: *at, Notes: *note,
			},
			Reseller: &ResellerBalanceDetail{
				ID: *resellerID, Email: email, Delta: *delta, UserBefore: before, UserAfter: after,
			},
		})
	}
	return history, rows.Err()
}
