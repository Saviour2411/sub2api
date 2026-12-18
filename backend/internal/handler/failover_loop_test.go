package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// ---------------------------------------------------------------------------
// Mock
// ---------------------------------------------------------------------------

// mockTempUnscheduler 记录 TempUnscheduleRetryableError 的调用信息。
type mockTempUnscheduler struct {
	calls                []tempUnscheduleCall
	strictUnscheduledIDs []int64
	strictResult         bool
	outcomeCalls         []tempUnscheduleCall
	outcomeManaged       bool
	outcomeBlocked       bool
	outcomeEvents        []service.AccountFailureStreakEvent
	successOutcomeIDs    []int64
	successEvents        []service.AccountFailureStreakEvent
}

type tempUnscheduleCall struct {
	accountID   int64
	failoverErr *service.UpstreamFailoverError
}

func (m *mockTempUnscheduler) TempUnscheduleRetryableError(_ context.Context, accountID int64, failoverErr *service.UpstreamFailoverError) {
	m.calls = append(m.calls, tempUnscheduleCall{accountID: accountID, failoverErr: failoverErr})
}

func (m *mockTempUnscheduler) HandleUpstreamFailoverError(_ context.Context, accountID int64, _ *service.UpstreamFailoverError) bool {
	m.strictUnscheduledIDs = append(m.strictUnscheduledIDs, accountID)
	return m.strictResult
}

func (m *mockTempUnscheduler) RecordUpstreamFailureOutcome(_ context.Context, accountID int64, failoverErr *service.UpstreamFailoverError) (bool, bool) {
	m.outcomeCalls = append(m.outcomeCalls, tempUnscheduleCall{accountID: accountID, failoverErr: failoverErr})
	return m.outcomeManaged, m.outcomeBlocked
}

func (m *mockTempUnscheduler) RecordUpstreamFailureOutcomeAt(
	ctx context.Context,
	accountID int64,
	failoverErr *service.UpstreamFailoverError,
	event service.AccountFailureStreakEvent,
) (bool, bool) {
	m.outcomeEvents = append(m.outcomeEvents, event)
	return m.RecordUpstreamFailureOutcome(ctx, accountID, failoverErr)
}

func (m *mockTempUnscheduler) RecordUpstreamSuccessOutcome(_ context.Context, accountID int64) {
	m.successOutcomeIDs = append(m.successOutcomeIDs, accountID)
}

func (m *mockTempUnscheduler) RecordUpstreamSuccessOutcomeAt(
	ctx context.Context,
	accountID int64,
	event service.AccountFailureStreakEvent,
) {
	m.successEvents = append(m.successEvents, event)
	m.RecordUpstreamSuccessOutcome(ctx, accountID)
}

func (m *mockTempUnscheduler) IsUpstreamFailureOutcomeManaged(_ context.Context, _ int64, _ *service.UpstreamFailoverError) bool {
	return m.outcomeManaged
}

func TestSameAccountRetryDelayFor(t *testing.T) {
	capacityErr := &service.UpstreamFailoverError{RequestScopedTransient: true}

	for _, tc := range []struct {
		name       string
		retryCount int
		want       time.Duration
	}{
		{name: "first retry", retryCount: 1, want: 500 * time.Millisecond},
		{name: "second retry", retryCount: 2, want: time.Second},
		{name: "third retry", retryCount: 3, want: 2 * time.Second},
		{name: "fourth retry", retryCount: 4, want: 4 * time.Second},
		{name: "fifth retry", retryCount: 5, want: 8 * time.Second},
		{name: "capped retry", retryCount: 10, want: 8 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, sameAccountRetryDelayFor(capacityErr, tc.retryCount))
		})
	}

	t.Run("non request scoped errors keep fixed delay", func(t *testing.T) {
		require.Equal(t, 500*time.Millisecond, sameAccountRetryDelayFor(&service.UpstreamFailoverError{}, 10))
	})

	t.Run("nil error keeps fixed delay", func(t *testing.T) {
		require.Equal(t, 500*time.Millisecond, sameAccountRetryDelayFor(nil, 10))
	})

	t.Run("explicit oauth delay wins", func(t *testing.T) {
		err := &service.UpstreamFailoverError{SameAccountRetryDelay: 3 * time.Second}
		require.Equal(t, 3*time.Second, sameAccountRetryDelayFor(err, 1))
	})
}

func TestSameAccountRetryAllowedUsesDeadlineInsteadOfPoolCount(t *testing.T) {
	err := &service.UpstreamFailoverError{
		RetryableOnSameAccount:   true,
		SameAccountRetryDeadline: time.Now().Add(time.Minute),
	}
	require.True(t, sameAccountRetryAllowed(err, 100, 0))
	require.True(t, sameAccountRetryAllowed(err, 100, maxSameAccountRetries))
	err.SameAccountRetryDeadline = time.Now().Add(-time.Second)
	require.False(t, sameAccountRetryAllowed(err, 0, 100))
}

func TestSameAccountRetryAllowedRequiresOptInAndDefaultsToCountLimit(t *testing.T) {
	err := &service.UpstreamFailoverError{SameAccountRetryDeadline: time.Now().Add(time.Minute)}
	require.False(t, sameAccountRetryAllowed(err, 0, maxSameAccountRetries))

	err.RetryableOnSameAccount = true
	err.SameAccountRetryDeadline = time.Time{}
	require.True(t, sameAccountRetryAllowed(err, maxSameAccountRetries-1, maxSameAccountRetries))
	require.False(t, sameAccountRetryAllowed(err, maxSameAccountRetries, maxSameAccountRetries))
}

func TestSameAccountRetryAllowedHonorsErrorMaxBeforeDeadline(t *testing.T) {
	err := &service.UpstreamFailoverError{
		RetryableOnSameAccount:   true,
		SameAccountRetryDeadline: time.Now().Add(time.Minute),
		SameAccountRetryMax:      1,
	}
	require.True(t, sameAccountRetryAllowed(err, 0, maxSameAccountRetries))
	require.False(t, sameAccountRetryAllowed(err, 1, maxSameAccountRetries))
	require.False(t, sameAccountRetryAllowed(err, 0, 0), "an explicit zero retry budget remains disabled")
}

func TestSameAccountRetryDeadlineAllows(t *testing.T) {
	require.True(t, sameAccountRetryDeadlineAllows(&service.UpstreamFailoverError{}))
	require.True(t, sameAccountRetryDeadlineAllows(&service.UpstreamFailoverError{
		SameAccountRetryDeadline: time.Now().Add(time.Second),
	}))
	require.False(t, sameAccountRetryDeadlineAllows(&service.UpstreamFailoverError{
		SameAccountRetryDeadline: time.Now().Add(-time.Second),
	}))
}

func TestEffectiveSameAccountRetryLimitHonorsErrorCapAndDisabledAccount(t *testing.T) {
	account := &service.Account{Type: service.AccountTypeAPIKey, Credentials: map[string]any{"pool_mode": true, "pool_mode_retry_count": float64(3)}}
	require.Equal(t, 1, effectiveSameAccountRetryLimit(&service.UpstreamFailoverError{SameAccountRetryMax: 1}, account))
	account.Credentials["pool_mode_retry_count"] = float64(0)
	require.Equal(t, 0, effectiveSameAccountRetryLimit(&service.UpstreamFailoverError{SameAccountRetryMax: 1}, account))
}

