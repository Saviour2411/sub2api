package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/lib/pq"
)

type ResellerFilter struct {
	UserID       int64   `form:"user_id"`
	BindingID    int64   `form:"binding_id"`
	Kind         string  `form:"kind"`
	GroupID      int64   `form:"group_id"`
	SettlementID int64   `form:"settlement_id"`
	OperationID  int64   `form:"operation_id"`
	Search       string  `form:"search"`
	Model        string  `form:"model"`
	Start        string  `form:"start"`
	End          string  `form:"end"`
	Dimension    string  `form:"dimension"`
	Page         int     `form:"page"`
	Size         int     `form:"page_size"`
	IDs          []int64 `form:"ids"`
}

// 一个语句快照中，原始流水只会出现在已汇总或待汇总的一侧。
const resellerDaily = `(SELECT * FROM reseller_daily_stats WHERE ($1=0 OR reseller_id=$1)
    UNION ALL SELECT reseller_id,binding_id,user_id,day,group_id,group_name,base_rate,cost,share,1,
    input_tokens+output_tokens+cache_read+cache_write,images,videos,amount,quota,profit,earning
    FROM reseller_usage_ledger WHERE NOT summarized AND ($1=0 OR reseller_id=$1))`
const resellerSummary = `SELECT p.reseller_id,u.username,u.email,u.status,p.share,p.available,p.paid,
    (SELECT count(*) FROM reseller_bindings b WHERE b.reseller_id=p.reseller_id AND ended_at IS NULL) members,
    round(coalesce(s.earning,0),8) cumulative,round(coalesce(s.earning,0),8)-p.paid pending,
    coalesce(s.spend,0) spend,coalesce(today_spend,0) today_spend,coalesce(today,0) today,
    coalesce(yesterday,0) yesterday,coalesce(month_earning,0) month_earning
    FROM reseller_profiles p JOIN users u ON u.id=p.reseller_id LEFT JOIN (
        SELECT reseller_id,sum(earning) earning,sum(amount) spend,
        sum(amount) FILTER(WHERE day=bd) today_spend,sum(earning) FILTER(WHERE day=bd) today,
        sum(earning) FILTER(WHERE day=bd-1) yesterday,
        sum(earning) FILTER(WHERE day>=date_trunc('month',bd)) month_earning
        FROM ` + resellerDaily + ` d CROSS JOIN (SELECT (now() AT TIME ZONE 'Asia/Shanghai')::date bd) t
        GROUP BY reseller_id
    ) s ON p.reseller_id=s.reseller_id
    WHERE ($1=0 OR p.reseller_id=$1) AND ($1<>0 OR (u.role='reseller' AND u.deleted_at IS NULL))
    AND ($2='' OR u.email ILIKE '%'||$2||'%' OR u.username ILIKE '%'||$2||'%' OR u.id::text=$2)`

