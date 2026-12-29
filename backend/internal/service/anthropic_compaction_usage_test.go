//go:build unit

package service

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const pausedCompactionUsage = `{"input_tokens":0,"output_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"iterations":[{"type":"compaction","input_tokens":102429,"output_tokens":29,"cache_creation_input_tokens":0,"cache_read_input_tokens":0}]}`

func TestAnthropicCompactionBilling(t *testing.T) {
	const model = "claude-opus-5-6"
	const body = `{"id":"msg_compact","type":"message","model":"` + model + `","content":[{"type":"compaction","content":"summary"}],"stop_reason":"compaction","usage":` + pausedCompactionUsage + `}`
	for _, route := range []string{"passthrough", "standard", "antigravity", "bedrock", "subscription"} {
		t.Run(route, func(t *testing.T) {
			usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
			billingRepo := &openAIRecordUsageBillingRepoStub{}
			svc := newGatewayRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
			svc.billingService = newTestBillingServiceWithPrices(map[string]*ModelPricing{model: {InputPricePerToken: 4e-6, OutputPricePerToken: 2e-5}})
			svc.rateLimitService = &RateLimitService{}
			account := newAnthropicAPIKeyAccountForTest()
			account.Extra["quota_limit"] = 100.0
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			resp := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
			var usage *ClaudeUsage
			var err error
			switch route {
			case "passthrough", "subscription":
				usage, err = svc.handleNonStreamingResponseAnthropicAPIKeyPassthrough(t.Context(), resp, c, account)
			case "standard":
				usage, err = svc.handleNonStreamingResponse(t.Context(), resp, c, account, model, model)
			case "antigravity":
				usage = (&AntigravityGatewayService{}).extractClaudeUsage([]byte(body))
			case "bedrock":
				usage, err = svc.handleBedrockNonStreamingResponse(t.Context(), resp, c, account)
			}
			require.NoError(t, err)
			require.NotNil(t, usage)
			if route != "antigravity" {
				require.Equal(t, body, rec.Body.String())
			}
			require.Equal(t, 102429, usage.InputTokens)
			require.Equal(t, 29, usage.OutputTokens)
			group := &Group{ID: 10, Platform: PlatformAnthropic, RateMultiplier: 3}
			input := &RecordUsageInput{
				Result:        &ForwardResult{RequestID: "compact_once", Usage: *usage, Model: model, Duration: time.Second},
				APIKey:        &APIKey{ID: 501, GroupID: &group.ID, Group: group, Quota: 100, RateLimit5h: 50},
				User:          &User{ID: 601},
				Account:       account,
				APIKeyService: &openAIRecordUsageAPIKeyQuotaStub{},
			}
			if route == "subscription" {
				group.SubscriptionType = SubscriptionTypeSubscription
				input.Subscription = &UserSubscription{ID: 12}
			}
			const base = 102429*4e-6 + 29*2e-5
			quoted, err := svc.QuoteUsageCost(t.Context(), input)
			require.NoError(t, err)
			require.InDelta(t, base*3, quoted, 1e-10)
			require.NoError(t, svc.RecordUsage(t.Context(), input))
			require.Equal(t, 1, usageRepo.calls)
			require.Equal(t, 102429, usageRepo.lastLog.InputTokens)
			require.Equal(t, 29, usageRepo.lastLog.OutputTokens)
			require.InDelta(t, base, usageRepo.lastLog.TotalCost, 1e-10)
			require.InDelta(t, quoted, usageRepo.lastLog.ActualCost, 1e-10)
			require.Equal(t, 1, billingRepo.calls)
			if route == "subscription" {
				require.Zero(t, billingRepo.lastCmd.BalanceCost)
				require.InDelta(t, quoted, billingRepo.lastCmd.SubscriptionCost, 1e-10)
			} else {
				require.InDelta(t, quoted, billingRepo.lastCmd.BalanceCost, 1e-10)
				require.Zero(t, billingRepo.lastCmd.SubscriptionCost)
			}
			require.InDelta(t, quoted, billingRepo.lastCmd.APIKeyQuotaCost, 1e-10)
			require.InDelta(t, quoted, billingRepo.lastCmd.APIKeyRateLimitCost, 1e-10)
			require.InDelta(t, base, billingRepo.lastCmd.AccountQuotaCost, 1e-10)
		})
	}
}

