package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"go.uber.org/zap"
)

// TempUnscheduler 用于 HandleFailoverError 中同账号重试耗尽后的临时封禁。
// GatewayService 隐式实现此接口。
type TempUnscheduler interface {
	TempUnscheduleRetryableError(ctx context.Context, accountID int64, failoverErr *service.UpstreamFailoverError)
}

type FailoverStrictScheduler interface {
	HandleUpstreamFailoverError(ctx context.Context, accountID int64, failoverErr *service.UpstreamFailoverError) bool
}

// FailoverOutcomeRecorder 在同账号重试耗尽后记录一次账号最终结果。
// managed 表示该状态码由全局连续错误策略接管；blocked 表示已经达到阈值并持久阻断账号。
type FailoverOutcomeRecorder interface {
	RecordUpstreamFailureOutcome(ctx context.Context, accountID int64, failoverErr *service.UpstreamFailoverError) (managed bool, blocked bool)
}

type FailoverOutcomeEventRecorder interface {
	RecordUpstreamFailureOutcomeAt(
		ctx context.Context,
		accountID int64,
		failoverErr *service.UpstreamFailoverError,
		event service.AccountFailureStreakEvent,
	) (managed bool, blocked bool)
}

type FailoverOutcomeSnapshotCapturer interface {
	CaptureUpstreamFailureOutcome(
		ctx context.Context,
		event service.AccountFailureStreakEvent,
	) service.AccountFailureOutcomeSnapshot
}

type FailoverOutcomeSnapshotRecorder interface {
	RecordUpstreamFailureOutcomeSnapshot(
		ctx context.Context,
		accountID int64,
		failoverErr *service.UpstreamFailoverError,
		snapshot service.AccountFailureOutcomeSnapshot,
	) (managed bool, blocked bool)
}

type FailoverOutcomePolicy interface {
	IsUpstreamFailureOutcomeManaged(ctx context.Context, accountID int64, failoverErr *service.UpstreamFailoverError) bool
}

type FailoverSuccessOutcomeRecorder interface {
	RecordUpstreamSuccessOutcome(ctx context.Context, accountID int64)
}

type FailoverSuccessOutcomeEventRecorder interface {
	RecordUpstreamSuccessOutcomeAt(ctx context.Context, accountID int64, event service.AccountFailureStreakEvent)
}

// FailoverAction 表示 failover 错误处理后的下一步动作
type FailoverAction int

const (
	// FailoverContinue 继续循环（同账号重试或切换账号，调用方统一 continue）
	FailoverContinue FailoverAction = iota
	// FailoverExhausted 切换次数耗尽（调用方应返回错误响应）
	FailoverExhausted
	// FailoverCanceled context 已取消（调用方应直接 return）
	FailoverCanceled
)

const (
	// maxSameAccountRetries 同账号重试次数默认上限（针对 RetryableOnSameAccount 错误）。
	// 生产调用方通常传入账号级配置 account.GetPoolModeRetryCount()，该常量仅作兜底/测试默认值。
	maxSameAccountRetries = 3
	// sameAccountRetryDelay 同账号重试间隔
	sameAccountRetryDelay = 500 * time.Millisecond
	// maxRequestScopedRetryDelay 限制请求级瞬时错误的指数退避上限，避免高重试配置
	// 将单次请求拖入分钟级等待。
	maxRequestScopedRetryDelay = 8 * time.Second
	// singleAccountBackoffDelay 单账号分组 503 退避重试固定延时。
	// Service 层在 SingleAccountRetry 模式下已做充分原地重试（最多 3 次、总等待 30s），
	// Handler 层只需短暂间隔后重新进入 Service 层即可。
	singleAccountBackoffDelay = 2 * time.Second
	// maxProfitVetoAttempts 单次请求内允许的分组利润门终检否决次数上限。
	// 利润否决不产生上游请求，因此不会推进 SwitchCount；没有独立上限的话，
	// 「选号 → 终检否决 → 重选」在候选池与账号快照短暂不一致时可以空转很久。
	// 取值与 maxAccountSwitches 默认值一致：混合定价的大分组仍有充分重选机会，
	// 同时把整池越线时的无谓选号开销限制在常数级。
	maxProfitVetoAttempts = 10
)

