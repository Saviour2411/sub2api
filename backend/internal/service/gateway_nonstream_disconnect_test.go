//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// 在请求真正发出之后取消客户端，避免把“未发送”误测成“已产生上游费用”。
type nonstreamDisconnectUpstream struct {
	cancel context.CancelFunc
	phase  string
	body   string
	calls  int
	closed bool
}

func (u *nonstreamDisconnectUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	if err := CheckUpstreamRequestDispatch(req); err != nil {
		return nil, err
	}
	u.calls++
	if u.phase == "headers" {
		u.cancel()
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"application/json"}, "X-Request-Id": {"nonstream-disconnect"}},
		Body:       &nonstreamDisconnectBody{reader: strings.NewReader(u.body), ctx: req.Context(), upstream: u},
	}, nil
}

func (u *nonstreamDisconnectUpstream) DoWithTLS(req *http.Request, proxy string, id int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxy, id, concurrency)
}

type nonstreamDisconnectBody struct {
	reader   *strings.Reader
	ctx      context.Context
	upstream *nonstreamDisconnectUpstream
}

func (b *nonstreamDisconnectBody) Read(p []byte) (int, error) {
	if b.upstream.phase == "body" {
		b.upstream.cancel()
	}
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return b.reader.Read(p)
}

func (b *nonstreamDisconnectBody) Close() error {
	b.upstream.closed = true
	return nil
}