// TestSameAccountRetryLogLimitMatchesEnforcedBudget is the #9245 regression:
// an OAuth 429 transient error carries a deadline window, and
// sameAccountRetryAllowed then ignores the pool-mode retry count. Logging that
// count as retry_limit produced lines such as retry_limit=3 retry_count=80,
// which read as a bug in bug reports and made incident triage ambiguous.
func TestSameAccountRetryLogLimitMatchesEnforcedBudget(t *testing.T) {
	t.Run("deadline bound budget reports no count cap", func(t *testing.T) {
		err := &service.UpstreamFailoverError{
			RetryableOnSameAccount:   true,
			SameAccountRetryDeadline: time.Now().Add(2 * time.Minute),
		}
		require.Equal(t, -1, sameAccountRetryLogLimit(err, maxSameAccountRetries))
		// The reported limit must not contradict the enforced budget.
		require.True(t, sameAccountRetryAllowed(err, 80, maxSameAccountRetries))
		require.Greater(t, sameAccountRetryBudgetRemaining(err), time.Minute)
	})

	t.Run("error specific cap is the reported limit", func(t *testing.T) {
		err := &service.UpstreamFailoverError{
			RetryableOnSameAccount:   true,
			SameAccountRetryDeadline: time.Now().Add(time.Minute),
			SameAccountRetryMax:      1,
		}
		require.Equal(t, 1, sameAccountRetryLogLimit(err, maxSameAccountRetries))
		require.False(t, sameAccountRetryAllowed(err, 1, maxSameAccountRetries))
		// Count-bound budgets do not carry a remaining window.
		require.Equal(t, time.Duration(0), sameAccountRetryBudgetRemaining(err))
	})

	t.Run("count bound budget reports the pool limit", func(t *testing.T) {
		err := &service.UpstreamFailoverError{RetryableOnSameAccount: true}
		require.Equal(t, maxSameAccountRetries, sameAccountRetryLogLimit(err, maxSameAccountRetries))
		require.Equal(t, time.Duration(0), sameAccountRetryBudgetRemaining(err))
	})

	t.Run("error cap above the pool limit keeps the pool limit", func(t *testing.T) {
		err := &service.UpstreamFailoverError{RetryableOnSameAccount: true, SameAccountRetryMax: 5}
		require.Equal(t, maxSameAccountRetries, sameAccountRetryLogLimit(err, maxSameAccountRetries))
		require.True(t, sameAccountRetryAllowed(err, maxSameAccountRetries-1, maxSameAccountRetries))
		require.False(t, sameAccountRetryAllowed(err, maxSameAccountRetries, maxSameAccountRetries))
	})

	t.Run("disabled budget stays zero", func(t *testing.T) {
		err := &service.UpstreamFailoverError{RetryableOnSameAccount: true, SameAccountRetryMax: 1}
		require.Equal(t, 0, sameAccountRetryLogLimit(err, 0))
	})

	t.Run("nil error keeps the caller limit", func(t *testing.T) {
		require.Equal(t, maxSameAccountRetries, sameAccountRetryLogLimit(nil, maxSameAccountRetries))
		require.Equal(t, time.Duration(0), sameAccountRetryBudgetRemaining(nil))
	})

	t.Run("elapsed deadline reports no remaining budget", func(t *testing.T) {
		err := &service.UpstreamFailoverError{SameAccountRetryDeadline: time.Now().Add(-time.Second)}
		require.Equal(t, time.Duration(0), sameAccountRetryBudgetRemaining(err))
		require.False(t, sameAccountRetryAllowed(err, 0, maxSameAccountRetries))
	})
}

// TestHandleFailoverErrorLogsEffectiveRetryBudget pins the log wiring itself:
// the failover actor reports a deadline-bound budget as unbounded (-1) and
// carries the remaining window, instead of echoing the pool-mode count (#9245).
func TestHandleFailoverErrorLogsEffectiveRetryBudget(t *testing.T) {
	core, observed := observer.New(zap.WarnLevel)
	ctx := logger.IntoContext(context.Background(), zap.New(core))

	mock := &mockTempUnscheduler{}
	fs := NewFailoverState(3, false)
	err := newTestFailoverErr(http.StatusTooManyRequests, true, false)
	err.SameAccountRetryDeadline = time.Now().Add(time.Minute)
	err.SameAccountRetryDelay = time.Nanosecond

	fs.HandleFailoverError(ctx, mock, 100, "openai", err, maxSameAccountRetries)

	entries := observed.FilterMessage("gateway.failover_same_account_retry").All()
	require.Len(t, entries, 1)
	retryMax, retryCount, budgetRemaining := int64(-99), int64(-99), int64(-99)
	for _, field := range entries[0].Context {
		switch field.Key {
		case "same_account_retry_max":
			retryMax = field.Integer
		case "same_account_retry_count":
			retryCount = field.Integer
		case "retry_budget_remaining":
			budgetRemaining = field.Integer
		}
	}
	require.Equal(t, int64(-1), retryMax, "a deadline-bound budget must not report the pool-mode count")
	require.Equal(t, int64(1), retryCount)
	require.Greater(t, budgetRemaining, int64(0))
	require.Zero(t, fs.SwitchCount)
}

// ---------------------------------------------------------------------------
// Helper
// ---------------------------------------------------------------------------

func newTestFailoverErr(statusCode int, retryable, forceBilling bool) *service.UpstreamFailoverError {
	return &service.UpstreamFailoverError{
		StatusCode:             statusCode,
		RetryableOnSameAccount: retryable,
		ForceCacheBilling:      forceBilling,
	}
}

// ---------------------------------------------------------------------------
// NewFailoverState 测试
// ---------------------------------------------------------------------------

func TestNewFailoverState(t *testing.T) {
	t.Run("初始化字段正确", func(t *testing.T) {
		fs := NewFailoverState(5, true)
		require.Equal(t, 5, fs.MaxSwitches)
		require.Equal(t, 0, fs.SwitchCount)
		require.NotNil(t, fs.FailedAccountIDs)
		require.Empty(t, fs.FailedAccountIDs)
		require.NotNil(t, fs.SameAccountRetryCount)
		require.Empty(t, fs.SameAccountRetryCount)
		require.NotNil(t, fs.RecordedOutcomes)
		require.Empty(t, fs.RecordedOutcomes)
		require.NotNil(t, fs.PendingOutcomes)
		require.Empty(t, fs.PendingOutcomes)
		require.Nil(t, fs.LastFailoverErr)
		require.False(t, fs.ForceCacheBilling)
		require.True(t, fs.hasBoundSession)
	})

	t.Run("无绑定会话", func(t *testing.T) {
		fs := NewFailoverState(3, false)
		require.Equal(t, 3, fs.MaxSwitches)
		require.False(t, fs.hasBoundSession)
	})

	t.Run("零最大切换次数", func(t *testing.T) {
		fs := NewFailoverState(0, false)
		require.Equal(t, 0, fs.MaxSwitches)
	})
}

// ---------------------------------------------------------------------------
// sleepWithContext 测试
// ---------------------------------------------------------------------------