// profitVetoExhaustedMessage 是利润否决次数耗尽时返回给客户端的文案。
// 语义上等同于「无可用账号」：候选账号都不满足分组的利润约束。
const profitVetoExhaustedMessage = "No available accounts: all candidates rejected by group profit control"

func appendUpstreamRetryAfterField(fields []zap.Field, failoverErr *service.UpstreamFailoverError) []zap.Field {
	if failoverErr != nil && failoverErr.UpstreamRetryAfter > 0 {
		return append(fields, zap.Duration("upstream_retry_after", failoverErr.UpstreamRetryAfter))
	}
	return fields
}

func sameAccountRetryDelayFor(failoverErr *service.UpstreamFailoverError, retryCount int) time.Duration {
	if failoverErr == nil {
		return sameAccountRetryDelay
	}
	if failoverErr.SameAccountRetryDelay > 0 {
		return failoverErr.SameAccountRetryDelay
	}
	if !failoverErr.RequestScopedTransient || retryCount <= 1 {
		return sameAccountRetryDelay
	}

	delay := sameAccountRetryDelay
	for i := 1; i < retryCount; i++ {
		if delay >= maxRequestScopedRetryDelay/2 {
			return maxRequestScopedRetryDelay
		}
		delay *= 2
	}
	return delay
}

// wsSameAccountRetryAllowed preserves the WebSocket retry contract: an OAuth
// 429 deadline or a request-scoped transient failure may use the existing
// retry budget. The caller checks that the current turn can be replayed.
func wsSameAccountRetryAllowed(account *service.Account, failoverErr *service.UpstreamFailoverError, retryCount int) bool {
	if account == nil || failoverErr == nil {
		return false
	}
	if (failoverErr.StatusCode != http.StatusTooManyRequests || failoverErr.SameAccountRetryDeadline.IsZero()) && !failoverErr.RequestScopedTransient {
		return false
	}
	return sameAccountRetryAllowed(failoverErr, retryCount, effectiveSameAccountRetryLimit(failoverErr, account))
}

func sameAccountRetryAllowed(failoverErr *service.UpstreamFailoverError, retryCount, retryLimit int) bool {
	if failoverErr == nil || !failoverErr.RetryableOnSameAccount {
		return false
	}
	if !sameAccountRetryDeadlineAllows(failoverErr) {
		return false
	}
	// Error-specific caps (Grok capacity/stream-idle) remain hard limits even
	// when the error also carries a freshly reconstructed deadline.
	if failoverErr.SameAccountRetryMax > 0 {
		if retryLimit <= 0 {
			return false
		}
		if failoverErr.SameAccountRetryMax < retryLimit {
			retryLimit = failoverErr.SameAccountRetryMax
		}
		return retryCount < retryLimit
	}
	// OAuth 429 explicitly opts into a deadline window. It is intentionally not
	// bounded by the ordinary/default pool retry count.
	if !failoverErr.SameAccountRetryDeadline.IsZero() {
		return true
	}
	return retryLimit > 0 && retryCount < retryLimit
}

// sameAccountRetryDeadlineAllows prevents a retry from starting after the
// service-provided same-account retry window has elapsed.
func sameAccountRetryDeadlineAllows(failoverErr *service.UpstreamFailoverError) bool {
	return failoverErr == nil || failoverErr.SameAccountRetryDeadline.IsZero() || time.Now().Before(failoverErr.SameAccountRetryDeadline)
}

// sameAccountRetryDeadlineBound reports whether the same-account retry budget is
// bounded by the OAuth 429 deadline window rather than the pool-mode retry
// count. sameAccountRetryAllowed ignores the count in that case on purpose: the
// window, not a counter, decides how many attempts fit.
//
// Like sameAccountRetryLogLimit it describes the budget shape only: it is meant
// to be called once sameAccountRetryAllowed has accepted the attempt, so it does
// not re-check RetryableOnSameAccount or an already elapsed deadline.
func sameAccountRetryDeadlineBound(failoverErr *service.UpstreamFailoverError) bool {
	return failoverErr != nil &&
		failoverErr.SameAccountRetryMax <= 0 &&
		!failoverErr.SameAccountRetryDeadline.IsZero()
}

