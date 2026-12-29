//go:build unit

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHeaderOverrideRulesPreserveOrderAndLegacyProjection(t *testing.T) {
	credentials := map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrideRules: []any{
			map[string]any{"name": "X-Trace", "value": "first", "mode": "replace"},
			map[string]any{"name": "x-trace", "value": "second", "mode": "append"},
			map[string]any{"name": "x-trace", "value": "second", "mode": "append"},
		},
	}
	require.NoError(t, NormalizeHeaderOverrideCredentials(credentials))
	account := headerOverrideTestAccount(PlatformOpenAI, AccountTypeAPIKey, credentials)
	require.Equal(t, []HeaderOverrideRule{
		{Name: "x-trace", Value: "first", Mode: HeaderOverrideModeReplace},
		{Name: "x-trace", Value: "second", Mode: HeaderOverrideModeAppend},
		{Name: "x-trace", Value: "second", Mode: HeaderOverrideModeAppend},
	}, account.GetHeaderOverrideRules())
	require.Equal(t, map[string]string{"x-trace": "first"}, account.GetHeaderOverrides())
	require.Equal(t, map[string]any{"x-trace": "first"}, credentials[credKeyHeaderOverrides])
}

func TestNormalizeLegacyHeaderOverridesUpgradesToRules(t *testing.T) {
	credentials := map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrides: map[string]any{
			"X-Zeta":  "last",
			"X-Alpha": "first",
		},
	}
	require.NoError(t, NormalizeHeaderOverrideCredentials(credentials))
	require.Equal(t, []any{
		map[string]any{"name": "x-alpha", "value": "first", "mode": "replace"},
		map[string]any{"name": "x-zeta", "value": "last", "mode": "replace"},
	}, credentials[credKeyHeaderOverrideRules])
	require.Equal(t, map[string]any{"x-alpha": "first", "x-zeta": "last"}, credentials[credKeyHeaderOverrides])
}

func TestApplyHeaderOverridesAppendMergesInboundWithoutDuplicatingWhitelistValues(t *testing.T) {
	account := headerOverrideTestAccount(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrideRules: []any{
			map[string]any{"name": "X-Trace", "value": "configured-1", "mode": "append"},
			map[string]any{"name": "x-trace", "value": "configured-2", "mode": "append"},
		},
	})
	inbound := http.Header{"X-Trace": {"client", "client"}, "x-trace": {"other"}}
	ctx := WithHeaderOverrideRequestScopeHeaders(context.Background(), 7, 31, nil, inbound)
	outbound := http.Header{"X-Trace": {"client"}, "x-trace": {"gateway"}}
	account.ApplyHeaderOverrides(ctx, outbound)
	require.Equal(t, []string{"gateway", "client", "other", "client", "configured-1", "configured-2"}, headerValuesFold(outbound, "x-trace"))
	require.Len(t, outbound, 1, "追加后大小写变体应合并为一个头键")
}

func TestApplyHeaderOverridesReplaceThenAppendKeepsIndependentValues(t *testing.T) {
	account := headerOverrideTestAccount(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrideRules: []any{
			map[string]any{"name": "x-trace", "value": "one", "mode": "replace"},
			map[string]any{"name": "x-trace", "value": "two", "mode": "append"},
			map[string]any{"name": "x-trace", "value": "two", "mode": "append"},
		},
	})
	outbound := http.Header{"X-Trace": {"client"}}
	account.ApplyHeaderOverrides(context.Background(), outbound)
	require.Equal(t, []string{"one", "two", "two"}, headerValuesFold(outbound, "x-trace"))
}

func TestApplyHeaderOverridesReplaceThenSeparatedAppendDoesNotRestoreInbound(t *testing.T) {
	account := headerOverrideTestAccount(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrideRules: []any{
			map[string]any{"name": "x-trace", "value": "one", "mode": "replace"},
			map[string]any{"name": "x-other", "value": "other", "mode": "replace"},
			map[string]any{"name": "x-trace", "value": "two", "mode": "append"},
		},
	})
	inbound := http.Header{"X-Trace": {"client"}}
	ctx := WithHeaderOverrideRequestScopeHeaders(context.Background(), 7, 31, nil, inbound)
	outbound := http.Header{"X-Trace": {"client"}}
	account.ApplyHeaderOverrides(ctx, outbound)
	require.Equal(t, []string{"one", "two"}, headerValuesFold(outbound, "x-trace"))
}

