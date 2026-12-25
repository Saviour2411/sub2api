package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

type ResellerService struct {
	db             *sql.DB
	auth           APIKeyAuthCacheInvalidator
	billing        *BillingCacheService
	resolvers      []*userGroupRateResolver
	settlementWake chan struct{}
	cancel         context.CancelFunc
	wg             sync.WaitGroup
}

type ResellerAccess struct {
	ActorID, ResellerID int64
	Admin               bool
}
type ResellerTarget struct {
	UserID    int64  `json:"user_id"`
	BindingID int64  `json:"binding_id"`
	Remaining string `json:"remaining"`
}
type ResellerChange struct {
	Targets       []ResellerTarget `json:"targets,omitempty"`
	UserID        int64            `json:"user_id,omitempty"`
	BindingID     int64            `json:"binding_id,omitempty"`
	GroupID       int64            `json:"group_id,omitempty"`
	Rate          string           `json:"rate,omitempty"`
	Amount        string           `json:"amount,omitempty"`
	Note          string           `json:"note,omitempty"`
	Notes         *string          `json:"notes,omitempty"`
	PreviousNotes string           `json:"previous_notes,omitempty"`
	Share         string           `json:"share,omitempty"`
	Costs         map[int64]string `json:"costs,omitempty"`
	GlobalGroups  []int64          `json:"global_groups,omitempty"`
	PreviousCosts map[int64]string `json:"previous_costs,omitempty"`
	Cutoff        string           `json:"cutoff,omitempty"`
	SettlementID  int64            `json:"settlement_id,omitempty"`
	Async         bool             `json:"async,omitempty"`
}

func resellerInvalid(msg string) error { return infraerrors.BadRequest("RESELLER_INVALID", msg) }
func resellerNumber(input string, precision int32, max string) (decimal.Decimal, error) {
	if len(input) == 0 || len(input) > 32 || strings.ContainsAny(input, "eE") {
		return decimal.Zero, resellerInvalid("请输入正确的十进制数值")
	}
	v, e := decimal.NewFromString(input)
	if e != nil || v.Exponent() < -precision || v.Abs().GreaterThan(decimal.RequireFromString(max)) {
		return decimal.Zero, resellerInvalid("数值超过允许的范围或精度")
	}
	return v, nil
}

func (a ResellerAccess) check(ctx context.Context, tx *sql.Tx, write bool) error {
	if a.ActorID <= 0 || a.ResellerID < 0 || (!a.Admin && a.ResellerID != a.ActorID) {
		return infraerrors.Forbidden("RESELLER_SCOPE", "无访问权限")
	}
	role := RoleReseller
	if a.Admin {
		role = RoleAdmin
	}
	q := `SELECT 1 FROM users WHERE id=$1 AND role=$2 AND status='active' AND deleted_at IS NULL`
	if write {
		q += " FOR SHARE"
	}
	var ok int
	err := tx.QueryRowContext(ctx, q, a.ActorID, role).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return infraerrors.Forbidden("RESELLER_ROLE", "角色或状态已变更")
	}
	return err
}

func (a ResellerAccess) checkChange(ctx context.Context, tx *sql.Tx, lock bool) (bool, error) {
	if err := a.check(ctx, tx, lock); err != nil || a.ResellerID == 0 {
		return false, err
	}
	q := `SELECT u.status='active' FROM reseller_profiles p JOIN users u ON u.id=p.reseller_id
		WHERE p.reseller_id=$1 AND u.role='reseller' AND u.deleted_at IS NULL`
	if lock {
		q += " FOR SHARE OF u"
	}
	var enabled bool
	err := tx.QueryRowContext(ctx, q, a.ResellerID).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, resellerInvalid("代理不存在或已撤销")
	}
	return enabled, err
}