func TestAnthropicCompactionContinuedGeneration(t *testing.T) {
	// 压缩后继续生成，顶层已经包含 message 轮次。上游会在多帧重复上报压缩明细。
	const iterations = `[{"type":"compaction","input_tokens":50,"output_tokens":4,"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_1h_input_tokens":6},"cache_read_input_tokens":20},{"type":"message","input_tokens":7,"output_tokens":3}]`
	const delta = "event: message_delta\ndata: " + `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":7,"output_tokens":3,"iterations":` + iterations + `}}` + "\n\n"
	const stream = safeStart + safeText + delta + delta + safeStop
	svc, c, w, retry := newSafeRetryTest(t)
	require.NoError(t, retry.beforeDispatch(safeRetryAccount(740)))
	result, err := runSafeTestStream(svc, c, retry, stream, nil)
	require.NoError(t, err)
	require.Equal(t, stream, w.Body.String())
	want := UsageTokens{InputTokens: 57, OutputTokens: 7, CacheReadTokens: 20, CacheCreationTokens: 10, CacheCreation1hTokens: 6}
	require.Equal(t, want, result.usage.billingUsageTokens())
	// 核对缓存剩余的 4 个写入 token 归入 5m、6 个归入 1h，分组价和账号统计分别计价。
	assertAnthropicCacheCreationResultCosts(t, &ForwardResult{RequestID: "compact_continued", Model: "claude-sonnet-4", Usage: *result.usage}, 0.032)
}

func TestAnthropicCompactionIgnoredIterations(t *testing.T) {
	for _, iterations := range []string{
		`null`, `{}`, `[]`,
		`[{"type":"message","input_tokens":15,"output_tokens":5},{"type":"other","input_tokens":55}]`,
		`[null,{"type":"compaction","input_tokens":-3,"output_tokens":1.2,"cache_read_input_tokens":"100","cache_creation_input_tokens":true}]`,
		`[{"type":"compaction","input_tokens":2147483647}]`,
	} {
		body := `{"usage":{"input_tokens":15,"output_tokens":5,"iterations":` + iterations + `}}`
		require.Equal(t, UsageTokens{InputTokens: 15, OutputTokens: 5}, parseClaudeUsageFromResponseBody([]byte(body)).billingUsageTokens(), iterations)
	}
}

func TestAnthropicCompactionCacheDetails(t *testing.T) {
	// 两轮分别按写入总量和 TTL 计量，不让压缩的总量掩盖普通消息里只有 TTL 的写入。
	const fields = `"cache_creation":{"ephemeral_5m_input_tokens":20},"iterations":[{"type":"compaction","cache_creation_input_tokens":10,"cache_creation":{"ephemeral_1h_input_tokens":10}}]`
	body := []byte(`{"usage":{` + fields + `}}`)
	ag := &AntigravityGatewayService{}
	want := UsageTokens{CacheCreationTokens: 30, CacheCreation5mTokens: 20, CacheCreation1hTokens: 10}
	require.Equal(t, want, parseClaudeUsageFromResponseBody(body).billingUsageTokens())
	require.Equal(t, want, ag.extractClaudeUsage(body).billingUsageTokens())
	u := &ClaudeUsage{}
	ag.extractSSEUsage(`data: {"type":"message_start","message":{"usage":{`+fields+`}}}`, u)
	require.Equal(t, want, u.billingUsageTokens())
	ag.extractSSEUsage(`data: {"type":"message_delta","usage":{"cache_creation":{"ephemeral_5m_input_tokens":40}}}`, u)
	require.Equal(t, 50, u.CacheCreationInputTokens)
	ag.extractSSEUsage(`data: {"type":"message_delta","usage":{"cache_creation_input_tokens":60}}`, u)
	require.Equal(t, 70, u.CacheCreationInputTokens)
}