func TestApplyHeaderOverridesVariablesSkipOnlyMissingRules(t *testing.T) {
	account := headerOverrideTestAccount(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrideRules: []any{
			map[string]any{"name": "x-user", "value": "{{user_id}}", "mode": "replace"},
			map[string]any{"name": "x-user", "value": "{{group_id}}", "mode": "append"},
			map[string]any{"name": "x-user", "value": "fixed", "mode": "append"},
		},
	})
	account.ID = 420
	ctx := WithHeaderOverrideRequestScope(context.Background(), 7, 31, nil)
	outbound := http.Header{"X-User": {"spoofed"}}
	account.ApplyHeaderOverrides(ctx, outbound)
	require.Equal(t, []string{"7", "fixed"}, headerValuesFold(outbound, "x-user"))
	require.Equal(t, map[string][]string{"x-user": {"7"}}, headerOverrideReportedHeaders(ctx, account.ID))
}

func TestHeaderOverrideMultipleValuesReachHTTPServerInOrder(t *testing.T) {
	received := make(chan http.Header, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	cfg := &config.Config{}
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	for _, path := range []string{"Anthropic", "OpenAI", "Grok", "图片", "独立搜索", "账号测试", "模型列表"} {
		t.Run(path, func(t *testing.T) {
			account := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
				"base_url": server.URL, "api_key": "test-only", credKeyHeaderOverrideEnabled: true,
				credKeyHeaderOverrideRules: []HeaderOverrideRule{
					{"X-Gateway-User-Id", "{{user_id}}", "append"},
					{"User-Agent", "relay/1", "replace"},
					{"x-gateway-user-id", "fixed,one", "append"},
					{"x-gateway-user-id", "fixed,one", "append"},
					{"accept-language", "fr", "append"},
					{"Anthropic-Beta", "test-beta", "replace"},
					{"x-codex-routing-hint", "{{api_key_id}}", "replace"},
					{"OpenAI-Beta", "{{user_id}}", "replace"},
				},
			}}
			require.NoError(t, NormalizeHeaderOverrideCredentials(account.Credentials))
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			c.Request.Header = http.Header{
				"X-Gateway-User-Id": {"prior", "prior"}, "X-Private": {"ignored"},
				"Accept-Language": {"zh", "en", "zh"}, "User-Agent": {"original"},
			}
			ctx := WithHeaderOverrideRequestScopeHeaders(c.Request.Context(), 7, 31, nil, c.Request.Header)
			c.Request = c.Request.WithContext(ctx)
			gateway := &OpenAIGatewayService{cfg: cfg}
			body := []byte(`{"model":"claude-haiku-4-5","messages":[]}`)
			var req *http.Request
			var err error
			switch path {
			case "Anthropic":
				account.Platform = PlatformAnthropic
				req, _, err = (&GatewayService{cfg: cfg}).buildUpstreamRequest(ctx, c, account, body, "test-only", "apikey", "claude-haiku-4-5", false, false)
			case "OpenAI":
				req, err = gateway.buildUpstreamRequest(ctx, c, account, body, "test-only", false, "", false)
			case "Grok":
				account.Platform = PlatformGrok
				req, err = buildGrokResponsesRequest(ctx, c, account, body, "test-only", "", cfg)
			case "图片":
				req, err = gateway.buildOpenAIImagesRequest(ctx, c, account, body, "application/json", "test-only", openAIImagesGenerationsEndpoint)
			case "独立搜索":
				req, err = gateway.buildOpenAIAlphaSearchRequest(ctx, c, account, body, "test-only")
			case "账号测试":
				account.Platform = PlatformAnthropic
				req, err = http.NewRequest(http.MethodPost, server.URL, nil)
				applyClaudeAccountTestHeaders(req, account, "test-only", false)
			case "模型列表":
				req, err = (&AccountTestService{cfg: cfg}).buildUpstreamModelsRequest(ctx, account)
			}
			require.NoError(t, err)
			require.Equal(t, server.URL, req.URL.Scheme+"://"+req.URL.Host)
			resp, err := server.Client().Do(req)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			headers := <-received
			require.Empty(t, headers.Values("X-Private"))
			require.Equal(t, []string{"relay/1"}, headers.Values("User-Agent"))
			require.Equal(t, []string{"test-beta"}, headers.Values("Anthropic-Beta"))
			if path == "账号测试" || path == "模型列表" {
				require.Equal(t, []string{"fixed,one", "fixed,one"}, headers.Values("X-Gateway-User-Id"))
				require.Equal(t, []string{"fr"}, headers.Values("Accept-Language"))
				require.Empty(t, headerOverrideReportedHeaders(ctx, account.ID))
			} else {
				require.Equal(t, []string{"prior", "prior", "7", "fixed,one", "fixed,one"}, headers.Values("X-Gateway-User-Id"))
				require.Equal(t, []string{"zh", "en", "zh", "fr"}, headers.Values("Accept-Language"))
				audit := headerOverrideReportedHeaders(ctx, account.ID)
				require.Equal(t, []string{"7"}, audit["x-gateway-user-id"])
				if path == "OpenAI" {
					require.Empty(t, headers.Values("X-Codex-Routing-Hint"))
					require.NotContains(t, audit, "x-codex-routing-hint")
				}
				if path == "独立搜索" {
					require.Empty(t, headers.Values("OpenAI-Beta"))
					require.NotContains(t, audit, "openai-beta")
				}
			}
		})
	}
}

