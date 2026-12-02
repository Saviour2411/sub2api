package handler

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIResponsesWebSocket_SelectedAccountModerationReleasesSlotsOnce(t *testing.T) {
	gin.SetMode(gin.TestMode)
	moderationConfig := service.ContentModerationConfig{
		Enabled: true, Mode: service.ContentModerationModePreBlock, AllGroups: true, SampleRate: 100,
		ExcludedAccountIDs: []int64{9999}, BlockedKeywords: []string{"blocked-keyword"},
		KeywordBlockingMode: service.ContentModerationKeywordModeKeywordOnly,
	}
	raw, err := json.Marshal(moderationConfig)
	require.NoError(t, err)
	moderation := service.NewContentModerationService(&contentModerationHandlerSettingRepo{values: map[string]string{
		service.SettingKeyRiskControlEnabled:      "true",
		service.SettingKeyContentModerationConfig: string(raw),
	}}, &contentModerationHandlerTestRepo{}, nil, nil, nil, nil, nil, nil)
	t.Cleanup(moderation.Stop)
	var acquired atomic.Int32
	cache := &concurrencyCacheMock{
		acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) { return true, nil },
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) {
			acquired.Add(1)
			return true, nil
		},
	}
	concurrency := service.NewConcurrencyService(cache)
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	accountRepo := &openAIWSUsageHandlerAccountRepoStub{account: service.Account{
		ID: 9901, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true, Concurrency: 1,
		Credentials: map[string]any{"api_key": "local-fixture", "base_url": "http://127.0.0.1:1"},
		Extra:       map[string]any{"openai_apikey_responses_websockets_v2_enabled": true},
	}}
	billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	gateway := service.NewOpenAIGatewayService(accountRepo, nil, nil, nil, nil, nil, nil, cfg, nil,
		concurrency, service.NewBillingService(cfg, nil), nil, billingCache, nil,
		&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
	handler := &OpenAIGatewayHandler{
		cfg: cfg, gatewayService: gateway, billingCacheService: billingCache,
		apiKeyService: &service.APIKeyService{}, contentModerationService: moderation,
		concurrencyHelper: NewConcurrencyHelper(concurrency, SSEPingFormatNone, time.Second),
	}
	finished := make(chan struct{})
	router := gin.New()
	router.GET("/openai/v1/responses", func(c *gin.Context) {
		defer close(finished)
		groupID := int64(2)
		c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 101, GroupID: &groupID, User: &service.User{ID: 1}})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
		handler.ResponsesWebSocket(c)
	})
	server := httptest.NewServer(router)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/openai/v1/responses", nil)
	require.NoError(t, err)
	defer func() { _ = client.CloseNow() }()
	require.NoError(t, client.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.5","input":[{"role":"user","content":"blocked-keyword"}]}`)))
	_, payload, err := client.Read(ctx)
	require.NoError(t, err)
	require.Contains(t, string(payload), "content_policy_violation")
	_, _, err = client.Read(ctx)
	require.Equal(t, coderws.StatusPolicyViolation, coderws.CloseStatus(err))
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("审核拒绝后 handler 未及时释放资源")
	}
	require.Equal(t, int32(1), acquired.Load(), "审核必须发生在选号并取得账号槽之后")
	require.Equal(t, int32(1), atomic.LoadInt32(&cache.releaseAccountCalled))
	require.Equal(t, int32(1), atomic.LoadInt32(&cache.releaseUserCalled))
}