func TestSleepWithContext(t *testing.T) {
	t.Run("零时长立即返回true", func(t *testing.T) {
		start := time.Now()
		ok := sleepWithContext(context.Background(), 0)
		require.True(t, ok)
		require.Less(t, time.Since(start), 50*time.Millisecond)
	})

	t.Run("负时长立即返回true", func(t *testing.T) {
		start := time.Now()
		ok := sleepWithContext(context.Background(), -1*time.Second)
		require.True(t, ok)
		require.Less(t, time.Since(start), 50*time.Millisecond)
	})

	t.Run("正常等待后返回true", func(t *testing.T) {
		start := time.Now()
		ok := sleepWithContext(context.Background(), 50*time.Millisecond)
		elapsed := time.Since(start)
		require.True(t, ok)
		require.GreaterOrEqual(t, elapsed, 40*time.Millisecond)
		require.Less(t, elapsed, 500*time.Millisecond)
	})

	t.Run("已取消context立即返回false", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		start := time.Now()
		ok := sleepWithContext(ctx, 5*time.Second)
		require.False(t, ok)
		require.Less(t, time.Since(start), 50*time.Millisecond)
	})

	t.Run("等待期间context取消返回false", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel()
		}()

		start := time.Now()
		ok := sleepWithContext(ctx, 5*time.Second)
		elapsed := time.Since(start)
		require.False(t, ok)
		require.Less(t, elapsed, 500*time.Millisecond)
	})
}

// ---------------------------------------------------------------------------
// HandleFailoverError — 基本切换流程
// ---------------------------------------------------------------------------

func TestHandleFailoverError_BasicSwitch(t *testing.T) {
	t.Run("显式停止不切换账号且旧错误默认仍切换", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		stopErr := &service.UpstreamFailoverError{
			Stage:             service.GatewayFailureStageAccountAuth,
			Scope:             service.GatewayFailureScopeProvider,
			NextAccountAction: service.NextAccountStop,
		}

		action := fs.HandleFailoverError(context.Background(), mock, 100, service.PlatformGrok, stopErr, maxSameAccountRetries)

		require.Equal(t, FailoverExhausted, action)
		require.Zero(t, fs.SwitchCount)
		require.Empty(t, fs.FailedAccountIDs)
		require.Equal(t, stopErr, fs.LastFailoverErr)

		legacyErr := newTestFailoverErr(http.StatusTooManyRequests, false, false)
		action = fs.HandleFailoverError(context.Background(), mock, 100, service.PlatformGrok, legacyErr, maxSameAccountRetries)

		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SwitchCount)
		require.Contains(t, fs.FailedAccountIDs, int64(100))
	})

	t.Run("已取消的认证失败不改变切换状态", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := &service.UpstreamFailoverError{
			Stage:             service.GatewayFailureStageAccountAuth,
			Scope:             service.GatewayFailureScopeAccount,
			NextAccountAction: service.NextAccountRetry,
		}

		action := fs.HandleFailoverError(ctx, mock, 101, service.PlatformGrok, err, maxSameAccountRetries)

		require.Equal(t, FailoverCanceled, action)
		require.Zero(t, fs.SwitchCount)
		require.Empty(t, fs.FailedAccountIDs)
		require.Nil(t, fs.LastFailoverErr)
		require.Empty(t, mock.calls)
	})

	t.Run("非重试错误_非Antigravity_直接切换", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(500, false, false)

		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)

		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SwitchCount)
		require.Contains(t, fs.FailedAccountIDs, int64(100))
		require.Equal(t, err, fs.LastFailoverErr)
		require.False(t, fs.ForceCacheBilling)
		require.Empty(t, mock.calls, "不应调用 TempUnschedule")
	})

	t.Run("非重试错误_Antigravity_第一次切换无延迟", func(t *testing.T) {
		// switchCount 从 0→1 时，sleepFailoverDelay(ctx, 1) 的延时 = (1-1)*1s = 0
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(500, false, false)

		start := time.Now()
		action := fs.HandleFailoverError(context.Background(), mock, 100, service.PlatformAntigravity, err, maxSameAccountRetries)
		elapsed := time.Since(start)

		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SwitchCount)
		require.Less(t, elapsed, 200*time.Millisecond, "第一次切换延迟应为 0")
	})

	t.Run("非重试错误_Antigravity_第二次切换有1秒延迟", func(t *testing.T) {
		// switchCount 从 1→2 时，sleepFailoverDelay(ctx, 2) 的延时 = (2-1)*1s = 1s
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		fs.SwitchCount = 1 // 模拟已切换一次

		err := newTestFailoverErr(500, false, false)
		start := time.Now()
		action := fs.HandleFailoverError(context.Background(), mock, 200, service.PlatformAntigravity, err, maxSameAccountRetries)
		elapsed := time.Since(start)

		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 2, fs.SwitchCount)
		require.GreaterOrEqual(t, elapsed, 800*time.Millisecond, "第二次切换延迟应约 1s")
		require.Less(t, elapsed, 3*time.Second)
	})

	t.Run("连续切换直到耗尽", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(2, false)

		// 第一次切换：0→1
		err1 := newTestFailoverErr(500, false, false)
		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err1, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SwitchCount)

		// 第二次切换：1→2
		err2 := newTestFailoverErr(502, false, false)
		action = fs.HandleFailoverError(context.Background(), mock, 200, "openai", err2, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 2, fs.SwitchCount)

		// 第三次已耗尽：SwitchCount(2) >= MaxSwitches(2)
		err3 := newTestFailoverErr(503, false, false)
		action = fs.HandleFailoverError(context.Background(), mock, 300, "openai", err3, maxSameAccountRetries)
		require.Equal(t, FailoverExhausted, action)
		require.Equal(t, 2, fs.SwitchCount, "耗尽时不应继续递增")

		// 验证失败账号列表
		require.Len(t, fs.FailedAccountIDs, 3)
		require.Contains(t, fs.FailedAccountIDs, int64(100))
		require.Contains(t, fs.FailedAccountIDs, int64(200))
		require.Contains(t, fs.FailedAccountIDs, int64(300))

		// LastFailoverErr 应为最后一次的错误
		require.Equal(t, err3, fs.LastFailoverErr)
	})

	t.Run("MaxSwitches为0时首次即耗尽", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(0, false)
		err := newTestFailoverErr(500, false, false)

		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		require.Equal(t, FailoverExhausted, action)
		require.Equal(t, 0, fs.SwitchCount)
		require.Contains(t, fs.FailedAccountIDs, int64(100))
	})
}

// ---------------------------------------------------------------------------
// HandleFailoverError — 缓存计费 (ForceCacheBilling)
// ---------------------------------------------------------------------------

