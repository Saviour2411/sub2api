//go:build unit

package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNonstreamToolDisconnectKeepsBillingResult(t *testing.T) {
	for _, kind := range []string{"alpha_search", "alpha_search_pat", "seedance_create", "seedance_status", "grok_image", "grok_video_status"} {
		for _, phase := range []string{"headers", "body", "write", "before_dispatch"} {
			t.Run(kind+"/"+phase, func(t *testing.T) {
				gin.SetMode(gin.TestMode)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/alpha/search", nil).WithContext(ctx)
				c.Writer = &failWriteResponseWriter{ResponseWriter: c.Writer}
				u := &nonstreamDisconnectUpstream{cancel: cancel, phase: phase}
				svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: u}
				account := &Account{ID: 9, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key", "base_url": "https://example.com"}}
				if phase == "before_dispatch" {
					cancel()
				}
				var result *OpenAIForwardResult
				var err error
				switch kind {
				case "alpha_search", "alpha_search_pat":
					u.body = `{"output":"search result"}`
					if kind == "alpha_search_pat" {
						account.Type = AccountTypeOAuth
						account.Credentials = map[string]any{"access_token": "at-test-token", "auth_mode": OpenAIAuthModePersonalAccessToken, "chatgpt_account_id": "test-account", "chatgpt_account_is_fedramp": true}
						u.body = alphaSearchResponsesSSE("search result")
					}
					result, err = svc.ForwardAlphaSearch(ctx, c, account, []byte(`{"model":"gpt-5.6-sol","commands":{"search_query":[{"q":"test"}]}}`))
				case "seedance_create", "seedance_status":
					account.Credentials["openai_capabilities"] = []string{"seedance"}
					endpoint := SeedanceEndpointCreate
					u.body = `{"id":"task-late","status":"queued"}`
					if kind == "seedance_status" {
						endpoint = SeedanceEndpointStatus
						u.body = `{"id":"task-late","status":"succeeded","usage":{"completion_tokens":12345}}`
					}
					result, err = svc.ForwardSeedance(ctx, c, account, endpoint, SeedanceTaskKey("task-late"), []byte(`{"model":"doubao-seedance","content":[{"type":"text","text":"test"}]}`))
				case "grok_image", "grok_video_status":
					account.Platform = PlatformGrok
					endpoint := GrokMediaEndpointImagesGenerations
					u.body = `{"data":[{"url":"https://example.com/image.png"}]}`
					if kind == "grok_video_status" {
						endpoint = GrokMediaEndpointVideoStatus
						u.body = `{"request_id":"task-late","status":"done","video":{"url":"https://vidgen.x.ai/video.mp4","duration":6}}`
					}
					result, err = svc.ForwardGrokMedia(ctx, c, account, endpoint, "task-late", []byte(`{"model":"grok-imagine-image","prompt":"test"}`), "application/json")
				}
				if phase == "before_dispatch" {
					require.Error(t, err)
					require.Nil(t, result)
					require.Zero(t, u.calls)
					return
				}
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Equal(t, 1, u.calls)
				require.True(t, u.closed)
				switch kind {
				case "alpha_search", "alpha_search_pat":
					require.Equal(t, 1, result.WebSearchCalls)
				case "seedance_create":
					require.Equal(t, "seedance:task-late", result.ResponseID)
					require.Zero(t, result.Usage.OutputTokens, "接受任务不等于生成完成，不能提前虚构费用")
				case "seedance_status":
					require.Equal(t, 12345, result.Usage.OutputTokens)
				case "grok_image":
					require.Equal(t, 1, result.ImageCount)
				case "grok_video_status":
					require.Equal(t, 1, result.VideoCount)
					require.Equal(t, 6, result.VideoDurationSeconds)
				}
			})
		}
	}
}

func TestGrokSearchDisconnectKeepsUpstreamUsage(t *testing.T) {
	for _, phase := range []string{"headers", "body", "before_dispatch"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			u := &nonstreamDisconnectUpstream{cancel: cancel, phase: phase, body: `{"id":"search-late","usage":{"input_tokens":100,"output_tokens":20}}`}
			svc := &GatewayService{cfg: &config.Config{}, httpUpstream: u}
			account := &Account{ID: 9, Platform: PlatformGrok, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key", "base_url": "https://example.com"}}
			if phase == "before_dispatch" {
				cancel()
			}
			body, err := svc.DoGrokNativeResponsesJSON(ctx, account, []byte(`{"model":"grok-4.5","input":"test"}`))
			if phase == "before_dispatch" {
				require.Error(t, err)
				require.Zero(t, u.calls)
				return
			}
			require.NoError(t, err)
			require.Equal(t, int64(100), gjson.GetBytes(body, "usage.input_tokens").Int())
			require.Equal(t, int64(20), gjson.GetBytes(body, "usage.output_tokens").Int())
			require.Equal(t, 1, u.calls)
			require.True(t, u.closed)
		})
	}
}