// 先分页再关联流水。整体结算单可能包含多位用户，按逐笔明细归集，不能把整单入账金额算给成员。
const resellerMemberQuery = `WITH matched AS MATERIALIZED (
    SELECT b.id binding_id
    FROM reseller_bindings b JOIN users u ON b.user_id=u.id
    WHERE b.reseller_id=$1 AND b.ended_at IS NULL AND ($3::bigint=0 OR b.user_id=$3)
    AND ($2::text='' OR u.email ILIKE '%'||$2||'%' OR u.username ILIKE '%'||$2||'%' OR u.notes ILIKE '%'||$2||'%' OR u.id::text=$2)
), page AS MATERIALIZED (
    SELECT binding_id FROM matched ORDER BY binding_id DESC LIMIT $4 OFFSET $5
), sums AS (
    SELECT l.binding_id,sum(l.amount) spend,sum(l.earning) earning,
        sum(l.earning) FILTER (WHERE i.usage_id IS NOT NULL) paid,
        sum(l.earning) FILTER (WHERE i.usage_id IS NULL AND l.earning>0) pending
    FROM page p JOIN reseller_usage_ledger l ON l.binding_id=p.binding_id
    LEFT JOIN reseller_settlement_items i ON i.usage_id=l.id
    WHERE l.reseller_id=$1 GROUP BY l.binding_id
), members AS (
    SELECT u.id user_id,u.email,u.username,u.notes,u.status,u.balance,b.id binding_id,b.started_at,b.remaining::text remaining,
        CASE WHEN EXISTS(SELECT 1 FROM reseller_audit_logs a WHERE a.actor_id=u.id AND a.op_key='signup:'||b.id
             AND a.reseller_id=b.reseller_id AND a.action='signup_bind') THEN 'signup' ELSE 'manual' END binding_source,
        greatest(0,least(u.balance,b.remaining-u.frozen_balance)) recoverable,coalesce(s.spend,0) spend,
        coalesce(s.earning,0) earning,coalesce(s.paid,0) paid,coalesce(s.pending,0) pending,s.pending IS NOT NULL has_pending
    FROM page p JOIN reseller_bindings b ON b.id=p.binding_id JOIN users u ON u.id=b.user_id
    LEFT JOIN sums s ON s.binding_id=b.id
)
SELECT json_build_object('items',coalesce(json_agg(m ORDER BY m.binding_id DESC),'[]'::json),
    'total',(SELECT count(*) FROM matched)) FROM members m`

// 只用当前绑定鉴权，历史按用户取全期。对外只投影金额、时间和类型，不传兑换码、支付详情、历任代理或流水备注。
const resellerMemberHistoryQuery = `WITH movements AS (
    SELECT 1 AS source, id, used_at AS created_at, type AS kind, value AS amount,
           NULL::numeric AS user_before, NULL::numeric AS user_after
    FROM redeem_code_usages WHERE user_id=$2 AND type IN ('balance','admin_balance','temporary_credit')
    UNION ALL
    SELECT 2, c.id, c.used_at, c.type, c.value, NULL, NULL FROM redeem_codes c
    WHERE c.used_by=$2 AND c.status='used' AND c.used_at IS NOT NULL AND c.type='admin_balance'
      AND NOT EXISTS (SELECT 1 FROM redeem_code_usages r WHERE r.redeem_code_id=c.id AND r.user_id=$2)
    UNION ALL
    SELECT 3, id, created_at, 'affiliate_balance', amount, balance_after-amount, balance_after
    FROM user_affiliate_ledger WHERE user_id=$2 AND action='transfer'
    UNION ALL
    SELECT 4, l.id, l.created_at, 'reseller_'||l.kind, -l.amount, l.user_before, l.user_after
    FROM reseller_bindings b JOIN reseller_balance_ledger l ON l.binding_id=b.id AND l.reseller_id=b.reseller_id
    WHERE b.user_id=$2 AND l.kind IN ('grant','recover')
    UNION ALL
    SELECT 5, id, used_at, 'promo_bonus', bonus_amount, NULL, NULL FROM promo_code_usages WHERE user_id=$2 AND bonus_amount<>0
    UNION ALL
    SELECT 6, a.id, a.created_at, 'refund', -(a.detail::json->>'balanceDeducted')::numeric, NULL, NULL
    FROM payment_orders o JOIN payment_audit_logs a ON a.order_id=o.id::text
    WHERE o.user_id=$2 AND a.action='REFUND_SUCCESS' AND (nullif(a.detail,'')::json->>'balanceDeducted')::numeric>0
), filtered AS (
    SELECT * FROM movements WHERE $4 IN ('','adjustments') OR kind=$4
    UNION ALL
    -- 用量按用户和时间索引截到当前页末尾，多取一条判断是否有下一页，避免每次统计全期用量。
    (SELECT 7,id,created_at,'usage',-round(actual_cost,8),NULL,NULL FROM usage_logs
     WHERE $4 IN ('','usage') AND user_id=$2 AND billing_type=0 AND round(actual_cost,8)>0
     ORDER BY created_at DESC,id DESC LIMIT $5::bigint+$6::bigint+1)
), page AS (
    SELECT created_at,kind,amount::text,user_before::text,user_after::text FROM filtered
    ORDER BY created_at DESC,source,id DESC LIMIT $5+1 OFFSET $6
)
SELECT json_build_object('balance',u.balance::text,
    'total_recharged',(SELECT coalesce(sum(amount),0)::text FROM movements WHERE kind IN ('balance','admin_balance') AND amount>0),
    'items',coalesce((SELECT json_agg(p) FROM (SELECT * FROM page LIMIT $5) p),'[]'::json),
    'has_more',(SELECT count(*)>$5 FROM page))
FROM reseller_bindings current_member JOIN users u ON u.id=current_member.user_id
WHERE current_member.reseller_id=$1 AND current_member.user_id=$2 AND current_member.id=$3
  AND current_member.ended_at IS NULL AND u.role='user' AND u.deleted_at IS NULL`

