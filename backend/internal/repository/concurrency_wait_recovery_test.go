package repository

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestWaitReleaseFailureDoesNotRenewGhost(t *testing.T) {
	for _, kind := range []string{"account", "user"} {
		t.Run(kind, func(t *testing.T) {
			r := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: r.Addr()})
			t.Cleanup(func() { _ = rdb.Close() })
			cache, ok := NewConcurrencyCache(rdb, 15, 120).(*concurrencyCache)
			require.True(t, ok)
			cache.owner = "active"
			peer, ok := NewConcurrencyCache(rdb, 15, 120).(*concurrencyCache)
			require.True(t, ok)
			peer.owner = "peer"
			ctx := context.Background()
			key := accountWaitKey(1102)
			increment, decrement := cache.IncrementAccountWaitCount, cache.DecrementAccountWaitCount
			peerIncrement := peer.IncrementAccountWaitCount
			if kind == "user" {
				key = waitQueueKey(1102)
				increment, decrement = cache.IncrementWaitCount, cache.DecrementWaitCount
				peerIncrement = peer.IncrementWaitCount
			}
			require.NoError(t, rdb.Set(ctx, key, 2, time.Minute).Err())
			ok, err := peerIncrement(ctx, 1102, 10)
			require.NoError(t, err)
			require.True(t, ok)
			ok, err = increment(ctx, 1102, 10)
			require.NoError(t, err)
			require.True(t, ok)
			cancelled, cancel := context.WithCancel(ctx)
			cancel()
			require.Error(t, decrement(cancelled, 1102))
			require.NoError(t, cache.RefreshOwnedLeases(ctx))
			require.False(t, rdb.HExists(ctx, waitOwnersKey(key), cache.owner).Val(), "已结束等待不能因释放超时而继续续租")
			require.True(t, rdb.HExists(ctx, waitOwnersKey(key), peer.owner).Val(), "不能修改同伴实例的等待")
			require.Equal(t, "2", rdb.Get(ctx, key).Val(), "不能修改兼容旧版本的等待")
		})
	}
}

type waitRecoveryFailureHook struct {
	key   string
	after bool
	once  atomic.Bool
}

func (h *waitRecoveryFailureHook) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h *waitRecoveryFailureHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h *waitRecoveryFailureHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		args := cmd.Args()
		if (cmd.Name() == "evalsha" || cmd.Name() == "eval") && len(args) > 3 && args[3] == h.key && h.once.CompareAndSwap(false, true) {
			if h.after {
				if err := next(ctx, cmd); err != nil {
					return err
				}
			}
			return context.DeadlineExceeded
		}
		return next(ctx, cmd)
	}
}

func TestWaitRecoveryUnknownReleasePreservesNewWait(t *testing.T) {
	for _, after := range []bool{false, true} {
		t.Run(map[bool]string{false: "before_write", true: "lost_reply"}[after], func(t *testing.T) {
			r := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: r.Addr()})
			t.Cleanup(func() { _ = rdb.Close() })
			cache, ok := NewConcurrencyCache(rdb, 15, 120).(*concurrencyCache)
			require.True(t, ok)
			ctx := context.Background()
			ok, err := cache.IncrementAccountWaitCount(ctx, 1102, 1)
			require.NoError(t, err)
			require.True(t, ok)
			rdb.AddHook(&waitRecoveryFailureHook{key: accountWaitKey(1102), after: after})
			require.Error(t, cache.DecrementAccountWaitCount(ctx, 1102))
			ok, err = cache.IncrementAccountWaitCount(ctx, 1102, 1)
			require.NoError(t, err)
			require.True(t, ok, "新等待准入应纠正本实例已经结束的残留")
			require.NoError(t, cache.RefreshOwnedLeases(ctx))
			count, err := cache.GetAccountWaitingCount(ctx, 1102)
			require.NoError(t, err)
			require.Equal(t, 1, count, "释放补偿不能扣掉后来进入的等待")
			require.NoError(t, cache.DecrementAccountWaitCount(ctx, 1102))
			require.Empty(t, cache.waitKeys)
		})
	}
}

func TestWaitRecoveryUnknownAcquireIsReconciled(t *testing.T) {
	r := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache, ok := NewConcurrencyCache(rdb, 15, 120).(*concurrencyCache)
	require.True(t, ok)
	ctx := context.Background()
	ok, err := cache.IncrementAccountWaitCount(ctx, 1102, 3)
	require.NoError(t, err)
	require.True(t, ok)
	rdb.AddHook(&waitRecoveryFailureHook{key: accountWaitKey(1102), after: true})
	ok, err = cache.IncrementAccountWaitCount(ctx, 1102, 3)
	require.Error(t, err)
	require.False(t, ok)
	require.NoError(t, cache.RefreshOwnedLeases(ctx))
	count, err := cache.GetAccountWaitingCount(ctx, 1102)
	require.NoError(t, err)
	require.Equal(t, 1, count, "准入响应丢失也不能持续续租未确认的等待")
}

func TestWaitRecoverySequenceRejectsLateWritesAndDuplicateAcquire(t *testing.T) {
	r := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache, ok := NewConcurrencyCache(rdb, 15, 120).(*concurrencyCache)
	require.True(t, ok)
	ctx := context.Background()
	key := accountWaitKey(1102)
	keys := []string{key, waitOwnersKey(key), "concurrency:wait_revision:{" + key + "}:" + cache.owner}
	ok, err := cache.IncrementAccountWaitCount(ctx, 1102, 3)
	require.NoError(t, err)
	require.True(t, ok)
	sequence := cache.waitSequence
	result, _, err := runScriptInt64Pair(ctx, rdb, mutateWaitOwnersScript, keys, cache.owner, 0, 3, 120, sequence, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, result)
	count, err := cache.GetAccountWaitingCount(ctx, 1102)
	require.NoError(t, err)
	require.Equal(t, 1, count, "同一次准入重放只能增加一次")
	require.NoError(t, cache.DecrementAccountWaitCount(ctx, 1102))
	_, _, err = runScriptInt64Pair(ctx, rdb, mutateWaitOwnersScript, keys, cache.owner, 0, 3, 120, sequence, 1)
	require.NoError(t, err)
	count, err = cache.GetAccountWaitingCount(ctx, 1102)
	require.NoError(t, err)
	require.Zero(t, count, "释放确认后，迟到的准入不能恢复已完成的等待")
}

func TestWaitReleaseLockTimeoutDoesNotRenewGhost(t *testing.T) {
	r := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache, ok := NewConcurrencyCache(rdb, 15, 120).(*concurrencyCache)
	require.True(t, ok)
	ctx := context.Background()
	ok, err := cache.IncrementAccountWaitCount(ctx, 1102, 1)
	require.NoError(t, err)
	require.True(t, ok)
	unlock, err := cache.lockWaitKey(ctx, accountWaitKey(1102))
	require.NoError(t, err)
	call, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, cache.DecrementAccountWaitCount(call, 1102), context.DeadlineExceeded)
	unlock()
	require.NoError(t, cache.RefreshOwnedLeases(ctx))
	count, err := cache.GetAccountWaitingCount(ctx, 1102)
	require.NoError(t, err)
	require.Zero(t, count, "等待本地锁超时也必须停止续租已结束的等待")
}