// sameAccountRetryLogLimit reports the retry cap that actually applies, so the
// structured retry logs never print a retry_count above the retry_limit they
// report (see #9245). A deadline-bound budget has no count cap: it is logged as
// -1 (0 already means same-account retries are disabled) and the remaining
// window is carried by sameAccountRetryBudgetRemaining.
func sameAccountRetryLogLimit(failoverErr *service.UpstreamFailoverError, retryLimit int) int {
	if sameAccountRetryDeadlineBound(failoverErr) {
		return -1
	}
	if failoverErr == nil || failoverErr.SameAccountRetryMax <= 0 {
		return retryLimit
	}
	if retryLimit <= 0 {
		return retryLimit
	}
	if failoverErr.SameAccountRetryMax < retryLimit {
		return failoverErr.SameAccountRetryMax
	}
	return retryLimit
}

// sameAccountRetryBudgetRemaining reports how much of the deadline-bound
// same-account retry budget is left. It is zero for count-bound budgets and for
// windows that already elapsed, matching sameAccountRetryDeadlineAllows.
//
// The log field is emitted unconditionally so the event schema stays fixed for
// log pipelines; read 0 together with retry_limit=-1 as "window already spent"
// and with a positive retry_limit as "count-bound budget".
func sameAccountRetryBudgetRemaining(failoverErr *service.UpstreamFailoverError) time.Duration {
	if !sameAccountRetryDeadlineBound(failoverErr) {
		return 0
	}
	remaining := time.Until(failoverErr.SameAccountRetryDeadline)
	if remaining <= 0 {
		return 0
	}
	return remaining
}

// effectiveSameAccountRetryLimit applies an error-specific cap without
// overriding an explicit account setting of zero (which disables retries).
func effectiveSameAccountRetryLimit(failoverErr *service.UpstreamFailoverError, account *service.Account) int {
	if account == nil {
		return 0
	}
	limit := account.GetPoolModeRetryCount()
	if limit > 0 && failoverErr != nil && failoverErr.SameAccountRetryMax > 0 && failoverErr.SameAccountRetryMax < limit {
		return failoverErr.SameAccountRetryMax
	}
	return limit
}

// FailoverState 跨循环迭代共享的 failover 状态
type FailoverState struct {
	SwitchCount           int
	MaxSwitches           int
	FailedAccountIDs      map[int64]struct{}
	SameAccountRetryCount map[int64]int
	RecordedOutcomes      map[int64]failoverRecordedOutcome
	PendingOutcomes       map[int64]failoverPendingOutcome
	LastFailoverErr       *service.UpstreamFailoverError
	ForceCacheBilling     bool // 已停用，故障切换不得触发缓存价补偿。
	hasBoundSession       bool
	// boundAccountID 仅记录请求开始时的粘性绑定（无绑定为 0），不参与计费。
	boundAccountID int64

	// profitVetoedAccountIDs 记录被分组利润门终检否决的账号，是 FailedAccountIDs
	// 的子集。之所以单独维护：HandleSelectionExhausted 的 503 退避分支会清空
	// FailedAccountIDs，而利润否决在同一请求内的判定不会改变（下游倍率 D 已在
	// 请求开始冻结），被清空的账号会被立即重选并再次否决，形成没有任何上游请求、
	// SwitchCount 也不前进的活锁。清空后必须把它们放回排除集。
	profitVetoedAccountIDs map[int64]struct{}
	// profitVetoCount 本次请求累计的利润否决次数，用于 maxProfitVetoAttempts 上限。
	profitVetoCount int
}

type failoverRecordedOutcome struct {
	managed bool
	blocked bool
}

type failoverPendingOutcome struct {
	failoverErr *service.UpstreamFailoverError
	snapshot    service.AccountFailureOutcomeSnapshot
}