const resellerDateFilter = ` AND ($4=0 OR d.group_id=$4) AND ($6 IS NULL OR d.day>=$6)
    AND ($7 IS NULL OR d.day<=$7) AND ($3=0 OR d.user_id=$3)`
const resellerUsageQuery = `SELECT d.id,d.booked_at,d.user_id,d.group_id,d.group_name,d.model,d.base_rate,d.cost,d.share,
    d.input_tokens,d.output_tokens,d.cache_read,d.cache_write,d.images,d.videos,d.video_seconds,d.subscription,d.quota,
    d.amount,d.profit,d.earning,d.overdraft,d.below_cost,i.settlement_id
    FROM reseller_usage_ledger d JOIN reseller_bindings b ON b.id=d.binding_id
    LEFT JOIN reseller_settlement_items i ON i.usage_id=d.id
    WHERE d.reseller_id=$1 AND ($8 OR b.ended_at IS NULL) AND ($5='' OR d.model ILIKE '%'||$5||'%')
    AND ($9=0 OR i.settlement_id=$9)` + resellerDateFilter + ` ORDER BY d.id DESC`

// 仅使用固定投影，不拼接用户输入。已解绑成员只保留按绑定编号生成的匿名标识。
func resellerStats(dim string, statement bool) string {
	member := `CASE WHEN $8 OR b.ended_at IS NULL THEN d.user_id END user_id,
        CASE WHEN $8 OR b.ended_at IS NULL THEN coalesce(nullif(u.username,''),u.email) ELSE '历史用户 #'||b.id END member`
	cols, order := "d.day,"+member+",d.group_id,d.group_name,d.base_rate,d.cost,d.share", "1 DESC,3,4,6,7,8"
	source := resellerDaily + " d"
	if statement {
		source = `(SELECT l.*,1 AS requests,input_tokens+output_tokens+cache_read+cache_write AS tokens
            FROM reseller_usage_ledger l JOIN reseller_settlement_items i ON i.usage_id=l.id
            WHERE i.settlement_id=$9 AND l.reseller_id=$1) d`
	} else {
		switch dim {
		case "day":
			cols, order = "d.day", "1 DESC"
		case "user":
			cols, order = member, "earning DESC,2,1"
		case "group":
			cols, order = "d.group_id,d.group_name", "earning DESC,1,2"
		}
	}
	group := "1,2,3,4,5,6,7,8"
	if !statement && dim == "day" {
		group = "1"
	} else if !statement && (dim == "user" || dim == "group") {
		group = "1,2"
	}
	return "SELECT " + cols + `,sum(d.requests) requests,sum(d.tokens) tokens,sum(d.images) images,sum(d.videos) videos,
        sum(d.amount) spend,sum(d.quota) quota,sum(d.profit) profit,sum(d.earning) earning
        FROM ` + source + ` JOIN reseller_bindings b ON b.id=d.binding_id
        JOIN users u ON u.id=d.user_id WHERE d.reseller_id=$1 AND ($3=0 OR $8 OR b.ended_at IS NULL)` +
		resellerDateFilter + " GROUP BY " + group + " ORDER BY " + order
}