func TestNormalizeHeaderOverrideRulesRejectsSpecialAppendAndLateReplace(t *testing.T) {
	for _, name := range []string{"User-Agent", "anthropic-beta", "OPENAI-BETA", "originator", "x-codex-beta-features", "X-Api-Key", "Authorization", "Content-Type", "Host", "Connection", "session_id", "X-OpenCode-Session", "CommandCode-Session-Id"} {
		err := NormalizeHeaderOverrideCredentials(map[string]any{credKeyHeaderOverrideRules: []HeaderOverrideRule{{name, "x", "append"}}})
		require.Error(t, err, name)
	}
	for _, rules := range []any{
		nil, "bad", []any{1}, []any{map[string]any{"name": "x", "value": "abc"}},
		[]HeaderOverrideRule{{"x", "abc", "APPEND"}},
		[]HeaderOverrideRule{{"", "", "unknown"}},
		[]HeaderOverrideRule{{"x", "{{unknown}}", "append"}},
		[]HeaderOverrideRule{{"x", "1", "append"}, {"y", "2", "replace"}, {"X", "3", "replace"}},
		make([]HeaderOverrideRule, maxHeaderOverrideEntries+1),
		[]any{
			map[string]any{"name": "x-trace", "value": "x", "mode": "replace"},
			map[string]any{"name": "x-trace", "value": "y", "mode": "replace"},
		},
	} {
		err := NormalizeHeaderOverrideCredentials(map[string]any{credKeyHeaderOverrideRules: rules})
		require.Error(t, err)
	}
}

func TestReportedHeaderValuesReadOldAndNewJSON(t *testing.T) {
	var event OpsUpstreamErrorEvent
	require.NoError(t, json.Unmarshal([]byte(`{"reported_headers":{"x-user":"7","x-trace":["a","b"]}}`), &event))
	require.Equal(t, ReportedHeaderValues{"x-user": {"7"}, "x-trace": {"a", "b"}}, event.ReportedHeaders)
	encoded, err := json.Marshal(event.ReportedHeaders)
	require.NoError(t, err)
	require.JSONEq(t, `{"x-user":["7"],"x-trace":["a","b"]}`, string(encoded))
}