// NewFailoverState 创建 failover 状态
func NewFailoverState(maxSwitches int, hasBoundSession bool) *FailoverState {
	return &FailoverState{
		MaxSwitches:            maxSwitches,
		FailedAccountIDs:       make(map[int64]struct{}),
		SameAccountRetryCount:  make(map[int64]int),
		RecordedOutcomes:       make(map[int64]failoverRecordedOutcome),
		PendingOutcomes:        make(map[int64]failoverPendingOutcome),
		hasBoundSession:        hasBoundSession,
		profitVetoedAccountIDs: make(map[int64]struct{}),
	}
}

// SetBoundAccountID 记录请求开始时粘性会话绑定的账号 ID。
// 仅在 hasBoundSession 为 true 时生效；调用方传入的 ID 必须在 failover
// 循环改写本地绑定变量之前取得。
func (s *FailoverState) SetBoundAccountID(accountID int64) {
	if s.hasBoundSession && accountID > 0 {
		s.boundAccountID = accountID
	}
}

// ForceCacheBillingFor 保留上游兼容接口。旧标志和最终服务账号均不得改变真实用量分类。
func (*FailoverState) ForceCacheBillingFor(_ int64) bool {
	return false
}

// RecordProfitVeto 记录一次分组利润门终检否决：把账号加入排除列表（同时登记到
// 利润否决集，使其不被 503 退避分支清掉）并递增否决计数。
//
// 返回 FailoverContinue 表示调用方可以继续重选下一个账号；返回 FailoverExhausted
// 表示本次请求的利润否决次数已达上限，调用方应按「无可用账号」终止，
// 不得继续 continue。
func (s *FailoverState) RecordProfitVeto(accountID int64) FailoverAction {
	s.FailedAccountIDs[accountID] = struct{}{}
	if s.profitVetoedAccountIDs == nil {
		s.profitVetoedAccountIDs = make(map[int64]struct{})
	}
	s.profitVetoedAccountIDs[accountID] = struct{}{}
	s.profitVetoCount++
	if s.profitVetoCount >= maxProfitVetoAttempts {
		return FailoverExhausted
	}
	return FailoverContinue
}

// ProfitVetoCount 返回本次请求累计的利润否决次数（供日志使用）。
func (s *FailoverState) ProfitVetoCount() int { return s.profitVetoCount }

// allExclusionsAreProfitVetoed 判断排除列表是否已全部由利润门否决贡献。
// 此时清空 FailedAccountIDs 会被原样恢复，退避重试不会带来任何新候选。
func (s *FailoverState) allExclusionsAreProfitVetoed() bool {
	if len(s.profitVetoedAccountIDs) == 0 || len(s.FailedAccountIDs) == 0 {
		return false
	}
	for id := range s.FailedAccountIDs {
		if _, ok := s.profitVetoedAccountIDs[id]; !ok {
			return false
		}
	}
	return true
}

