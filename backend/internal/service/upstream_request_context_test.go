package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUpstreamRequestContextPreservesDispatchCancellation(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "nonstream", true: "stream"}[stream], func(t *testing.T) {
			client, cancel := context.WithCancel(context.WithValue(context.Background(), billingContextTestKey{}, "billing"))
			upstream, release := detachStreamUpstreamContext(client, stream)
			defer release()
			require.NoError(t, CheckUpstreamRequestContext(upstream))
			require.Equal(t, "billing", upstream.Value(billingContextTestKey{}))
			cancel()
			require.NoError(t, upstream.Err(), "已发请求不能被下游取消")
			require.ErrorIs(t, CheckUpstreamRequestContext(upstream), context.Canceled, "未发请求必须停止")
			second, releaseSecond := detachUpstreamContext(upstream)
			defer releaseSecond()
			require.ErrorIs(t, CheckUpstreamRequestContext(second), context.Canceled, "重复包装不能抹掉原始取消信号")
		})
	}
}

func TestUpstreamRequestContextRejectsAlreadyCanceledClient(t *testing.T) {
	client, cancel := context.WithCancel(context.Background())
	cancel()
	upstream, release := detachUpstreamContext(client)
	defer release()
	require.ErrorIs(t, upstream.Err(), context.Canceled)
	require.ErrorIs(t, CheckUpstreamRequestContext(upstream), context.Canceled)
}

func TestUpstreamRequestContextKeepsAttemptCancellation(t *testing.T) {
	client, cancelClient := context.WithCancel(context.Background())
	defer cancelClient()
	upstream, release := detachUpstreamContext(client)
	defer release()
	attempt, stop := context.WithCancel(upstream)
	stop()
	require.ErrorIs(t, CheckUpstreamRequestContext(attempt), context.Canceled)
	require.ErrorIs(t, attempt.Err(), context.Canceled, "本次尝试关闭或服务端超时仍须有效")
}

func TestFirstTokenAttemptRetainsOriginalDispatchSignal(t *testing.T) {
	client, cancel := context.WithCancel(context.Background())
	defer cancel()
	attempt := newFirstTokenAttemptWithTimeout(client, nil, nil, &Account{ID: 1}, "claude-sonnet-4", time.Hour)
	defer attempt.stopBeforeStreaming()
	req, err := http.NewRequestWithContext(client, http.MethodPost, "https://example.com", nil)
	require.NoError(t, err)
	bound := attempt.bindRequest(req)
	require.NoError(t, CheckUpstreamRequestContext(bound.Context()))
	cancel()
	require.NoError(t, bound.Context().Err())
	require.ErrorIs(t, CheckUpstreamRequestContext(bound.Context()), context.Canceled)
}

func TestOpenAIUpstreamRejectsCancellationBetweenBuildAndDispatch(t *testing.T) {
	client, cancel := context.WithCancel(context.Background())
	upstream, release := detachUpstreamContext(client)
	defer release()
	req, err := http.NewRequestWithContext(upstream, http.MethodPost, "https://example.com", nil)
	require.NoError(t, err)
	cancel()
	recorder := &httpUpstreamRecorder{}
	svc := &OpenAIGatewayService{httpUpstream: recorder}
	resp, err := svc.doOpenAIUpstream(req, "", &Account{ID: 1})
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, resp)
	require.Nil(t, recorder.lastReq)
}

func TestUpstreamRequestContextPreservesNestedAttemptDeadline(t *testing.T) {
	upstream := upstreamRequestContext(context.Background())
	attempt, stop := context.WithTimeout(upstream, time.Minute)
	defer stop()
	nested := upstreamRequestContext(attempt)
	deadline, ok := nested.Deadline()
	require.True(t, ok)
	want, _ := attempt.Deadline()
	require.Equal(t, want, deadline)
	stop()
	require.ErrorIs(t, nested.Err(), context.Canceled, "重复包装不能抹掉尝试级取消")
}

func TestUpstreamRequestDispatchOnlyAllowsExplicitReadback(t *testing.T) {
	client, cancel := context.WithCancel(context.Background())
	upstream := upstreamRequestContext(client)
	cancel()
	for _, marked := range []bool{false, true} {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodDelete} {
			ctx := upstream
			if marked {
				ctx = upstreamReadbackContext(ctx)
			}
			req, err := http.NewRequestWithContext(ctx, method, "https://example.com", nil)
			require.NoError(t, err)
			if marked && (method == http.MethodGet || method == http.MethodHead) {
				require.NoError(t, CheckUpstreamRequestDispatch(req))
			} else {
				require.ErrorIs(t, CheckUpstreamRequestDispatch(req), context.Canceled)
			}
		}
	}
	attempt, stop := context.WithCancel(upstreamReadbackContext(upstream))
	stop()
	req, err := http.NewRequestWithContext(attempt, http.MethodGet, "https://example.com", nil)
	require.NoError(t, err)
	require.ErrorIs(t, CheckUpstreamRequestDispatch(req), context.Canceled, "只读收尾也不能绕过尝试级取消")
}
