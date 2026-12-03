package repository

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHTTPUpstreamNonstreamDisconnectBilling(t *testing.T) {
	for _, phase := range []string{"headers", "body", "upstream_error", "invalid_json", "before_dispatch"} {
		t.Run(phase, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			client, cancel := context.WithCancel(context.Background())
			defer cancel()
			started := make(chan context.Context, 1)
			finish := make(chan struct{})
			var finishOnce sync.Once
			release := func() { finishOnce.Do(func() { close(finish) }) }
			var requests atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-Request-Id", "nonstream-real-http")
				if phase == "body" {
					_, _ = io.WriteString(w, `{"id":"msg_late",`)
					_ = http.NewResponseController(w).Flush()
				}
				started <- r.Context()
				select {
				case <-finish:
				case <-r.Context().Done():
					return
				}
				switch phase {
				case "upstream_error":
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = io.WriteString(w, `{"error":{"type":"overloaded_error","message":"try again"}}`)
				case "invalid_json":
					_, _ = io.WriteString(w, `{"usage":{"input_tokens":1000`)
				default:
					if phase != "body" {
						_, _ = io.WriteString(w, `{"id":"msg_late",`)
					}
					_, _ = io.WriteString(w, `"type":"message","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":1000,"output_tokens":100,"cache_read_input_tokens":500}}`)
				}
			}))
			defer server.Close()
			defer server.CloseClientConnections()
			defer release()

			cfg := &config.Config{}
			cfg.Default.RateMultiplier = 2.4
			cfg.Gateway.ResponseHeaderTimeout = 2
			cfg.Security.URLAllowlist.AllowPrivateHosts = true
			cfg.Security.URLAllowlist.AllowInsecureHTTP = true
			upstream := NewHTTPUpstream(cfg)
			logs := &lifecycleUsageLogRepo{}
			billing := &lifecycleBillingRepo{}
			svc := service.NewGatewayService(nil, nil, logs, billing, nil, nil, nil, nil, cfg,
				nil, nil, service.NewBillingService(cfg, nil), nil, nil, nil, upstream,
				&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			account := &service.Account{
				ID: 1, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey, Concurrency: 1,
				Credentials: map[string]any{"api_key": "local-test", "base_url": server.URL},
				Extra:       map[string]any{"anthropic_passthrough": true},
			}
			body := []byte(`{"model":"claude-sonnet-4","max_tokens":32,"stream":false,"messages":[{"role":"user","content":"local test"}]}`)
			parsed, err := service.ParseGatewayRequest(service.NewRequestBodyRef(body), service.PlatformAnthropic)
			require.NoError(t, err)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(string(body))).WithContext(client)
			c.Writer = &lifecycleDisconnectedWriter{ResponseWriter: c.Writer, disconnect: cancel}
			if phase == "before_dispatch" {
				cancel()
			}
			type outcome struct {
				result *service.ForwardResult
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := svc.Forward(client, c, account, parsed)
				done <- outcome{result, err}
			}()
			if phase != "before_dispatch" {
				var upstreamCtx context.Context
				select {
				case upstreamCtx = <-started:
				case got := <-done:
					t.Fatalf("请求尚未发出便返回: %v", got.err)
				case <-time.After(5 * time.Second):
					t.Fatal("本地上游未收到请求")
				}
				cancel()
				select {
				case <-upstreamCtx.Done():
					t.Fatal("客户端断连取消了已发出的上游请求")
				case got := <-done:
					t.Fatalf("尚未取得上游用量便结束: %v", got.err)
				case <-time.After(50 * time.Millisecond):
				}
			}
			release()
			select {
			case got := <-done:
				if phase == "upstream_error" || phase == "invalid_json" || phase == "before_dispatch" {
					require.Error(t, got.err)
					require.Nil(t, got.result, "错误响应不能凭空生成计费用量")
				} else {
					require.NoError(t, got.err)
					require.NotNil(t, got.result)
					require.NoError(t, svc.RecordUsage(client, &service.RecordUsageInput{
						Result: got.result, APIKey: &service.APIKey{ID: 2}, User: &service.User{ID: 3}, Account: account,
					}))
					require.Len(t, billing.commands, 1)
					require.Len(t, logs.logs, 1)
					require.Equal(t, 1000, billing.commands[0].InputTokens)
					require.Equal(t, 500, billing.commands[0].CacheReadTokens)
					require.InDelta(t, (1000*3.0+100*15.0+500*0.3)/1000000*2.4, billing.commands[0].BalanceCost, 1e-8)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("上游完成后未正常收尾")
			}
			wantCalls := int64(1)
			if phase == "before_dispatch" {
				wantCalls = 0
			}
			require.Equal(t, wantCalls, requests.Load(), "断连后不得新建或重试收费请求")
			impl, ok := upstream.(*httpUpstreamService)
			require.True(t, ok, "本地上游必须使用可检查在途连接的实现")
			requireNoUpstreamInFlight(t, impl)
			for _, entry := range impl.clients {
				entry.client.CloseIdleConnections()
			}
		})
	}
}

type disconnectFallbackUpstream struct {
	service.HTTPUpstream
	client *http.Client
}

func (u *disconnectFallbackUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return doUpstreamRequest(u.client, req)
}

func TestGrokFallbackDoesNotSendAfterClientDisconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	transport := &grokAccessDeniedFallbackTransport{base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, grokCLIProxyHost, req.URL.Hostname())
		cancel()
		require.NoError(t, req.Context().Err(), "原请求已脱钩，但不得因此允许底层重放")
		return &http.Response{StatusCode: http.StatusForbidden, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"error":"Access denied"}`)), Request: req}, nil
	})}
	u := &disconnectFallbackUpstream{client: &http.Client{Transport: transport}}
	cfg := &config.Config{}
	svc := service.NewGatewayService(nil, nil, nil, nil, nil, nil, nil, nil, cfg,
		nil, nil, nil, nil, nil, nil, u, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	account := &service.Account{ID: 1, Platform: service.PlatformGrok, Type: service.AccountTypeOAuth, Credentials: map[string]any{"access_token": "test-token"}}
	_, err := svc.DoGrokNativeResponsesJSON(ctx, account, []byte(`{"model":"grok-4.5","input":"test"}`))
	require.Error(t, err)
	require.Equal(t, 1, calls, "客户端断连后不能向官方备用端点再次发送生成请求")
}

func TestHTTPUpstreamNonstreamRedirectStopsAfterDisconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	transport := &grokAccessDeniedFallbackTransport{base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		cancel()
		require.NoError(t, req.Context().Err())
		return &http.Response{
			StatusCode: http.StatusTemporaryRedirect,
			Header:     http.Header{"Location": {"https://api.x.ai/v1/responses"}},
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}, nil
	})}
	u := &disconnectFallbackUpstream{client: &http.Client{Transport: transport}}
	cfg := &config.Config{}
	svc := service.NewGatewayService(nil, nil, nil, nil, nil, nil, nil, nil, cfg,
		nil, nil, nil, nil, nil, nil, u, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	account := &service.Account{ID: 1, Platform: service.PlatformGrok, Type: service.AccountTypeOAuth, Credentials: map[string]any{"access_token": "test-token"}}
	_, err := svc.DoGrokNativeResponsesJSON(ctx, account, []byte(`{"model":"grok-4.5","input":"test"}`))
	var failoverErr *service.UpstreamFailoverError
	require.ErrorAs(t, err, &failoverErr)
	require.Equal(t, http.StatusBadGateway, failoverErr.StatusCode)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.Equal(t, 1, calls, "自动重定向不得在客户端断连后继续发送下一跳")
}