// HandleFailoverError 处理 UpstreamFailoverError，返回下一步动作。
// 包含：同账号重试、临时封禁、切换计数、Antigravity 延时，不改变计费用量。
func (s *FailoverState) HandleFailoverError(
	ctx context.Context,
	gatewayService TempUnscheduler,
	accountID int64,
	platform string,
	failoverErr *service.UpstreamFailoverError,
	retryLimit int,
) FailoverAction {
	// 客户端已断开：failover 只会用已取消的 context 重新选号并必然失败，
	// 不应再被当成账号耗尽处理（误报 502）。
	if ctx != nil && ctx.Err() != nil {
		return FailoverCanceled
	}
	s.LastFailoverErr = failoverErr
	if failoverErr == nil || !failoverErr.ShouldRetryNextAccount() {
		return FailoverExhausted
	}
	if retryLimit < 0 {
		retryLimit = 0
	}

	// 同账号重试不算切换账号；两种情况均保留上游真实 Token 分类。
	retryCount := s.SameAccountRetryCount[accountID]
	sameAccountRetry := sameAccountRetryAllowed(failoverErr, retryCount, retryLimit)

	strictFailureUnscheduled := false
	if strictScheduler, ok := gatewayService.(FailoverStrictScheduler); ok {
		strictFailureUnscheduled = strictScheduler.HandleUpstreamFailoverError(ctx, accountID, failoverErr)
	}
	if strictFailureUnscheduled {
		delete(s.PendingOutcomes, accountID)
		sameAccountRetry = false
	}

	// 同账号重试：对 RetryableOnSameAccount 的临时性错误，先在同一账号上重试。
	// 重试次数上限 retryLimit 由调用方传入（账号级 pool_mode_retry_count 配置）。
	if sameAccountRetry {
		s.SameAccountRetryCount[accountID]++
		retryDelay := sameAccountRetryDelayFor(failoverErr, s.SameAccountRetryCount[accountID])
		retryFields := appendUpstreamRetryAfterField([]zap.Field{
			zap.Int64("account_id", accountID),
			zap.Int("upstream_status", failoverErr.StatusCode),
			zap.Int("same_account_retry_count", s.SameAccountRetryCount[accountID]),
			zap.Int("same_account_retry_max", sameAccountRetryLogLimit(failoverErr, retryLimit)),
			zap.Duration("retry_delay", retryDelay),
			zap.Duration("retry_budget_remaining", sameAccountRetryBudgetRemaining(failoverErr)),
		}, failoverErr)
		logger.FromContext(ctx).Warn("gateway.failover_same_account_retry", retryFields...)
		if !sleepWithContext(ctx, retryDelay) {
			return FailoverCanceled
		}
		return FailoverContinue
	}

	streakManaged := false
	if !strictFailureUnscheduled {
		// 账号可能因 503 选号退避在同一用户请求内再次被选中；先暂存最后结果，
		// 直到请求成功、终止或真正耗尽时再提交一次。
		streakManaged = s.stagePendingFailureOutcome(ctx, gatewayService, accountID, failoverErr)
	}

	// 同账号重试用尽，执行临时封禁。由连续错误策略管理的状态码在达到
	// 阈值前保持可调度，达到阈值后已经由持久阻断替代此兼容封禁。
	if failoverErr.RetryableOnSameAccount && !strictFailureUnscheduled && !streakManaged {
		gatewayService.TempUnscheduleRetryableError(ctx, accountID, failoverErr)
	}

	// 加入失败列表
	s.FailedAccountIDs[accountID] = struct{}{}

	// 检查是否耗尽
	if s.SwitchCount >= s.MaxSwitches {
		s.finalizeAllPendingOutcomes(ctx, gatewayService)
		return FailoverExhausted
	}

	// 递增切换计数
	s.SwitchCount++
	switchFields := appendUpstreamRetryAfterField([]zap.Field{
		zap.Int64("account_id", accountID),
		zap.Int("upstream_status", failoverErr.StatusCode),
		zap.Int("switch_count", s.SwitchCount),
		zap.Int("max_switches", s.MaxSwitches),
	}, failoverErr)
	logger.FromContext(ctx).Warn("gateway.failover_switch_account", switchFields...)

	// Antigravity 平台换号线性递增延时
	if platform == service.PlatformAntigravity {
		delay := time.Duration(s.SwitchCount-1) * time.Second
		if !sleepWithContext(ctx, delay) {
			return FailoverCanceled
		}
	}

	return FailoverContinue
}