func TestAnthropicCompactionDoesNotChangePromptReconciliation(t *testing.T) {
	// 普通消息的 prompt_tokens 已含缓存。压缩轮次独立上报，矛盾的 TTL 明细只能占用该轮写入量。
	const data = `{"prompt_tokens":100,"input_tokens":100,"cache_read_input_tokens":30,"cache_creation_input_tokens":20,"iterations":[{"type":"compaction","input_tokens":60,"cache_read_input_tokens":12,"cache_creation_input_tokens":5,"cache_creation":{"ephemeral_1h_input_tokens":50}}]}`
	const delta = `{"type":"message_delta","usage":{"output_tokens":8,"iterations":null}}`
	for _, parse := range []func(string, *ClaudeUsage){parseSSEUsagePassthrough, (&GatewayService{}).parseSSEUsage} {
		u := &ClaudeUsage{}
		parse(`{"type":"message_start","message":{"usage":`+data+`}}`, u)
		parse(delta, u)
		require.Equal(t, UsageTokens{InputTokens: 110, OutputTokens: 8, CacheReadTokens: 42, CacheCreationTokens: 25, CacheCreation1hTokens: 5}, u.billingUsageTokens())
	}
}

func TestAnthropicCompactionSnapshots(t *testing.T) {
	const compact = `{"type":"compaction","input_tokens":400,"output_tokens":20,"cache_read_input_tokens":30,"cache_creation":{"ephemeral_5m_input_tokens":5,"ephemeral_1h_input_tokens":7}}`
	const message = `{"type":"message","input_tokens":10,"output_tokens":6}`
	for _, route := range []string{"passthrough", "standard", "bridge", "antigravity"} {
		t.Run(route, func(t *testing.T) {
			usage := &ClaudeUsage{}
			for i, snapshot := range []string{
				`{"input_tokens":10,"output_tokens":1,"cache_creation_input_tokens":4,"cache_read_input_tokens":2,"iterations":[` + compact + `]}`,
				`{"output_tokens":4,"iterations":[` + compact + `]}`,
				`{"output_tokens":6,"iterations":[` + compact + `,` + compact + `,` + message + `]}`,
				`{"output_tokens":6,"iterations":[` + compact + `,` + compact + `,` + message + `]}`,
				`{"output_tokens":6,"iterations":[]}`,
				`{"output_tokens":6}`,
			} {
				event := `{"type":"message_delta","usage":` + snapshot + `}`
				if i == 0 {
					event = `{"type":"message_start","message":{"usage":` + snapshot + `}}`
				}
				switch route {
				case "passthrough":
					parseSSEUsagePassthrough(event, usage)
				case "standard":
					(&GatewayService{}).parseSSEUsage(event, usage)
				case "bridge":
					var src apicompat.AnthropicUsage
					require.NoError(t, json.Unmarshal([]byte(snapshot), &src))
					mergeAnthropicUsage(usage, src)
				case "antigravity":
					(&AntigravityGatewayService{}).extractSSEUsage("data: "+event, usage)
				}
				n := 1
				if i >= 2 {
					n = 2
				}
				require.Equal(t, 10+n*400, usage.InputTokens)
				require.Equal(t, []int{1, 4, 6, 6, 6, 6}[i]+n*20, usage.OutputTokens)
				require.Equal(t, 2+n*30, usage.CacheReadInputTokens)
				require.Equal(t, 4+n*12, usage.CacheCreationInputTokens)
				require.Equal(t, n*5, usage.CacheCreation5mTokens)
				require.Equal(t, n*7, usage.CacheCreation1hTokens)
			}
			require.Equal(t, usage.billingUsageTokens(), claudeUsageToOpenAIUsage(usage).billingUsageTokens())
		})
	}
}

func TestAnthropicCompactionStreamPartial(t *testing.T) {
	payload := `data: {"type":"message_start","message":{"usage":` + pausedCompactionUsage + `}}` + "\n\n"
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	resp := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload))}
	svc := &GatewayService{cfg: &config.Config{}, rateLimitService: &RateLimitService{}}
	stream, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(t.Context(), resp, c, &Account{ID: 701}, time.Now(), "claude-opus-5-6")
	require.ErrorContains(t, err, "missing terminal")
	require.Equal(t, payload, rec.Body.String())
	partial := partialStreamUsageResult(c, resp, stream, "claude-opus-5-6", "", time.Now(), err)
	require.NotNil(t, partial)
	require.Equal(t, 102429, partial.Usage.InputTokens)
	require.Equal(t, 29, partial.Usage.OutputTokens)
	require.Nil(t, partialStreamUsageResult(c, resp, stream, "claude-opus-5-6", "", time.Now(), &UpstreamFailoverError{}))
}