func TestHeaderOverrideReportedIdentityPreservesValueOrderAndBoundaries(t *testing.T) {
	account := headerOverrideTestAccount(PlatformOpenAI, AccountTypeAPIKey, map[string]any{
		credKeyHeaderOverrideEnabled: true,
		credKeyHeaderOverrideRules: []any{
			map[string]any{"name": "x-user", "value": "{{user_id}}", "mode": "replace"},
			map[string]any{"name": "x-user", "value": "fixed", "mode": "append"},
		},
	})
	first := account.headerOverrideReportedIdentity(http.Header{"x-user": {"7", "a|1:b"}})
	second := account.headerOverrideReportedIdentity(http.Header{"x-user": {"7", "a", "b"}})
	reordered := account.headerOverrideReportedIdentity(http.Header{"x-user": {"a|1:b", "7"}})
	require.NotEqual(t, first, second)
	require.NotEqual(t, first, reordered)
}

func TestHeaderOverrideRulesAuditAndRetry(t *testing.T) {
	acc := headerOverrideVarsAccount(PlatformOpenAI, AccountTypeAPIKey, nil)
	acc.Credentials[credKeyHeaderOverrideRules] = []HeaderOverrideRule{
		{"x-user", "{{group_id}}", "append"}, {"x-user", "{{user_id}}", "append"},
		{"x-secret", "secret", "replace"}, {"x-user", "static-key", "append"},
		{"x-user", "token-{{api_key_id}}", "append"}, {"x-user", "{{user_id}}", "append"},
		{"x-missing", "{{group_id}}", "replace"}, {"x-missing", "{{request_id}}", "append"},
		{"x-remains", "{{group_id}}", "append"}, {"x-fallback", "{{request_id}}", "replace"},
		{"x-fallback", "{{user_id}}", "append"},
	}
	require.NoError(t, NormalizeHeaderOverrideCredentials(acc.Credentials))
	require.Error(t, ValidateHeaderOverrideVariableUsage(AccountTypeOAuth, acc.Credentials))
	inbound := http.Header{"X-User": {"untrusted"}, "X-Remains": {"prior"}}
	ctx := WithHeaderOverrideRequestScopeHeaders(context.Background(), 7, 31, nil, inbound)
	inbound["X-User"][0] = "changed"
	for range 2 {
		h := http.Header{"X-Missing": {"old"}, "X-Fallback": {"forged"}, "x-user": {"existing"}}
		acc.ApplyHeaderOverrides(ctx, h)
		require.Equal(t, []string{"existing", "untrusted", "7", "static-key", "token-31", "7"}, h["x-user"])
		require.Empty(t, headerValuesFold(h, "x-missing"))
		require.Equal(t, []string{"prior"}, h["x-remains"])
		require.Equal(t, []string{"7"}, h["x-fallback"])
		acc.reconcileHeaderOverrideReportedHeaders(ctx, h)
		require.Equal(t, map[string][]string{"x-user": {"7", "…api_key_id=31", "7"}, "x-fallback": {"7"}}, headerOverrideReportedHeaders(ctx, acc.ID))
		h["x-user"][2] = "overwritten"
		acc.reconcileHeaderOverrideReportedHeaders(ctx, h)
		require.NotContains(t, headerOverrideReportedHeaders(ctx, acc.ID), "x-user")
	}
}