func TestHandleFailoverError_CacheBilling(t *testing.T) {
	t.Run("粘性会话实际切换也不启用缓存价补偿", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true) // hasBoundSession=true
		err := newTestFailoverErr(500, false, false)

		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		require.False(t, fs.ForceCacheBilling)
		require.Equal(t, 1, fs.SwitchCount)
	})

	t.Run("同账号重试时仅凭hasBoundSession不设置ForceCacheBilling", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)
		err := newTestFailoverErr(400, true, false)

		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)

		require.False(t, fs.ForceCacheBilling)
		require.Zero(t, fs.SwitchCount)
	})

	t.Run("OAuth deadline存在时不按普通计数切换", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)
		fs.SameAccountRetryCount[100] = maxSameAccountRetries
		err := newTestFailoverErr(http.StatusTooManyRequests, true, false)
		err.SameAccountRetryDeadline = time.Now().Add(time.Minute)
		err.SameAccountRetryDelay = time.Nanosecond

		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)

		require.False(t, fs.ForceCacheBilling)
		require.Zero(t, fs.SwitchCount)
		require.Equal(t, maxSameAccountRetries+1, fs.SameAccountRetryCount[100])
		require.Empty(t, mock.calls)
	})

	t.Run("同账号重试耗尽后仍不启用缓存价补偿", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)
		err := newTestFailoverErr(400, true, false)

		for i := 0; i < maxSameAccountRetries; i++ {
			fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
			require.False(t, fs.ForceCacheBilling)
		}
		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)

		require.False(t, fs.ForceCacheBilling)
		require.Equal(t, 1, fs.SwitchCount)
	})

	t.Run("忽略错误中的旧缓存补偿标记", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(500, false, true) // ForceCacheBilling=true

		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		require.False(t, fs.ForceCacheBilling)
	})

	t.Run("同账号重试也忽略旧缓存补偿标记", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)
		err := newTestFailoverErr(400, true, true)

		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)

		require.False(t, fs.ForceCacheBilling)
		require.Zero(t, fs.SwitchCount)
	})

	t.Run("两者均为false时不设置", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(500, false, false)

		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		require.False(t, fs.ForceCacheBilling)
	})

	t.Run("连续切号不累积缓存补偿状态", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)

		// 第一次错误携带旧标记，也不能改变计费。
		err1 := newTestFailoverErr(500, false, true)
		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err1, maxSameAccountRetries)
		require.False(t, fs.ForceCacheBilling)

		// 下一次错误仍按真实用量结算。
		err2 := newTestFailoverErr(502, false, false)
		fs.HandleFailoverError(context.Background(), mock, 200, "openai", err2, maxSameAccountRetries)
		require.False(t, fs.ForceCacheBilling, "多次故障切换不应启用缓存价补偿")
	})
}

// ---------------------------------------------------------------------------
// ForceCacheBillingFor — 最终服务账号与粘性绑定账号 (#9298)
// ---------------------------------------------------------------------------

func TestFailoverState_ForceCacheBillingFor(t *testing.T) {
	const boundID, otherID = int64(100), int64(200)

	t.Run("旧标志不改变任何账号的用量分类", func(t *testing.T) {
		fs := NewFailoverState(3, true)
		fs.SetBoundAccountID(boundID)
		require.Equal(t, boundID, fs.boundAccountID)
		fs.ForceCacheBilling = true
		require.False(t, fs.ForceCacheBillingFor(boundID))
		require.False(t, fs.ForceCacheBillingFor(otherID))
	})

	t.Run("切换后回到原绑定账号时不强制缓存计费", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)
		fs.SetBoundAccountID(boundID)

		// 绑定 A 时先调度到 B，B 返回 429 → 切换回 A。
		err := newTestFailoverErr(http.StatusTooManyRequests, false, false)
		require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, otherID, "anthropic", err, maxSameAccountRetries))

		require.False(t, fs.ForceCacheBilling)
		require.False(t, fs.ForceCacheBillingFor(boundID), "原绑定账号的上游 usage 已反映真实缓存命中")
	})

	t.Run("原绑定账号失败后由其他账号完成也不强制缓存计费", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)
		fs.SetBoundAccountID(boundID)

		err := newTestFailoverErr(500, false, false)
		require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, boundID, "anthropic", err, maxSameAccountRetries))

		require.False(t, fs.ForceCacheBillingFor(otherID))
	})

	t.Run("显式标记在回到原绑定账号时同样不强制", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)
		fs.SetBoundAccountID(boundID)

		err := newTestFailoverErr(503, false, true)
		fs.HandleFailoverError(context.Background(), mock, otherID, service.PlatformAntigravity, err, maxSameAccountRetries)

		require.False(t, fs.ForceCacheBillingFor(boundID))
		require.False(t, fs.ForceCacheBillingFor(otherID))
	})

	t.Run("无绑定会话时保持原行为", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		fs.SetBoundAccountID(boundID) // hasBoundSession=false 时忽略

		err := newTestFailoverErr(500, false, true)
		fs.HandleFailoverError(context.Background(), mock, otherID, "openai", err, maxSameAccountRetries)

		require.False(t, fs.ForceCacheBillingFor(boundID))
		require.False(t, fs.ForceCacheBillingFor(otherID))
	})

	t.Run("未记录绑定账号ID时保持原行为", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true)

		err := newTestFailoverErr(500, false, false)
		fs.HandleFailoverError(context.Background(), mock, otherID, "openai", err, maxSameAccountRetries)

		require.False(t, fs.ForceCacheBillingFor(boundID))
	})

	t.Run("未触发强制缓存计费时任何账号都不强制", func(t *testing.T) {
		fs := NewFailoverState(3, true)
		fs.SetBoundAccountID(boundID)

		require.False(t, fs.ForceCacheBillingFor(boundID))
		require.False(t, fs.ForceCacheBillingFor(otherID))
	})
}

// ---------------------------------------------------------------------------
// HandleFailoverError — 同账号重试 (RetryableOnSameAccount)
// ---------------------------------------------------------------------------

func TestHandleFailoverError_SameAccountRetry(t *testing.T) {
	t.Run("第一次重试返回FailoverContinue", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(400, true, false)

		start := time.Now()
		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		elapsed := time.Since(start)

		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SameAccountRetryCount[100])
		require.Equal(t, 0, fs.SwitchCount, "同账号重试不应增加切换计数")
		require.NotContains(t, fs.FailedAccountIDs, int64(100), "同账号重试不应加入失败列表")
		require.Empty(t, mock.calls, "同账号重试期间不应调用 TempUnschedule")
		require.Empty(t, mock.outcomeCalls, "同账号重试期间不应累计连续错误")
		// 验证等待了 sameAccountRetryDelay (500ms)
		require.GreaterOrEqual(t, elapsed, 400*time.Millisecond)
		require.Less(t, elapsed, 2*time.Second)
	})

	t.Run("达到最大重试次数前均返回FailoverContinue", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(400, true, false)

		for i := 1; i <= maxSameAccountRetries; i++ {
			action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
			require.Equal(t, FailoverContinue, action)
			require.Equal(t, i, fs.SameAccountRetryCount[100])
		}

		require.Empty(t, mock.calls, "达到最大重试次数前均不应调用 TempUnschedule")
	})

	t.Run("超过最大重试次数后触发TempUnschedule并切换", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(400, true, false)

		for i := 0; i < maxSameAccountRetries; i++ {
			fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		}
		require.Equal(t, maxSameAccountRetries, fs.SameAccountRetryCount[100])

		// 第 maxSameAccountRetries+1 次：重试耗尽，应切换账号
		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SwitchCount)
		require.Contains(t, fs.FailedAccountIDs, int64(100))

		// 验证 TempUnschedule 被调用
		require.Len(t, mock.calls, 1)
		require.Equal(t, int64(100), mock.calls[0].accountID)
		require.Equal(t, err, mock.calls[0].failoverErr)
		require.Empty(t, mock.outcomeCalls, "账号仍可能在本次请求中被重新选中，切号时不得提前结算")

		fs.FinalizePendingOutcomes(context.Background(), mock)
		require.Len(t, mock.outcomeCalls, 1)
		require.Equal(t, int64(100), mock.outcomeCalls[0].accountID)
	})

	t.Run("不同账号独立跟踪重试次数", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(5, false)
		err := newTestFailoverErr(400, true, false)

		// 账号 100 第一次重试
		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SameAccountRetryCount[100])

		// 账号 200 第一次重试（独立计数）
		action = fs.HandleFailoverError(context.Background(), mock, 200, "openai", err, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SameAccountRetryCount[200])
		require.Equal(t, 1, fs.SameAccountRetryCount[100], "账号 100 的计数不应受影响")
	})

	t.Run("重试耗尽后再次遇到同账号_直接切换", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(5, false)
		err := newTestFailoverErr(400, true, false)

		// 耗尽账号 100 的重试
		for i := 0; i < maxSameAccountRetries; i++ {
			fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		}
		// 第 maxSameAccountRetries+1 次: 重试耗尽 → 切换
		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)

		// 再次遇到账号 100，计数仍为 maxSameAccountRetries，条件不满足 → 直接切换
		action = fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.Len(t, mock.calls, 2, "第二次耗尽也应调用 TempUnschedule")
	})

	t.Run("尊重账号级retryLimit_配置1次只重试1次", func(t *testing.T) {
		// 回归测试：Anthropic 等路径此前硬编码同账号重试 3 次，忽略账号
		// pool_mode_retry_count 配置。此处验证传入 retryLimit=1 时只重试 1 次即切换。
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(5, false)
		err := newTestFailoverErr(403, true, false)
		const retryLimit = 1

		// 第 1 次：同账号重试
		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, retryLimit)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SameAccountRetryCount[100])
		require.Equal(t, 0, fs.SwitchCount, "首次重试不应切换账号")
		require.Empty(t, mock.calls, "未耗尽前不应 TempUnschedule")

		// 第 2 次：已达上限 1 → 不再同账号重试，直接切换 + TempUnschedule
		action = fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, retryLimit)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SameAccountRetryCount[100], "重试计数不应超过 retryLimit")
		require.Equal(t, 1, fs.SwitchCount, "重试耗尽应切换账号")
		require.Contains(t, fs.FailedAccountIDs, int64(100))
		require.Len(t, mock.calls, 1, "重试耗尽应触发 TempUnschedule")
	})

	t.Run("retryLimit为0时立即切换不重试", func(t *testing.T) {
		// pool_mode_retry_count=0 表示关闭同账号重试（如 GPT Image 账号）。
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(5, false)
		err := newTestFailoverErr(403, true, false)

		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, 0)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 0, fs.SameAccountRetryCount[100], "retryLimit=0 不应发生同账号重试")
		require.Equal(t, 1, fs.SwitchCount, "应立即切换账号")
		require.Len(t, mock.calls, 1, "应立即 TempUnschedule")
	})
}