// HandleSelectionExhausted 处理选号失败（所有候选账号都在排除列表中）时的退避重试决策。
// 针对 Antigravity 单账号分组的 503 (MODEL_CAPACITY_EXHAUSTED) 场景：
// 清除排除列表、等待退避后重新选号。
//
// 返回 FailoverContinue 时，调用方应设置 SingleAccountRetry context 并 continue。
// 返回 FailoverExhausted 时，调用方应返回错误响应。
// 返回 FailoverCanceled 时，调用方应直接 return。
func (s *FailoverState) HandleSelectionExhausted(ctx context.Context, gatewayService any) FailoverAction {
	// 客户端已断开时选号失败是 context canceled 的必然结果，
	// 不代表账号耗尽，直接按取消终止。
	if ctx != nil && ctx.Err() != nil {
		return FailoverCanceled
	}
	if s.LastFailoverErr != nil &&
		s.LastFailoverErr.StatusCode == http.StatusServiceUnavailable &&
		s.SwitchCount <= s.MaxSwitches {

		// 排除列表全由利润门否决贡献时，清空后会被原样恢复：退避重试拿不到
		// 任何新候选，而利润否决不推进 SwitchCount，退避条件将永远成立。
		// 这里直接判定耗尽，避免每 2s 空转一轮的活锁。
		if s.allExclusionsAreProfitVetoed() {
			logger.FromContext(ctx).Warn("gateway.failover_selection_exhausted_by_profit_veto",
				zap.Int("profit_veto_count", s.profitVetoCount),
				zap.Int("excluded_accounts", len(s.FailedAccountIDs)),
			)
			return FailoverExhausted
		}

		logger.FromContext(ctx).Warn("gateway.failover_single_account_backoff",
			zap.Duration("backoff_delay", singleAccountBackoffDelay),
			zap.Int("switch_count", s.SwitchCount),
			zap.Int("max_switches", s.MaxSwitches),
		)
		if !sleepWithContext(ctx, singleAccountBackoffDelay) {
			return FailoverCanceled
		}
		logger.FromContext(ctx).Warn("gateway.failover_single_account_retry",
			zap.Int("switch_count", s.SwitchCount),
			zap.Int("max_switches", s.MaxSwitches),
		)
		s.FailedAccountIDs = make(map[int64]struct{})
		// 利润门否决的账号不参与退避重试的解除：判定依据（冻结的下游倍率）在
		// 同一请求内不变，放它们回池只会被再次否决。
		for id := range s.profitVetoedAccountIDs {
			s.FailedAccountIDs[id] = struct{}{}
		}
		return FailoverContinue
	}
	s.finalizeAllPendingOutcomes(ctx, gatewayService)
	return FailoverExhausted
}

// RecordSuccessOutcome 将该账号在本次用户请求中的最终结果结算为成功。
// 即使此前因单账号退避记录过失败，最终成功也必须清零连续错误次数。
func (s *FailoverState) RecordSuccessOutcome(ctx context.Context, gatewayService any, accountID int64) {
	if s == nil || accountID <= 0 || ctx == nil || ctx.Err() != nil {
		return
	}
	s.finalizePendingOutcomesExcept(ctx, gatewayService, accountID)
	delete(s.PendingOutcomes, accountID)
	recordFailoverSuccessOutcome(
		ctx,
		gatewayService,
		accountID,
		service.NewAccountFailureStreakEvent(time.Now().UTC()),
	)
	delete(s.RecordedOutcomes, accountID)
}

// RecordTerminalFailureOutcome 记录无法继续切号时已经形成的账号最终失败，例如流内错误。
func (s *FailoverState) RecordTerminalFailureOutcome(ctx context.Context, gatewayService any, accountID int64, failoverErr *service.UpstreamFailoverError) {
	if s == nil || accountID <= 0 || failoverErr == nil || ctx == nil || ctx.Err() != nil {
		return
	}
	s.LastFailoverErr = failoverErr
	s.finalizePendingOutcomesExcept(ctx, gatewayService, accountID)
	delete(s.PendingOutcomes, accountID)
	if _, ok := s.RecordedOutcomes[accountID]; ok {
		return
	}
	if strictScheduler, ok := gatewayService.(FailoverStrictScheduler); ok && strictScheduler.HandleUpstreamFailoverError(ctx, accountID, failoverErr) {
		return
	}
	if managed, blocked, recorded := recordFailoverFailureOutcome(
		ctx,
		gatewayService,
		accountID,
		failoverErr,
		service.NewAccountFailureStreakEvent(time.Now().UTC()),
	); recorded {
		s.RecordedOutcomes[accountID] = failoverRecordedOutcome{managed: managed, blocked: blocked}
	}
}