func TestNonstreamDisconnectKeepsUpstreamUsage(t *testing.T) {
	const anthropicBody = `{"id":"msg_late","type":"message","model":"claude-sonnet-4","role":"assistant","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":70,"output_tokens":20,"cache_read_input_tokens":30}}`
	const geminiBody = `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":20,"cachedContentTokenCount":30,"totalTokenCount":120}}`
	claudeRequest := []byte(`{"model":"claude-sonnet-4","max_tokens":32,"messages":[{"role":"user","content":"hello"}],"stream":false}`)
	forwarders := map[string]func(context.Context, *gin.Context, *nonstreamDisconnectUpstream) (*ClaudeUsage, error){
		"anthropic_passthrough": func(ctx context.Context, c *gin.Context, u *nonstreamDisconnectUpstream) (*ClaudeUsage, error) {
			svc := &GatewayService{cfg: &config.Config{}, httpUpstream: u}
			result, err := svc.forwardAnthropicAPIKeyPassthrough(ctx, c, newAnthropicAPIKeyAccountForTest(), claudeRequest, "claude-sonnet-4", "claude-sonnet-4", false, time.Now())
			if result == nil {
				return nil, err
			}
			return &result.Usage, err
		},
		"native_anthropic_messages": func(ctx context.Context, c *gin.Context, u *nonstreamDisconnectUpstream) (*ClaudeUsage, error) {
			svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: u}
			account := nativeAnthropicTestAccount()
			account.Credentials["api_base_urls"] = map[string]any{APIProtocolAnthropic: "https://example.com"}
			result, err := svc.forwardAnthropicViaNativeAnthropicEndpoint(ctx, c, account, claudeRequest, "")
			if result == nil {
				return nil, err
			}
			return &ClaudeUsage{InputTokens: result.Usage.InputTokens - result.Usage.CacheReadInputTokens, OutputTokens: result.Usage.OutputTokens, CacheReadInputTokens: result.Usage.CacheReadInputTokens}, err
		},
		"bedrock": func(ctx context.Context, c *gin.Context, u *nonstreamDisconnectUpstream) (*ClaudeUsage, error) {
			svc := &GatewayService{cfg: &config.Config{}, httpUpstream: u}
			account := &Account{ID: 3, Platform: PlatformAnthropic, Type: AccountTypeBedrock, Credentials: map[string]any{"api_key": "test-key", "auth_mode": "apikey"}}
			resp, _, err := svc.executeBedrockUpstream(ctx, c, account, claudeRequest, "anthropic.claude-sonnet-4", "us-east-1", false, nil, "test-key", "")
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			return svc.handleBedrockNonStreamingResponse(ctx, resp, c, account)
		},
		"gemini_native": func(ctx context.Context, c *gin.Context, u *nonstreamDisconnectUpstream) (*ClaudeUsage, error) {
			u.body = geminiBody
			svc := &GeminiMessagesCompatService{cfg: &config.Config{}, httpUpstream: u}
			account := &Account{ID: 4, Platform: PlatformGemini, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key"}}
			result, err := svc.ForwardNative(ctx, c, account, "gemini-2.5-flash", "generateContent", false, []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`))
			if result == nil {
				return nil, err
			}
			return &result.Usage, err
		},
		"gemini_messages": func(ctx context.Context, c *gin.Context, u *nonstreamDisconnectUpstream) (*ClaudeUsage, error) {
			u.body = geminiBody
			svc := &GeminiMessagesCompatService{cfg: &config.Config{}, httpUpstream: u}
			account := &Account{ID: 5, Platform: PlatformGemini, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key"}}
			result, err := svc.Forward(ctx, c, account, []byte(`{"model":"gemini-2.5-flash","max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`))
			if result == nil {
				return nil, err
			}
			return &result.Usage, err
		},
		"gemini_chat": func(ctx context.Context, c *gin.Context, u *nonstreamDisconnectUpstream) (*ClaudeUsage, error) {
			u.body = geminiBody
			svc := &GeminiMessagesCompatService{cfg: &config.Config{}, httpUpstream: u}
			account := &Account{ID: 6, Platform: PlatformGemini, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key"}}
			result, err := svc.ForwardAsChatCompletions(ctx, c, account, []byte(`{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"hello"}]}`))
			if result == nil {
				return nil, err
			}
			return &result.Usage, err
		},
		"antigravity_passthrough": func(ctx context.Context, c *gin.Context, u *nonstreamDisconnectUpstream) (*ClaudeUsage, error) {
			svc := &AntigravityGatewayService{httpUpstream: u}
			account := &Account{ID: 7, Platform: PlatformAntigravity, Type: AccountTypeUpstream, Credentials: map[string]any{"api_key": "test-key", "base_url": "https://example.com"}}
			result, err := svc.ForwardUpstream(ctx, c, account, claudeRequest)
			if result == nil {
				return nil, err
			}
			return &result.Usage, err
		},
	}
	for name, forward := range forwarders {
		for _, phase := range []string{"headers", "body", "write"} {
			t.Run(name+"/"+phase, func(t *testing.T) {
				gin.SetMode(gin.TestMode)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
				c.Writer = &failWriteResponseWriter{ResponseWriter: c.Writer}
				u := &nonstreamDisconnectUpstream{cancel: cancel, phase: phase, body: anthropicBody}
				usage, err := forward(ctx, c, u)
				require.NoError(t, err)
				require.NotNil(t, usage)
				require.Equal(t, 70, usage.InputTokens)
				require.Equal(t, 20, usage.OutputTokens)
				require.Equal(t, 30, usage.CacheReadInputTokens)
				require.Equal(t, 1, u.calls)
				require.True(t, u.closed, "收尾必须关闭上游响应体")
			})
		}
	}
}

func TestNonstreamDisconnectUsageStillBills(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
	c.Writer = &failWriteResponseWriter{ResponseWriter: c.Writer}
	u := &nonstreamDisconnectUpstream{cancel: cancel, phase: "headers", body: `{"id":"msg_late","type":"message","usage":{"input_tokens":1000,"output_tokens":100,"cache_read_input_tokens":500}}`}
	logs := &openAIRecordUsageLogRepoStub{}
	billing := &openAIRecordUsageBillingRepoStub{}
	svc := newGatewayRecordUsageServiceWithBillingRepoForTest(logs, billing, nil, nil)
	svc.httpUpstream = u
	account := newAnthropicAPIKeyAccountForTest()
	result, err := svc.forwardAnthropicAPIKeyPassthrough(ctx, c, account, []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":"hello"}]}`), "claude-sonnet-4", "claude-sonnet-4", false, time.Now())
	require.NoError(t, err)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.NoError(t, svc.RecordUsage(ctx, &RecordUsageInput{Result: result, APIKey: &APIKey{ID: 2}, User: &User{ID: 3}, Account: account}))
	require.Equal(t, 1, billing.calls)
	require.Equal(t, 1, logs.calls)
	require.NoError(t, billing.lastCtxErr)
	require.Equal(t, 1000, logs.lastLog.InputTokens)
	require.Equal(t, 500, logs.lastLog.CacheReadTokens)
	require.Greater(t, logs.lastLog.ActualCost, 0.0)
}

var _ io.ReadCloser = (*nonstreamDisconnectBody)(nil)