func TestHandleFailoverError_UsesAccountRetryLimit(t *testing.T) {
	mock := &mockTempUnscheduler{}
	fs := NewFailoverState(3, false)
	err := newTestFailoverErr(502, true, false)

	action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, 0)

	require.Equal(t, FailoverContinue, action)
	require.Zero(t, fs.SameAccountRetryCount[100])
	require.Len(t, mock.calls, 1)
	require.Contains(t, fs.FailedAccountIDs, int64(100))
}

func TestHandleFailoverError_StrictFailureSchedulingSkipsSameAccountRetry(t *testing.T) {
	mock := &mockTempUnscheduler{strictResult: true}
	fs := NewFailoverState(3, false)
	err := newTestFailoverErr(502, true, false)

	action := fs.HandleFailoverError(context.Background(), mock, 42, "openai", err, maxSameAccountRetries)

	require.Equal(t, FailoverContinue, action)
	require.Equal(t, []int64{42}, mock.strictUnscheduledIDs)
	require.Empty(t, mock.calls)
	require.Empty(t, mock.outcomeCalls)
	require.Zero(t, fs.SameAccountRetryCount[42])
	require.Contains(t, fs.FailedAccountIDs, int64(42))
	require.Equal(t, 1, fs.SwitchCount)
}

func TestHandleFailoverError_ConsecutivePolicySuppressesLegacyTempUnschedule(t *testing.T) {
	mock := &mockTempUnscheduler{outcomeManaged: true}
	fs := NewFailoverState(3, false)
	err := newTestFailoverErr(502, true, false)

	action := fs.HandleFailoverError(context.Background(), mock, 42, "openai", err, 0)

	require.Equal(t, FailoverContinue, action)
	require.Empty(t, mock.outcomeCalls)
	require.Empty(t, mock.calls)
	require.Contains(t, fs.FailedAccountIDs, int64(42))

	fs.FinalizePendingOutcomes(context.Background(), mock)
	require.Len(t, mock.outcomeCalls, 1)
}

func TestHandleFailoverError_ConsecutivePolicyBlocksAtThreshold(t *testing.T) {
	mock := &mockTempUnscheduler{outcomeManaged: true, outcomeBlocked: true}
	fs := NewFailoverState(3, false)
	err := newTestFailoverErr(502, true, false)

	action := fs.HandleFailoverError(context.Background(), mock, 42, "openai", err, 0)

	require.Equal(t, FailoverContinue, action)
	require.Empty(t, mock.outcomeCalls)
	require.Empty(t, mock.calls)
	require.Contains(t, fs.FailedAccountIDs, int64(42))

	fs.FinalizePendingOutcomes(context.Background(), mock)
	require.Len(t, mock.outcomeCalls, 1)
}

func TestHandleFailoverError_DefersSingleAccount503UntilFinalOutcome(t *testing.T) {
	mock := &mockTempUnscheduler{outcomeManaged: true}
	fs := NewFailoverState(3, false)
	err := newTestFailoverErr(503, false, false)

	require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, 42, "openai", err, 0))
	fs.FailedAccountIDs = make(map[int64]struct{})
	require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, 42, "openai", err, 0))
	require.Empty(t, mock.outcomeCalls)

	fs.RecordSuccessOutcome(context.Background(), mock, 42)
	require.Empty(t, mock.outcomeCalls)
	require.Equal(t, []int64{42}, mock.successOutcomeIDs)
}

func TestHandleFailoverError_DefersPendingOutcomesAcrossAccountsUntilRequestFinal(t *testing.T) {
	mock := &mockTempUnscheduler{outcomeManaged: true}
	fs := NewFailoverState(3, false)

	require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, 42, "openai", newTestFailoverErr(503, false, false), 0))
	require.Empty(t, mock.outcomeCalls)
	require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, 43, "openai", newTestFailoverErr(502, false, false), 0))
	require.Empty(t, mock.outcomeCalls)

	fs.FinalizePendingOutcomes(context.Background(), mock)
	require.Len(t, mock.outcomeCalls, 2)
	results := make(map[int64]int, len(mock.outcomeCalls))
	for _, call := range mock.outcomeCalls {
		results[call.accountID] = call.failoverErr.StatusCode
	}
	require.Equal(t, map[int64]int{42: 503, 43: 502}, results)
}

func TestHandleFailoverError_ReselectedAccountUsesLastOutcomeOnce(t *testing.T) {
	mock := &mockTempUnscheduler{outcomeManaged: true}
	fs := NewFailoverState(5, false)

	require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, 42, "openai", newTestFailoverErr(503, false, false), 0))
	require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, 43, "openai", newTestFailoverErr(503, false, false), 0))
	fs.FailedAccountIDs = make(map[int64]struct{})
	require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, 42, "openai", newTestFailoverErr(500, false, false), 0))

	fs.FinalizePendingOutcomes(context.Background(), mock)
	require.Len(t, mock.outcomeCalls, 2)
	results := make(map[int64]int, len(mock.outcomeCalls))
	for _, call := range mock.outcomeCalls {
		results[call.accountID] = call.failoverErr.StatusCode
	}
	require.Equal(t, map[int64]int{42: 500, 43: 503}, results)
}