// 变更先校验角色及幂等键。异步结算先提交待处理记录，最终结果与入账在同一事务提交。
func (s *ResellerService) Change(ctx context.Context, a ResellerAccess, action, key string, in ResellerChange) (json.RawMessage, error) {
	if !a.Admin && action != "balance" && action != "rate" && action != "notes" {
		return nil, infraerrors.Forbidden("RESELLER_ADMIN", "仅管理员可执行该操作")
	}
	if action == "notes" && in.Notes == nil {
		return nil, resellerInvalid("请提交用户备注，清空时请传空字符串")
	}
	global := action == "global-costs"
	if len(strings.TrimSpace(key)) < 8 || len(key) > 128 || a.ResellerID < 0 || (a.ResellerID == 0) != global || len(in.Note) > 500 {
		return nil, resellerInvalid("缺少幂等键或参数无效")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	settlement := action == "preview" || action == "member-preview" || action == "settle" || action == "member-settle"
	if in.Async && !settlement {
		return nil, resellerInvalid("仅结算支持后台处理")
	}
	enabled, err := a.checkChange(ctx, tx, !settlement)
	if err != nil {
		return nil, err
	}
	// 先固定归属和配置，再读取成本及更新用户倍率。消费、流水和结算不竞争这把锁。
	switch action {
	case "global-costs", "configure", "rate", "bind", "transfer", "unbind":
		if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(254,3)"); err != nil {
			return nil, err
		}
		var pricingEnabled bool
		if err = tx.QueryRowContext(ctx, "SELECT enabled FROM reseller_pricing_state FOR SHARE").Scan(&pricingEnabled); err != nil {
			return nil, err
		}
		if !pricingEnabled {
			return nil, resellerInvalid("代理计价规则升级中，旧实例退役后可配置成本、绑定和倍率，请稍后重试")
		}
	}
	body, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	var op int64
	err = tx.QueryRowContext(ctx, `INSERT INTO reseller_audit_logs(reseller_id,actor_id,action,op_key,payload) VALUES(NULLIF($1::bigint,0),$2,$3,$4,$5) ON CONFLICT DO NOTHING RETURNING id`, a.ResellerID, a.ActorID, action, key, string(body)).Scan(&op)
	if errors.Is(err, sql.ErrNoRows) {
		var saved json.RawMessage
		err = tx.QueryRowContext(ctx, `SELECT result FROM reseller_audit_logs WHERE actor_id=$1 AND op_key=$2 AND reseller_id IS NOT DISTINCT FROM NULLIF($3::bigint,0) AND action=$4 AND payload=$5::jsonb`, a.ActorID, key, a.ResellerID, action, string(body)).Scan(&saved)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, infraerrors.Conflict("RESELLER_DUPLICATE", "幂等键已用于其他操作")
		}
		return saved, err
	}
	if err != nil {
		return nil, err
	}
	result := map[string]any{"operation_id": op}
	var repriced map[int64]struct{}
	switch action {
	case "global-costs":
		repriced = make(map[int64]struct{})
		result["adjusted_rates"], err = configureGlobalCosts(ctx, tx, in, repriced)
	case "configure":
		err = configureReseller(ctx, tx, a.ResellerID, in)
	case "bind", "transfer", "unbind":
		if action != "unbind" && !enabled {
			return nil, resellerInvalid("请先启用代理")
		}
		err = bindReseller(ctx, tx, a.ResellerID, action, in.Targets)
	case "allocate", "balance":
		release, e := s.moveFunds(ctx, tx, a, action, in)
		if release != nil {
			defer release()
		}
		err = e
	case "rate":
		err = updateResellerRate(ctx, tx, a.ResellerID, in)
	case "notes":
		if _, _, err = lockResellerMember(ctx, tx, a.ResellerID, in); err != nil {
			return nil, err
		}
		// 与管理员共用用户备注，避免旧页面覆盖后来写入的内容。
		var id int64
		err = tx.QueryRowContext(ctx, `UPDATE users SET notes=$2,updated_at=now()
            WHERE id=$1 AND notes=$3 RETURNING id`, in.UserID, *in.Notes, in.PreviousNotes).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, infraerrors.Conflict("RESELLER_NOTES_CHANGED", "用户备注已变更，请刷新后重新编辑")
		}
	case "preview", "member-preview", "settle", "member-settle":
		if err = validateResellerSettlement(action, in); err != nil {
			return nil, err
		}
		if in.Async {
			err = queueResellerSettlement(ctx, tx, a, action, in, result)
		} else {
			result, err = runResellerSettlement(ctx, tx, a, action, in, op)
		}
	default:
		return nil, resellerInvalid("不支持的代理操作")
	}
	if err != nil {
		return nil, err
	}
	raw, err := saveResellerResult(ctx, tx, op, result)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	if in.Async {
		select {
		case s.settlementWake <- struct{}{}:
		default:
		}
	}
	switch action {
	case "rate", "global-costs", "configure", "bind", "transfer", "unbind":
		for _, r := range s.resolvers {
			r.invalidateRates()
		}
	}
	if action == "rate" || action == "balance" {
		repriced = map[int64]struct{}{in.UserID: {}}
	}
	s.invalidateUsers(repriced)
	return raw, nil
}