func TestHeaderOverrideCacheInvalidationAndConcurrentApply(t *testing.T) {
	acc := headerOverrideVarsAccount(PlatformOpenAI, AccountTypeAPIKey, map[string]any{"x-id": "old"})
	require.Equal(t, "old", acc.GetHeaderOverrides()["x-id"])
	acc.Credentials[credKeyHeaderOverrideRules] = []any{}
	require.Empty(t, acc.GetHeaderOverrideRules())
	first := map[string]any{"name": "x-id", "value": "first", "mode": "append"}
	second := map[string]any{"name": "x-id", "value": "second", "mode": "append"}
	rows := []any{first, second}
	acc.Credentials[credKeyHeaderOverrideRules] = rows
	got := acc.GetHeaderOverrideRules()
	require.Equal(t, "first", got[0].Value)
	got[0].Value = "tampered"
	require.Equal(t, "first", acc.GetHeaderOverrideRules()[0].Value)
	first["value"] = "{{user_id}}"
	require.Equal(t, "{{user_id}}", acc.GetHeaderOverrideRules()[0].Value)
	rows[0], rows[1] = second, first
	var wg sync.WaitGroup
	for i := 1; i <= 16; i++ {
		wg.Go(func() {
			id := strconv.Itoa(i)
			ctx := WithHeaderOverrideRequestScopeHeaders(context.Background(), int64(i), 1, nil, http.Header{"X-Id": {"prior"}})
			for range 32 {
				h := http.Header{}
				acc.ApplyHeaderOverrides(ctx, h)
				acc.reconcileHeaderOverrideReportedHeaders(ctx, h)
				if !slices.Equal(h["x-id"], []string{"prior", "second", id}) ||
					!slices.Equal(headerOverrideReportedHeaders(ctx, acc.ID)["x-id"], []string{id}) {
					t.Errorf("并发请求的上报身份或顺序不符，用户 %s", id)
					return
				}
			}
		})
	}
	wg.Wait()
	acc.Credentials[credKeyHeaderOverrideEnabled] = false
	require.NoError(t, NormalizeHeaderOverrideCredentials(acc.Credentials))
	require.NotContains(t, acc.Credentials, credKeyHeaderOverrideRules)
	require.NotContains(t, acc.Credentials, credKeyHeaderOverrides)
}

func TestHeaderOverrideWSMultipleValuesSeparateHandshake(t *testing.T) {
	acc := headerOverrideVarsAccount(PlatformOpenAI, AccountTypeAPIKey, nil)
	acc.Credentials[credKeyHeaderOverrideRules] = []HeaderOverrideRule{
		{"x-user", "{{user_id}}", "append"}, {"x-user", "{{request_id}}", "append"}, {"x-user", "{{api_key_id}}", "append"},
		{"x-prior", "end", "append"},
	}
	build := func(prior []string) openAIWSHandshakeCompatibilityKey {
		ctx := WithHeaderOverrideRequestScopeHeaders(headerOverrideUserContext(), 7, 31, nil, http.Header{"X-Prior": prior})
		h := http.Header{}
		acc.ApplyHeaderOverrides(withHeaderOverrideConnectionScope(ctx), h)
		require.Equal(t, []string{"7", "31"}, h["x-user"])
		return normalizeOpenAIWSHandshakeCompatibility(acc, h)
	}
	require.NotEqual(t, build([]string{"a", "b"}), build([]string{"b", "a"}))
	require.NotEqual(t, build([]string{"a", "b"}), build([]string{"a,b"}))
	require.Equal(t, build([]string{"a", "b"}), build([]string{"a", "b"}))
}

func TestHeaderOverrideGrokRealtimeSkipsOnlyRequestID(t *testing.T) {
	acc := headerOverrideVarsAccount(PlatformGrok, AccountTypeAPIKey, nil)
	acc.Credentials[credKeyHeaderOverrideRules] = []HeaderOverrideRule{
		{"x-user", "{{user_id}}", "append"},
		{"x-user", "{{request_id}}", "append"},
		{"x-user", "{{api_key_id}}", "append"},
	}
	ctx := WithHeaderOverrideRequestScopeHeaders(headerOverrideUserContext(), 7, 31, nil, http.Header{"X-User": {"prior"}})
	dialer := &openAIWSCaptureDialer{conn: &openAIWSCaptureConn{}}
	svc := &OpenAIGatewayService{openaiWSPassthroughDialer: dialer}
	upstream, err := svc.OpenGrokRealtime(ctx, acc, "test-only", "")
	require.NoError(t, err)
	require.NoError(t, upstream.Close())
	require.Equal(t, []string{"prior", "7", "31"}, headerValuesFold(dialer.lastHeaders, "x-user"))
	require.Equal(t, []string{"7", "31"}, headerOverrideReportedHeaders(ctx, acc.ID)["x-user"])
}