func TestSystemOneDisconnectKeepsUpstreamUsage(t *testing.T) {
	for _, phase := range []string{"headers", "body", "before_dispatch"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			u := &nonstreamDisconnectUpstream{cancel: cancel, phase: phase, body: `{"model":"jev-1.13.0","answers":{"q":{"type":"noul"}},"usage":{"input_tokens":123,"output_tokens":7}}`}
			svc := newSystemOneTestService(u)
			account := &Account{ID: 9, Platform: PlatformTypeSafe, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "test-key", "base_url": "https://example.com"}}
			if phase == "before_dispatch" {
				cancel()
			}
			result, err := svc.ForwardSystemOne(ctx, newSystemOneTestContext(), account, []byte(`{"model":"jev-latest","state":{},"questions":{}}`), "jev-latest")
			if phase == "before_dispatch" {
				require.Error(t, err)
				require.Nil(t, result)
				require.Zero(t, u.calls)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, 123, result.Usage.InputTokens)
			require.Equal(t, 7, result.Usage.OutputTokens)
			require.Equal(t, 1, u.calls)
			require.True(t, u.closed)
		})
	}
}

type billingReadbackUpstream struct {
	HTTPUpstream
	call func(*http.Request) (*http.Response, error)
}

func (u *billingReadbackUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	if err := CheckUpstreamRequestDispatch(req); err != nil {
		return nil, err
	}
	return u.call(req)
}

func TestImageReadbackAfterDisconnectKeepsUsage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := []byte(`{"model":"gpt-image-2","prompt":"test","response_format":"b64_json"}`)
	c, _ := newOpenAIImagesTestContext(t, body)
	c.Request = c.Request.WithContext(ctx)
	c.Writer = &failWriteResponseWriter{ResponseWriter: c.Writer}
	calls := 0
	u := &billingReadbackUpstream{call: func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			require.Equal(t, http.MethodPost, req.Method)
			cancel()
			return grokMediaContentStatusResponse(`{"data":[{"url":"https://93.184.216.34/image.png"}],"usage":{"input_tokens":10,"output_tokens":20}}`), nil
		}
		require.Equal(t, http.MethodGet, req.Method)
		require.True(t, HTTPUpstreamPublicHostsOnly(req.Context()), "断连收尾不能放宽图片下载的公网校验")
		deadline, ok := req.Context().Deadline()
		require.True(t, ok)
		require.False(t, deadline.IsZero())
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(strings.NewReader("image-payload"))}, nil
	}}
	svc := newOpenAIImagesTestService(u)
	parsed, err := svc.ParseOpenAIImagesRequest(c, body)
	require.NoError(t, err)
	result, err := svc.ForwardImages(ctx, c, newOpenAIImagesAPIKeyAccount(), body, parsed, "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 2, calls)
	require.Equal(t, 10, result.Usage.InputTokens)
	require.Equal(t, 20, result.Usage.OutputTokens)
	require.Equal(t, 1, result.ImageCount)
}

func TestGrokVideoContentFailureKeepsCompletedBilling(t *testing.T) {
	for _, phase := range []string{"status", "download_headers", "download_body", "write", "download_error"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c, _ := grokMediaContentTestContext(http.MethodGet, "https://api.example/v1/videos/task-late/content", nil)
			c.Request = c.Request.WithContext(ctx)
			c.Writer = &failWriteResponseWriter{ResponseWriter: c.Writer}
			calls := 0
			u := &billingReadbackUpstream{call: func(req *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					if phase == "status" {
						cancel()
					}
					return grokMediaContentStatusResponse(`{"request_id":"task-late","status":"done","video":{"url":"https://vidgen.x.ai/video.mp4","duration":6}}`), nil
				}
				if phase == "download_error" {
					return nil, errors.New("download failed")
				}
				if phase == "download_headers" {
					cancel()
				}
				readPhase := ""
				if phase == "download_body" {
					readPhase = "body"
				}
				responseBody := &nonstreamDisconnectBody{reader: strings.NewReader("video-payload"), ctx: req.Context(), upstream: &nonstreamDisconnectUpstream{cancel: cancel, phase: readPhase}}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"video/mp4"}}, Body: responseBody}, nil
			}}
			svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: u}
			result, err := svc.ForwardGrokMedia(ctx, c, grokMediaContentTestAccount(), GrokMediaEndpointVideoContent, "task-late", nil, "")
			if phase == "status" {
				require.NoError(t, err)
				require.Equal(t, 1, calls, "客户端已离开且已有完成状态时，无需再下载视频")
			} else {
				require.Error(t, err)
				require.Equal(t, 2, calls)
			}
			require.NotNil(t, result, "下载或回写失败不能丢掉已确认的生成费用")
			require.Equal(t, "task-late", result.ResponseID)
			require.Equal(t, 1, result.VideoCount)
			require.Equal(t, 6, result.VideoDurationSeconds)
			if phase == "status" || phase == "download_headers" || phase == "download_body" {
				require.True(t, result.ClientDisconnect)
			}
		})
	}
}