func saveResellerResult(ctx context.Context, tx *sql.Tx, op int64, result map[string]any) (json.RawMessage, error) {
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE reseller_audit_logs SET result=$1 WHERE id=$2", string(raw), op)
	return raw, err
}

// 多组同时涨价时每位用户只清理一次，共用原有的三秒缓存处理预算。
func (s *ResellerService) invalidateUsers(users map[int64]struct{}) {
	if len(users) == 0 || (s.billing == nil && s.auth == nil) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for uid := range users {
		if ctx.Err() != nil {
			return
		}
		if s.billing != nil {
			_ = s.billing.InvalidateUserBalance(ctx, uid)
		}
		if s.auth != nil {
			s.auth.InvalidateAuthCacheByUserID(ctx, uid)
		}
	}
}

func configureReseller(ctx context.Context, tx *sql.Tx, id int64, in ResellerChange) error {
	pct, err := resellerNumber(in.Share, 2, "100")
	if err != nil || pct.IsNegative() {
		return resellerInvalid("分成比例应为 0～100，最多两位小数")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE reseller_profiles SET share=$1 WHERE reseller_id=$2`, pct, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM reseller_group_costs WHERE reseller_id=$1`, id); err != nil {
		return err
	}
	for _, gid := range in.GlobalGroups {
		var group int64
		err = tx.QueryRowContext(ctx, `INSERT INTO reseller_group_costs(reseller_id,group_id,cost,global_group_id)
            SELECT $1,g.id,c.cost,g.id FROM groups g JOIN reseller_global_costs c ON c.group_id=g.id
            WHERE g.id=$2 AND g.deleted_at IS NULL AND g.subscription_type='standard' AND g.rate_multiplier>=c.cost
            FOR SHARE OF g ON CONFLICT DO NOTHING RETURNING group_id`, id, gid).Scan(&group)
		if errors.Is(err, sql.ErrNoRows) {
			return resellerInvalid(fmt.Sprintf("分组 #%d 重复或全局成本不可用，请刷新", gid))
		}
		if err != nil {
			return err
		}
	}
	for gid, raw := range in.Costs {
		n, e := resellerNumber(raw, 4, "999999.9999")
		if e != nil || n.IsNegative() {
			return resellerInvalid("分组成本应为非负数，最多四位小数")
		}
		var group int64
		e = tx.QueryRowContext(ctx, `INSERT INTO reseller_group_costs(reseller_id,group_id,cost)
            SELECT $1,id,$3 FROM groups WHERE id=$2 AND deleted_at IS NULL AND subscription_type='standard'
            AND rate_multiplier >= $3 FOR SHARE ON CONFLICT DO NOTHING RETURNING group_id`, id, gid, n).Scan(&group)
		if errors.Is(e, sql.ErrNoRows) {
			return resellerInvalid(fmt.Sprintf("分组 #%d 无效、重复或成本超过分组原倍率", gid))
		}
		if e != nil {
			return e
		}
	}
	_, err = tx.ExecContext(ctx, `SELECT reseller_validate_rates(NULL,NULL,$1)`, id)
	return err
}