func resellerReportQuery(a ResellerAccess, resource string, f ResellerFilter) string {
	if a.Admin {
		switch resource {
		case "settlement-status":
			return `SELECT result FROM reseller_audit_logs
				WHERE reseller_id=$1 AND actor_id=$2 AND action IN ('preview','member-preview','settle','member-settle')
				AND ((id=$3 AND result ? 'status') OR ($3=0 AND action IN ('settle','member-settle') AND result->>'status'='pending'))
				ORDER BY id DESC LIMIT 1`
		case "agents":
			return resellerSummary + " ORDER BY p.reseller_id DESC"
		case "totals":
			return `SELECT count(*) agents,sum(members) members,sum(available) available,sum(today_spend) today_spend,
            sum(today) today,sum(pending) pending,sum(paid) paid,sum(cumulative) cumulative FROM (` + resellerSummary + `) s`
		case "candidates":
			return `SELECT u.id user_id,u.email,u.username,b.id binding_id,b.reseller_id,b.remaining::text remaining,r.email owner
            FROM users u LEFT JOIN reseller_bindings b ON b.user_id=u.id AND b.ended_at IS NULL
            LEFT JOIN users r ON r.id=b.reseller_id WHERE u.deleted_at IS NULL AND u.role='user'
            AND (coalesce(cardinality($10),0)=0 OR u.id=ANY($10))
            AND ($2='' OR u.id::text=$2 OR u.email ILIKE '%'||$2||'%' OR u.username ILIKE '%'||$2||'%') ORDER BY u.id DESC`
		case "groups":
			return `SELECT g.id group_id,g.name group_name,g.rate_multiplier ceiling,c.cost,
                c.global_group_id IS NOT NULL AS follows_global,shared.cost AS global_cost,
                (SELECT count(*) FROM reseller_group_costs f WHERE f.group_id=g.id AND f.global_group_id IS NOT NULL) followers
            FROM groups g
            LEFT JOIN reseller_group_costs c ON c.reseller_id=$1 AND c.group_id=g.id
            LEFT JOIN reseller_global_costs shared ON shared.group_id=g.id
            WHERE g.deleted_at IS NULL AND g.subscription_type='standard' ORDER BY g.sort_order ASC,g.id ASC`
		case "audit":
			return `SELECT id,actor_id,action,payload,result,created_at,
				CASE WHEN result IS NOT NULL THEN coalesce(result->>'status','succeeded') END status FROM reseller_audit_logs
                WHERE reseller_id IS NOT DISTINCT FROM NULLIF($1,0) ORDER BY id DESC`
		}
	}
	if a.ResellerID <= 0 {
		return ""
	}
	switch resource {
	case "overview":
		if !a.Admin {
			return "SELECT summary.*, (SELECT aff_code FROM user_affiliates WHERE user_id=$1) AS signup_code FROM (" + resellerSummary + ") summary"
		}
		return resellerSummary
	case "members":
		return resellerMemberQuery
	case "balance-history":
		return resellerMemberHistoryQuery
	case "rates":
		return `SELECT r.group_id,r.group_name,r.rate,r.cost,r.ceiling
            FROM reseller_rates r JOIN groups g ON g.id=r.group_id
            WHERE r.reseller_id=$1 AND r.user_id=$3 ORDER BY g.sort_order ASC,g.id ASC`
	case "usage":
		return resellerUsageQuery
	case "stats":
		return resellerStats(f.Dimension, false)
	case "items":
		return resellerStats("", true)
	case "funds":
		return `SELECT l.id,l.created_at,l.kind,l.amount,l.before_amount,l.after_amount,
        CASE WHEN $8 OR b.ended_at IS NULL THEN b.user_id END user_id,
        CASE WHEN $8 THEN l.actor_id END actor_id,CASE WHEN $8 OR l.actor_id=$1 THEN l.note END note,
        CASE WHEN $8 THEN l.user_before END user_before, CASE WHEN $8 THEN l.user_after END user_after FROM reseller_balance_ledger l LEFT JOIN reseller_bindings b ON b.id=l.binding_id
        WHERE l.reseller_id=$1 ORDER BY l.id DESC`
	case "settlements":
		return `SELECT s.id,s.first_day,s.last_day,s.cutoff,s.amount,s.spend,s.requests,s.users_count,s.groups_count,s.confirmed_at,
        CASE WHEN s.binding_id IS NULL THEN 'all' ELSE 'member' END scope,
        CASE WHEN $8 OR b.ended_at IS NULL THEN b.user_id END user_id,
        CASE WHEN NOT $8 AND b.ended_at IS NOT NULL THEN '历史用户 #'||b.id END member
        FROM reseller_settlements s LEFT JOIN reseller_bindings b ON b.id=s.binding_id AND b.reseller_id=s.reseller_id
        WHERE s.reseller_id=$1 AND s.confirmed_at IS NOT NULL ORDER BY s.id DESC`
	}
	return ""
}