func TestFailoverStatePendingOutcomePreservesFormationEvent(t *testing.T) {
	mock := &mockTempUnscheduler{outcomeManaged: true}
	fs := NewFailoverState(3, false)
	require.Equal(t, FailoverContinue, fs.HandleFailoverError(
		context.Background(),
		mock,
		42,
		"openai",
		newTestFailoverErr(503, false, false),
		0,
	))
	formed := fs.PendingOutcomes[42].snapshot.Event
	require.False(t, formed.OccurredAt.IsZero())
	require.NotEmpty(t, formed.ID)

	time.Sleep(2 * time.Millisecond)
	fs.FinalizePendingOutcomes(context.Background(), mock)

	require.Equal(t, []service.AccountFailureStreakEvent{formed}, mock.outcomeEvents)
}

func TestFailoverStateFinalizePendingOutcomes_ClientCanceledDoesNotRecord(t *testing.T) {
	mock := &mockTempUnscheduler{outcomeManaged: true}
	fs := NewFailoverState(3, false)
	require.Equal(t, FailoverContinue, fs.HandleFailoverError(context.Background(), mock, 42, "openai", newTestFailoverErr(503, false, false), 0))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fs.FinalizePendingOutcomes(ctx, mock)

	require.Empty(t, mock.outcomeCalls)
	require.Contains(t, fs.PendingOutcomes, int64(42))
}

// ---------------------------------------------------------------------------
// HandleFailoverError — TempUnschedule 调用验证
// ---------------------------------------------------------------------------

func TestHandleFailoverError_TempUnschedule(t *testing.T) {
	t.Run("非重试错误不调用TempUnschedule", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(500, false, false) // RetryableOnSameAccount=false

		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		require.Empty(t, mock.calls)
	})

	t.Run("重试错误耗尽后调用TempUnschedule_传入正确参数", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(502, true, false)

		for i := 0; i < maxSameAccountRetries; i++ {
			fs.HandleFailoverError(context.Background(), mock, 42, "openai", err, maxSameAccountRetries)
		}
		// 再次触发时才会执行 TempUnschedule + 切换
		fs.HandleFailoverError(context.Background(), mock, 42, "openai", err, maxSameAccountRetries)

		require.Len(t, mock.calls, 1)
		require.Equal(t, int64(42), mock.calls[0].accountID)
		require.Equal(t, 502, mock.calls[0].failoverErr.StatusCode)
		require.True(t, mock.calls[0].failoverErr.RetryableOnSameAccount)
	})
}

// ---------------------------------------------------------------------------
// HandleFailoverError — Context 取消
// ---------------------------------------------------------------------------

func TestHandleFailoverError_ContextCanceled(t *testing.T) {
	t.Run("同账号重试sleep期间context取消", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(400, true, false)

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel() // 通过入口检查后、sleep 期间取消
		}()

		start := time.Now()
		action := fs.HandleFailoverError(ctx, mock, 100, "openai", err, maxSameAccountRetries)
		elapsed := time.Since(start)

		require.Equal(t, FailoverCanceled, action)
		require.Less(t, elapsed, 400*time.Millisecond, "sleep 应被取消打断")
		// 进入重试分支后才取消：重试计数已递增
		require.Equal(t, 1, fs.SameAccountRetryCount[100])
	})

	t.Run("入口即已取消_不改动任何failover状态", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(520, false, false)

		ctx, cancel := context.WithCancel(context.Background())
		cancel() // 调用前客户端已断开

		start := time.Now()
		action := fs.HandleFailoverError(ctx, mock, 100, "openai", err, maxSameAccountRetries)
		elapsed := time.Since(start)

		require.Equal(t, FailoverCanceled, action)
		require.Less(t, elapsed, 100*time.Millisecond, "应立即返回")
		// 入口已取消时不得改变任何 failover 状态。
		require.Equal(t, 0, fs.SwitchCount, "取消的请求不应计入切换")
		require.Equal(t, 0, fs.SameAccountRetryCount[100], "取消的请求不应改动重试计数")
		require.NotContains(t, fs.FailedAccountIDs, int64(100))
		require.Nil(t, fs.LastFailoverErr)
		require.Empty(t, mock.calls, "不应触发 TempUnschedule")
	})

	t.Run("Antigravity延迟期间context取消", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		fs.SwitchCount = 1 // 下一次 switchCount=2 → delay = 1s
		err := newTestFailoverErr(500, false, false)

		ctx, cancel := context.WithCancel(context.Background())
		cancel() // 立即取消

		start := time.Now()
		action := fs.HandleFailoverError(ctx, mock, 100, service.PlatformAntigravity, err, maxSameAccountRetries)
		elapsed := time.Since(start)

		require.Equal(t, FailoverCanceled, action)
		require.Less(t, elapsed, 100*time.Millisecond, "应立即返回而非等待 1s")
	})
}

// ---------------------------------------------------------------------------
// HandleFailoverError — FailedAccountIDs 跟踪
// ---------------------------------------------------------------------------

func TestHandleFailoverError_FailedAccountIDs(t *testing.T) {
	t.Run("切换时添加到失败列表", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)

		fs.HandleFailoverError(context.Background(), mock, 100, "openai", newTestFailoverErr(500, false, false), maxSameAccountRetries)
		require.Contains(t, fs.FailedAccountIDs, int64(100))

		fs.HandleFailoverError(context.Background(), mock, 200, "openai", newTestFailoverErr(502, false, false), maxSameAccountRetries)
		require.Contains(t, fs.FailedAccountIDs, int64(200))
		require.Len(t, fs.FailedAccountIDs, 2)
	})

	t.Run("耗尽时也添加到失败列表", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(0, false)

		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", newTestFailoverErr(500, false, false), maxSameAccountRetries)
		require.Equal(t, FailoverExhausted, action)
		require.Contains(t, fs.FailedAccountIDs, int64(100))
	})

	t.Run("同账号重试期间不添加到失败列表", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)

		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", newTestFailoverErr(400, true, false), maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.NotContains(t, fs.FailedAccountIDs, int64(100))
	})

	t.Run("同一账号多次切换不重复添加", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(5, false)

		fs.HandleFailoverError(context.Background(), mock, 100, "openai", newTestFailoverErr(500, false, false), maxSameAccountRetries)
		fs.HandleFailoverError(context.Background(), mock, 100, "openai", newTestFailoverErr(500, false, false), maxSameAccountRetries)
		require.Len(t, fs.FailedAccountIDs, 1, "map 天然去重")
	})
}

// ---------------------------------------------------------------------------
// HandleFailoverError — LastFailoverErr 更新
// ---------------------------------------------------------------------------

func TestHandleFailoverError_LastFailoverErr(t *testing.T) {
	t.Run("每次调用都更新LastFailoverErr", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)

		err1 := newTestFailoverErr(500, false, false)
		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err1, maxSameAccountRetries)
		require.Equal(t, err1, fs.LastFailoverErr)

		err2 := newTestFailoverErr(502, false, false)
		fs.HandleFailoverError(context.Background(), mock, 200, "openai", err2, maxSameAccountRetries)
		require.Equal(t, err2, fs.LastFailoverErr)
	})

	t.Run("同账号重试时也更新LastFailoverErr", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)

		err := newTestFailoverErr(400, true, false)
		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		require.Equal(t, err, fs.LastFailoverErr)
	})
}