func bindReseller(ctx context.Context, tx *sql.Tx, rid int64, action string, targets []ResellerTarget) error {
	if len(targets) < 1 || len(targets) > 200 {
		return resellerInvalid("每次请选择 1～200 位用户")
	}
	sort.Slice(targets, func(i, j int) bool { return targets[i].UserID < targets[j].UserID })
	for i, t := range targets {
		if t.UserID <= 0 || t.UserID == rid || (i > 0 && targets[i-1].UserID == t.UserID) {
			return resellerInvalid("用户重复或无效")
		}
		var uid int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE id=$1 AND role='user' AND deleted_at IS NULL FOR UPDATE`, t.UserID).Scan(&uid)
		if errors.Is(err, sql.ErrNoRows) {
			return resellerInvalid("只能绑定已注册的普通用户")
		}
		if err != nil {
			return err
		}
		if action != "bind" {
			left, e := resellerNumber(t.Remaining, 8, "999999999999.99999999")
			if e != nil {
				return e
			}
			var old int64
			e = tx.QueryRowContext(ctx, `UPDATE reseller_bindings SET ended_at=clock_timestamp()
                WHERE user_id=$1 AND id=$2 AND ended_at IS NULL AND remaining=$3 AND ((reseller_id=$4)=$5)
                RETURNING reseller_id`, uid, t.BindingID, left, rid, action == "unbind").Scan(&old)
			if errors.Is(e, sql.ErrNoRows) {
				return resellerInvalid("绑定关系或剩余发放金额已变化，请刷新后重新确认")
			}
			if e != nil {
				return e
			}
		}
		if action != "unbind" {
			var b int64
			err = tx.QueryRowContext(ctx, `INSERT INTO reseller_bindings(reseller_id,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING RETURNING id`, rid, uid).Scan(&b)
			if errors.Is(err, sql.ErrNoRows) {
				return resellerInvalid(fmt.Sprintf("用户 #%d 已绑定，请使用转移操作", uid))
			}
			if err != nil {
				return err
			}
		}
	}
	if action == "unbind" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `SELECT reseller_validate_rates(NULL,NULL,$1)`, rid)
	return err
}

func lockResellerMember(ctx context.Context, tx *sql.Tx, rid int64, in ResellerChange) (decimal.Decimal, decimal.Decimal, error) {
	var balance, limit decimal.Decimal
	err := tx.QueryRowContext(ctx, `SELECT balance FROM users WHERE id=$1 AND role='user' AND deleted_at IS NULL FOR UPDATE`, in.UserID).Scan(&balance)
	if err == nil {
		err = tx.QueryRowContext(ctx, `SELECT greatest(0,least(u.balance,b.remaining-u.frozen_balance))
          FROM reseller_bindings b JOIN users u ON u.id=b.user_id
          WHERE b.id=$1 AND b.reseller_id=$2 AND b.user_id=$3 AND b.ended_at IS NULL FOR UPDATE OF b`, in.BindingID, rid, in.UserID).Scan(&limit)
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = infraerrors.Forbidden("RESELLER_MEMBER", "用户不在当前代理名下")
	}
	return balance, limit, err
}

func updateResellerRate(ctx context.Context, tx *sql.Tx, rid int64, in ResellerChange) error {
	rate, err := resellerNumber(in.Rate, 4, "999999.9999")
	if err != nil || !rate.IsPositive() {
		return resellerInvalid("倍率必须为正数，最多四位小数")
	}
	if _, _, err = lockResellerMember(ctx, tx, rid, in); err != nil {
		return err
	}
	var gid int64
	err = tx.QueryRowContext(ctx, `INSERT INTO user_group_rate_multipliers(user_id,group_id,rate_multiplier)
        SELECT user_id,group_id,$3 FROM reseller_rates WHERE binding_id=$1 AND group_id=$2 AND $3 BETWEEN cost AND ceiling
        ON CONFLICT(user_id,group_id) DO UPDATE SET rate_multiplier=excluded.rate_multiplier,updated_at=now() RETURNING group_id`, in.BindingID, in.GroupID, rate).Scan(&gid)
	if errors.Is(err, sql.ErrNoRows) {
		return resellerInvalid("无权调整该分组或倍率超出成本与默认倍率区间")
	}
	return err
}

func (s *ResellerService) moveFunds(ctx context.Context, tx *sql.Tx, a ResellerAccess, action string, in ResellerChange) (func(), error) {
	n, err := resellerNumber(in.Amount, 8, "999999999999.99999999")
	if err != nil || n.IsZero() {
		return nil, resellerInvalid("请输入非零金额，最多八位小数")
	}
	if action == "allocate" {
		return nil, writeResellerFunds(ctx, tx, a, n, "allocate", nil, nil, nil, in.Note)
	}
	before, limit, err := lockResellerMember(ctx, tx, a.ResellerID, in)
	if err != nil {
		return nil, err
	}
	kind := "grant"
	var release func()
	if n.IsNegative() {
		kind = "recover"
		if n.Abs().GreaterThan(limit) {
			return nil, resellerInvalid("超过可回收余额")
		}
		if s.billing == nil {
			return nil, resellerInvalid("在途余额暂不可核验")
		}
		cache, ok := s.billing.cache.(InflightBalanceReservationCache)
		if !ok {
			return nil, resellerInvalid("在途余额暂不可核验")
		}
		key := fmt.Sprintf("reseller-%d-%d", a.ActorID, time.Now().UnixNano())
		allowed, _, e := cache.ReserveInflightBalance(ctx, in.UserID, key, n.Abs().InexactFloat64(), limit.InexactFloat64(), time.Minute)
		release = func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = cache.ReleaseInflightBalance(cleanup, in.UserID, key)
		}
		if e != nil || !allowed {
			return release, resellerInvalid("余额存在在途占用或暂不可核验，请稍后重试")
		}
	}
	var after decimal.Decimal
	err = tx.QueryRowContext(ctx, `UPDATE users SET balance=balance+$1,updated_at=now() WHERE id=$2 RETURNING balance`, n, in.UserID).Scan(&after)
	if err != nil {
		return release, err
	}
	if n.IsPositive() {
		// 先抵扣欠款，不能在用户日后自行充值时恢复已用于偿债的发放额。
		grant := decimal.Min(n, decimal.Max(after, decimal.Zero))
		if _, err = tx.ExecContext(ctx, `UPDATE reseller_bindings SET remaining=remaining+$1 WHERE id=$2`, grant, in.BindingID); err != nil {
			return release, err
		}
	}
	return release, writeResellerFunds(ctx, tx, a, n.Neg(), kind, in.BindingID, before, after, in.Note)
}

func writeResellerFunds(ctx context.Context, tx *sql.Tx, a ResellerAccess, delta decimal.Decimal, kind string, binding, before, after any, note string) error {
	var amt decimal.Decimal
	err := tx.QueryRowContext(ctx, `UPDATE reseller_profiles SET available=available+$1 WHERE reseller_id=$2 AND available+$1>=0 RETURNING available`, delta, a.ResellerID).Scan(&amt)
	if errors.Is(err, sql.ErrNoRows) {
		return resellerInvalid("代理可分配余额不足")
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO reseller_balance_ledger(reseller_id,actor_id,binding_id,kind,amount,before_amount,after_amount,user_before,user_after,note)
        VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, a.ResellerID, a.ActorID, binding, kind, delta, amt.Sub(delta), amt, before, after, note)
	return err
}