// RecordOutcomeError 结算明确的非 failover 上游结果。
func (s *FailoverState) RecordOutcomeError(ctx context.Context, gatewayService any, accountID int64, err error, clientDisconnected bool) bool {
	var outcomeErr *service.UpstreamOutcomeError
	if !errors.As(err, &outcomeErr) {
		return false
	}
	if s == nil || outcomeErr == nil || outcomeErr.ClientDisconnect || clientDisconnected || accountID <= 0 || ctx == nil || ctx.Err() != nil {
		return true
	}
	s.finalizePendingOutcomesExcept(ctx, gatewayService, accountID)
	delete(s.PendingOutcomes, accountID)
	if _, recorded := s.RecordedOutcomes[accountID]; recorded {
		return true
	}
	failoverErr := &service.UpstreamFailoverError{
		StatusCode:   outcomeErr.StatusCode,
		ResponseBody: outcomeErr.ResponseBody,
	}
	if strictScheduler, ok := gatewayService.(FailoverStrictScheduler); ok && strictScheduler.HandleUpstreamFailoverError(ctx, accountID, failoverErr) {
		return true
	}
	if managed, blocked, recorded := recordFailoverFailureOutcome(
		ctx,
		gatewayService,
		accountID,
		failoverErr,
		service.NewAccountFailureStreakEvent(time.Now().UTC()),
	); recorded {
		s.RecordedOutcomes[accountID] = failoverRecordedOutcome{managed: managed, blocked: blocked}
	}
	return true
}

func (s *FailoverState) finalizePendingOutcomesExcept(ctx context.Context, gatewayService any, currentAccountID int64) {
	if s == nil || len(s.PendingOutcomes) == 0 || ctx == nil || ctx.Err() != nil {
		return
	}
	for accountID := range s.PendingOutcomes {
		if accountID != currentAccountID {
			s.finalizePendingOutcome(ctx, gatewayService, accountID)
		}
	}
}

func (s *FailoverState) finalizeAllPendingOutcomes(ctx context.Context, gatewayService any) {
	if s == nil || len(s.PendingOutcomes) == 0 || ctx == nil || ctx.Err() != nil {
		return
	}
	accountIDs := make([]int64, 0, len(s.PendingOutcomes))
	for accountID := range s.PendingOutcomes {
		accountIDs = append(accountIDs, accountID)
	}
	for _, accountID := range accountIDs {
		s.finalizePendingOutcome(ctx, gatewayService, accountID)
	}
}

// FinalizePendingOutcomes 在请求任意本地早退时提交尚未结算的账号最终结果。
// 客户端取消时 context 已失效，方法会保持 streak 不变。
func (s *FailoverState) FinalizePendingOutcomes(ctx context.Context, gatewayService any) {
	s.finalizeAllPendingOutcomes(ctx, gatewayService)
}

func (s *FailoverState) finalizePendingOutcome(ctx context.Context, gatewayService any, accountID int64) {
	if s == nil || accountID <= 0 || ctx == nil || ctx.Err() != nil {
		return
	}
	pending, ok := s.PendingOutcomes[accountID]
	if !ok || pending.failoverErr == nil {
		return
	}
	delete(s.PendingOutcomes, accountID)
	if _, recorded := s.RecordedOutcomes[accountID]; recorded {
		return
	}
	if managed, blocked, recorded := recordFailoverFailureOutcome(
		ctx,
		gatewayService,
		accountID,
		pending.failoverErr,
		pending.snapshot.Event,
		pending.snapshot,
	); recorded {
		s.RecordedOutcomes[accountID] = failoverRecordedOutcome{managed: managed, blocked: blocked}
	}
}

func recordFailoverFailureOutcome(
	ctx context.Context,
	gatewayService any,
	accountID int64,
	failoverErr *service.UpstreamFailoverError,
	event service.AccountFailureStreakEvent,
	snapshots ...service.AccountFailureOutcomeSnapshot,
) (managed bool, blocked bool, recorded bool) {
	if len(snapshots) > 0 && snapshots[0].Settings.FailurePolicyRevision > 0 {
		if recorder, ok := gatewayService.(FailoverOutcomeSnapshotRecorder); ok {
			managed, blocked = recorder.RecordUpstreamFailureOutcomeSnapshot(ctx, accountID, failoverErr, snapshots[0])
			return managed, blocked, true
		}
	}
	if recorder, ok := gatewayService.(FailoverOutcomeEventRecorder); ok {
		managed, blocked = recorder.RecordUpstreamFailureOutcomeAt(ctx, accountID, failoverErr, event)
		return managed, blocked, true
	}
	if recorder, ok := gatewayService.(FailoverOutcomeRecorder); ok {
		managed, blocked = recorder.RecordUpstreamFailureOutcome(ctx, accountID, failoverErr)
		return managed, blocked, true
	}
	return false, false, false
}