// ---------------------------------------------------------------------------
// HandleFailoverError — 综合集成场景
// ---------------------------------------------------------------------------

func TestHandleFailoverError_IntegrationScenario(t *testing.T) {
	t.Run("模拟完整failover流程_多账号混合重试与切换", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, true) // hasBoundSession=true

		// 1. 账号 100 遇到可重试错误，同账号重试 maxSameAccountRetries 次
		retryErr := newTestFailoverErr(400, true, false)
		for i := 0; i < maxSameAccountRetries; i++ {
			action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", retryErr, maxSameAccountRetries)
			require.Equal(t, FailoverContinue, action)
			require.False(t, fs.ForceCacheBilling, "同账号重试期间不应仅因绑定会话强制缓存计费")
		}

		// 2. 账号 100 超过重试上限 → TempUnschedule + 切换
		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", retryErr, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SwitchCount)
		require.False(t, fs.ForceCacheBilling, "实际切换账号也不得改变计费分类")
		require.Len(t, mock.calls, 1)

		// 3. 账号 200 遇到不可重试错误 → 直接切换
		switchErr := newTestFailoverErr(500, false, false)
		action = fs.HandleFailoverError(context.Background(), mock, 200, "openai", switchErr, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 2, fs.SwitchCount)

		// 4. 账号 300 遇到不可重试错误 → 再切换
		action = fs.HandleFailoverError(context.Background(), mock, 300, "openai", switchErr, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 3, fs.SwitchCount)

		// 5. 账号 400 → 已耗尽 (SwitchCount=3 >= MaxSwitches=3)
		action = fs.HandleFailoverError(context.Background(), mock, 400, "openai", switchErr, maxSameAccountRetries)
		require.Equal(t, FailoverExhausted, action)

		// 最终状态验证
		require.Equal(t, 3, fs.SwitchCount, "耗尽时不再递增")
		require.Len(t, fs.FailedAccountIDs, 4, "4个不同账号都在失败列表中")
		require.False(t, fs.ForceCacheBilling)
		require.Len(t, mock.calls, 1, "只有账号 100 触发了 TempUnschedule")
	})

	t.Run("模拟Antigravity平台完整流程", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(2, false)

		err := newTestFailoverErr(500, false, false)

		// 第一次切换：delay = 0s
		start := time.Now()
		action := fs.HandleFailoverError(context.Background(), mock, 100, service.PlatformAntigravity, err, maxSameAccountRetries)
		elapsed := time.Since(start)
		require.Equal(t, FailoverContinue, action)
		require.Less(t, elapsed, 200*time.Millisecond, "第一次切换延迟为 0")

		// 第二次切换：delay = 1s
		start = time.Now()
		action = fs.HandleFailoverError(context.Background(), mock, 200, service.PlatformAntigravity, err, maxSameAccountRetries)
		elapsed = time.Since(start)
		require.Equal(t, FailoverContinue, action)
		require.GreaterOrEqual(t, elapsed, 800*time.Millisecond, "第二次切换延迟约 1s")

		// 第三次：耗尽（无延迟，因为在检查延迟之前就返回了）
		start = time.Now()
		action = fs.HandleFailoverError(context.Background(), mock, 300, service.PlatformAntigravity, err, maxSameAccountRetries)
		elapsed = time.Since(start)
		require.Equal(t, FailoverExhausted, action)
		require.Less(t, elapsed, 200*time.Millisecond, "耗尽时不应有延迟")
	})

	t.Run("完整换号流程始终忽略旧缓存计费标记", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false) // hasBoundSession=false

		// 第一次：ForceCacheBilling=false
		err1 := newTestFailoverErr(500, false, false)
		fs.HandleFailoverError(context.Background(), mock, 100, "openai", err1, maxSameAccountRetries)
		require.False(t, fs.ForceCacheBilling)

		// 第二次：ForceCacheBilling=true（Antigravity 粘性会话切换）
		err2 := newTestFailoverErr(500, false, true)
		fs.HandleFailoverError(context.Background(), mock, 200, "openai", err2, maxSameAccountRetries)
		require.False(t, fs.ForceCacheBilling, "旧标记不能触发缓存价补偿")

		// 第三次继续保持真实分类。
		err3 := newTestFailoverErr(500, false, false)
		fs.HandleFailoverError(context.Background(), mock, 300, "openai", err3, maxSameAccountRetries)
		require.False(t, fs.ForceCacheBilling, "后续换号不应恢复废弃行为")
	})
}

// ---------------------------------------------------------------------------
// HandleFailoverError — 边界条件
// ---------------------------------------------------------------------------

func TestHandleFailoverError_EdgeCases(t *testing.T) {
	t.Run("StatusCode为0的错误也能正常处理", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(0, false, false)

		action := fs.HandleFailoverError(context.Background(), mock, 100, "openai", err, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
	})

	t.Run("AccountID为0也能正常跟踪", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(500, true, false)

		action := fs.HandleFailoverError(context.Background(), mock, 0, "openai", err, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SameAccountRetryCount[0])
	})

	t.Run("负AccountID也能正常跟踪", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		err := newTestFailoverErr(500, true, false)

		action := fs.HandleFailoverError(context.Background(), mock, -1, "openai", err, maxSameAccountRetries)
		require.Equal(t, FailoverContinue, action)
		require.Equal(t, 1, fs.SameAccountRetryCount[-1])
	})

	t.Run("空平台名称不触发Antigravity延迟", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(3, false)
		fs.SwitchCount = 1
		err := newTestFailoverErr(500, false, false)

		start := time.Now()
		action := fs.HandleFailoverError(context.Background(), mock, 100, "", err, maxSameAccountRetries)
		elapsed := time.Since(start)

		require.Equal(t, FailoverContinue, action)
		require.Less(t, elapsed, 200*time.Millisecond, "空平台不应触发 Antigravity 延迟")
	})
}

// ---------------------------------------------------------------------------
// HandleSelectionExhausted 测试
// ---------------------------------------------------------------------------