func (s *ResellerService) Report(ctx context.Context, a ResellerAccess, resource string, f ResellerFilter) (json.RawMessage, error) {
	if f.Page <= 0 {
		f.Page = 1
	}
	if f.Size <= 0 {
		f.Size = 25
	}
	if f.Size > 500 || f.Page > 10000000 || len(f.Search) > 150 || len(f.Model) > 200 || len(f.IDs) > 500 {
		return nil, resellerInvalid("筛选范围过大")
	}
	var dates [2]any
	for i, d := range []string{f.Start, f.End} {
		if d != "" {
			if _, e := time.Parse(time.DateOnly, d); e != nil {
				return nil, resellerInvalid("日期格式无效")
			}
			dates[i] = d
		}
	}
	if f.End != "" && f.Start > f.End {
		return nil, resellerInvalid("起始日期不能晚于结束日期")
	}
	q := resellerReportQuery(a, resource, f)
	if q == "" {
		return nil, infraerrors.Forbidden("RESELLER_REPORT", "无权访问该报表")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err = a.check(ctx, tx, false); err != nil {
		return nil, err
	}
	var data json.RawMessage
	switch resource {
	case "settlement-status":
		err = tx.QueryRowContext(ctx, q, a.ResellerID, a.ActorID, f.OperationID).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			if f.OperationID != 0 {
				return nil, resellerInvalid("结算任务不存在或无权查看")
			}
			data, err = json.RawMessage(`{}`), nil
		}
	case "members":
		err = tx.QueryRowContext(ctx, q, a.ResellerID, f.Search, f.UserID, f.Size, (f.Page-1)*f.Size).Scan(&data)
	case "balance-history":
		err = tx.QueryRowContext(ctx, q, a.ResellerID, f.UserID, f.BindingID, f.Kind, f.Size, (f.Page-1)*f.Size).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, infraerrors.Forbidden("RESELLER_MEMBER", "用户不在当前代理名下")
		}
	default:
		err = tx.QueryRowContext(ctx, `WITH args AS (SELECT $1::bigint,$2::text,$3::bigint,$4::bigint,$5::text,$6::date,$7::date,$8::boolean,$9::bigint,$10::bigint[]),
        result AS MATERIALIZED (`+q+`), page AS (SELECT * FROM result LIMIT $11 OFFSET $12)
        SELECT json_build_object('items',coalesce((SELECT json_agg(page) FROM page),'[]'::json),'total',(SELECT count(*) FROM result))`,
			a.ResellerID, f.Search, f.UserID, f.GroupID, f.Model, dates[0], dates[1], a.Admin, f.SettlementID, pq.Array(f.IDs), f.Size, (f.Page-1)*f.Size).Scan(&data)
	}
	if err != nil {
		return nil, err
	}
	return data, tx.Commit()
}