func recordFailoverSuccessOutcome(
	ctx context.Context,
	gatewayService any,
	accountID int64,
	event service.AccountFailureStreakEvent,
) {
	if recorder, ok := gatewayService.(FailoverSuccessOutcomeEventRecorder); ok {
		recorder.RecordUpstreamSuccessOutcomeAt(ctx, accountID, event)
		return
	}
	if recorder, ok := gatewayService.(FailoverSuccessOutcomeRecorder); ok {
		recorder.RecordUpstreamSuccessOutcome(ctx, accountID)
	}
}

// failoverClientGone 判断下游客户端是否已断开（请求 context 已取消）。
// 客户端断开后 failover 必须静默终止：用已取消的 context 重新选号只会得到
// context.Canceled，并被误报成账号耗尽（通用 502）；上游 detach 的在途请求
// 照常完成计费，但不再为无人接收的响应启动新的上游尝试。
// 响应尚未提交时把状态码标记为 499（client closed request），供访问日志归类。
func failoverClientGone(c *gin.Context) bool {
	if c == nil || c.Request == nil || c.Request.Context().Err() == nil {
		return false
	}
	// 先停 compact 心跳（接管 ResponseWriter，建立 happens-before），与
	// handleStreamingAwareError/errorResponse 等终结路径对齐，避免心跳
	// goroutine 与下面的状态标记并发触碰同一 writer。心跳已提交 200 时
	// 状态码已固化，不再标 499。
	if service.StopOpenAICompactSSEKeepaliveCommitted(c) {
		return true
	}
	if !c.Writer.Written() {
		c.Status(statusClientClosedRequest)
	}
	return true
}

// sleepWithContext 等待指定时长，返回 false 表示 context 已取消。
func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// stagePendingFailureOutcome 复用请求内一次最终结果归因，不参与重试次数或换号决策。
func (s *FailoverState) stagePendingFailureOutcome(ctx context.Context, gatewayService any, accountID int64, failoverErr *service.UpstreamFailoverError) bool {
	event := service.NewAccountFailureStreakEvent(time.Now().UTC())
	snapshot := service.AccountFailureOutcomeSnapshot{Event: event}
	if capturer, ok := gatewayService.(FailoverOutcomeSnapshotCapturer); ok {
		snapshot = capturer.CaptureUpstreamFailureOutcome(ctx, event)
	}
	s.PendingOutcomes[accountID] = failoverPendingOutcome{failoverErr: failoverErr, snapshot: snapshot}
	if policy, ok := gatewayService.(FailoverOutcomePolicy); ok {
		return policy.IsUpstreamFailureOutcomeManaged(ctx, accountID, failoverErr)
	}
	return false
}

// RecordSafeStreamHTTPFailure 只接收原有 HTTP failover，普通 EOF／空闲超时不得进入账号状态码策略。
func (s *FailoverState) RecordSafeStreamHTTPFailure(ctx context.Context, gatewayService TempUnscheduler, accountID int64, err *service.UpstreamFailoverError) {
	if err == nil || err.FirstTokenTimeout || ctx.Err() != nil || !err.ShouldRetryNextAccount() {
		return
	}
	if strict, ok := gatewayService.(FailoverStrictScheduler); ok && strict.HandleUpstreamFailoverError(ctx, accountID, err) {
		s.FailedAccountIDs[accountID] = struct{}{}
		delete(s.PendingOutcomes, accountID)
		return
	}
	s.stagePendingFailureOutcome(ctx, gatewayService, accountID, err)
}