func TestHandleSelectionExhausted(t *testing.T) {
	t.Run("无LastFailoverErr时返回Exhausted", func(t *testing.T) {
		fs := NewFailoverState(3, false)
		// LastFailoverErr 为 nil

		action := fs.HandleSelectionExhausted(context.Background(), nil)
		require.Equal(t, FailoverExhausted, action)
	})

	t.Run("非503错误返回Exhausted", func(t *testing.T) {
		fs := NewFailoverState(3, false)
		fs.LastFailoverErr = newTestFailoverErr(500, false, false)

		action := fs.HandleSelectionExhausted(context.Background(), nil)
		require.Equal(t, FailoverExhausted, action)
	})

	t.Run("503且未耗尽_等待后返回Continue并清除失败列表", func(t *testing.T) {
		fs := NewFailoverState(3, false)
		fs.LastFailoverErr = newTestFailoverErr(503, false, false)
		fs.FailedAccountIDs[100] = struct{}{}
		fs.SwitchCount = 1

		start := time.Now()
		action := fs.HandleSelectionExhausted(context.Background(), nil)
		elapsed := time.Since(start)

		require.Equal(t, FailoverContinue, action)
		require.Empty(t, fs.FailedAccountIDs, "应清除失败账号列表")
		require.GreaterOrEqual(t, elapsed, 1500*time.Millisecond, "应等待约 2s")
		require.Less(t, elapsed, 5*time.Second)
	})

	t.Run("503但SwitchCount已超过MaxSwitches_返回Exhausted", func(t *testing.T) {
		fs := NewFailoverState(2, false)
		fs.LastFailoverErr = newTestFailoverErr(503, false, false)
		fs.SwitchCount = 3 // > MaxSwitches(2)

		start := time.Now()
		action := fs.HandleSelectionExhausted(context.Background(), nil)
		elapsed := time.Since(start)

		require.Equal(t, FailoverExhausted, action)
		require.Less(t, elapsed, 100*time.Millisecond, "不应等待")
	})

	t.Run("503但context已取消_返回Canceled", func(t *testing.T) {
		fs := NewFailoverState(3, false)
		fs.LastFailoverErr = newTestFailoverErr(503, false, false)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		start := time.Now()
		action := fs.HandleSelectionExhausted(ctx, nil)
		elapsed := time.Since(start)

		require.Equal(t, FailoverCanceled, action)
		require.Less(t, elapsed, 100*time.Millisecond, "应立即返回")
	})

	t.Run("context已取消_非503也返回Canceled而非Exhausted", func(t *testing.T) {
		// #4257 核心场景：客户端断开后选号失败源于 context canceled，
		// 不应被当成账号耗尽转成 502。
		fs := NewFailoverState(3, false)
		fs.LastFailoverErr = newTestFailoverErr(520, false, false)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		action := fs.HandleSelectionExhausted(ctx, nil)
		require.Equal(t, FailoverCanceled, action)
	})

	t.Run("context已取消_无LastFailoverErr也返回Canceled", func(t *testing.T) {
		fs := NewFailoverState(3, false)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		action := fs.HandleSelectionExhausted(ctx, nil)
		require.Equal(t, FailoverCanceled, action)
	})

	t.Run("503且SwitchCount等于MaxSwitches_仍可重试", func(t *testing.T) {
		fs := NewFailoverState(2, false)
		fs.LastFailoverErr = newTestFailoverErr(503, false, false)
		fs.SwitchCount = 2 // == MaxSwitches，条件是 <=，仍可重试

		action := fs.HandleSelectionExhausted(context.Background(), nil)
		require.Equal(t, FailoverContinue, action)
	})
}

func TestFailoverStateRecordSuccessOutcome(t *testing.T) {
	t.Run("明确成功清零并允许覆盖此前失败结算", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(2, false)
		fs.RecordedOutcomes[42] = failoverRecordedOutcome{managed: true}

		fs.RecordSuccessOutcome(context.Background(), mock, 42)

		require.Equal(t, []int64{42}, mock.successOutcomeIDs)
		require.NotContains(t, fs.RecordedOutcomes, int64(42))
	})

	t.Run("客户端取消不清零", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(2, false)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		fs.RecordSuccessOutcome(ctx, mock, 42)

		require.Empty(t, mock.successOutcomeIDs)
	})
}

func TestFailoverStateRecordTerminalFailureOutcome(t *testing.T) {
	t.Run("流内最终错误只结算一次", func(t *testing.T) {
		mock := &mockTempUnscheduler{outcomeManaged: true}
		fs := NewFailoverState(2, false)
		failoverErr := newTestFailoverErr(502, false, false)

		fs.RecordTerminalFailureOutcome(context.Background(), mock, 42, failoverErr)
		fs.RecordTerminalFailureOutcome(context.Background(), mock, 42, failoverErr)

		require.Len(t, mock.outcomeCalls, 1)
		require.Equal(t, int64(42), mock.outcomeCalls[0].accountID)
	})

	t.Run("客户端取消不结算", func(t *testing.T) {
		mock := &mockTempUnscheduler{}
		fs := NewFailoverState(2, false)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		fs.RecordTerminalFailureOutcome(ctx, mock, 42, newTestFailoverErr(503, false, false))

		require.Empty(t, mock.outcomeCalls)
	})
}

func TestFailoverStateRecordOutcomeError(t *testing.T) {
	mock := &mockTempUnscheduler{outcomeManaged: true}
	fs := NewFailoverState(2, false)
	outcomeErr := service.NewUpstreamOutcomeError(http.StatusServiceUnavailable, []byte(`{"error":{"message":"busy"}}`), errors.New("busy"))

	require.True(t, fs.RecordOutcomeError(context.Background(), mock, 42, outcomeErr, false))
	require.Len(t, mock.outcomeCalls, 1)
	require.Equal(t, http.StatusServiceUnavailable, mock.outcomeCalls[0].failoverErr.StatusCode)
	require.Equal(t, []int64{42}, mock.strictUnscheduledIDs, "明确上游失败仍须保留账号级严格策略优先级")

	require.True(t, fs.RecordOutcomeError(context.Background(), mock, 43, outcomeErr, true))
	require.Len(t, mock.outcomeCalls, 1, "客户端断开不得结算")
	require.False(t, fs.RecordOutcomeError(context.Background(), mock, 44, errors.New("local error"), false))
}

// ---------------------------------------------------------------------------
// failoverClientGone 测试
// ---------------------------------------------------------------------------

func TestFailoverClientGone(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("活跃请求返回false", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		require.False(t, failoverClientGone(c))
		require.Equal(t, http.StatusOK, c.Writer.Status(), "不应改动状态码")
	})

	t.Run("客户端已断开_返回true并标记499", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

		require.True(t, failoverClientGone(c))
		require.Equal(t, statusClientClosedRequest, c.Writer.Status())
	})

	t.Run("响应已提交_不改状态码", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
		c.String(http.StatusOK, "partial")

		require.True(t, failoverClientGone(c))
		require.Equal(t, http.StatusOK, c.Writer.Status(), "已提交的状态码不应被覆盖")
	})

	t.Run("nil安全", func(t *testing.T) {
		require.False(t, failoverClientGone(nil))
	})
}

func TestWSSameAccountRetryRetainsBoundedRequestScopedCapacityRetry(t *testing.T) {
	account := &service.Account{Type: service.AccountTypeAPIKey, Credentials: map[string]any{"pool_mode": true, "pool_mode_retry_count": float64(1)}}
	failure := &service.UpstreamFailoverError{
		StatusCode: http.StatusServiceUnavailable, RetryableOnSameAccount: true, RequestScopedTransient: true,
	}
	t.Run("first attempt may retry", func(t *testing.T) {
		require.True(t, wsSameAccountRetryAllowed(account, failure, 0))
	})
	t.Run("configured limit still applies", func(t *testing.T) {
		require.False(t, wsSameAccountRetryAllowed(account, failure, 1))
	})
	t.Run("non-transient 503 cannot retry", func(t *testing.T) {
		other := *failure
		other.RequestScopedTransient = false
		require.False(t, wsSameAccountRetryAllowed(account, &other, 0))
	})
	t.Run("explicit zero disables capacity retry", func(t *testing.T) {
		disabled := &service.Account{Type: service.AccountTypeAPIKey, Credentials: map[string]any{"pool_mode": true, "pool_mode_retry_count": float64(0)}}
		require.False(t, wsSameAccountRetryAllowed(disabled, failure, 0))
	})
	t.Run("OAuth 429 with deadline still retries", func(t *testing.T) {
		rateLimit := &service.UpstreamFailoverError{
			StatusCode: http.StatusTooManyRequests, RetryableOnSameAccount: true, SameAccountRetryDeadline: time.Now().Add(time.Minute),
		}
		require.True(t, wsSameAccountRetryAllowed(account, rateLimit, 0))
	})
}
