//go:build unit

package service

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func runKimiRawChat(t *testing.T, group, options, wire string, stream bool) (string, *OpenAIForwardResult) {
	t.Helper()
	body := []byte(fmt.Sprintf(`{"model":"public-kimi","messages":[{"role":"user","content":"hi"}],"prompt_cache_options":{"mode":"implicit","ttl":"1h"},"stream":%t%s}`, stream, options))
	c, w := kimiCompatTestContext(body, "/v1/chat/completions")
	c.Set("api_key", &APIKey{Group: &Group{Platform: group}})
	account := kimiCompatTestAccount()
	account.Credentials["model_mapping"] = map[string]any{"public-kimi": "kimi-k3.2-flash"}
	resp := kimiCompatTestResponse(http.StatusOK, []byte(wire))
	if stream {
		resp.Header.Set("Content-Type", "text/event-stream")
	}
	up := &httpUpstreamRecorder{resp: resp}
	result, err := kimiCompatTestService(up).ForwardAsChatCompletions(c.Request.Context(), c, account, body, "", "")
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, "1h", gjson.GetBytes(up.lastBody, "prompt_cache_options.ttl").String())
	if stream {
		require.True(t, gjson.GetBytes(up.lastBody, "stream_options.include_usage").Bool())
	}
	return w.Body.String(), result
}

func TestKimiRawChatUsageEvents(t *testing.T) {
	const opt = `,"stream_options":{"include_usage":true}`
	const meta = `"id":"k1","object":"chat.completion.chunk","created":42,"model":"kimi-k3.2-flash","system_fingerprint":"fp"`
	const usage = `{"prompt_tokens":2100,"completion_tokens":15,"prompt_tokens_details":{"cache_write_tokens":2048,"cache_creation":{"ephemeral_1h_input_tokens":2048}},"extra":{"x":7}}`
	const first = `data: {"choices":[{"delta":{"content":"hello"},"finish_reason":null}],"usage":null}` + "\n\n"
	const finish = `"choices":[{"index":0,"delta":{"reasoning_content":"r","tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":"tool_calls"}]`
	const merged = `data: {` + meta + "," + finish + `,"usage":` + usage + "}\n\n"
	const standalone = `data: {` + meta + `,"choices":[],"usage":` + usage + "}\n\n"
	const done = "data: [DONE]\n\n"
	t.Run("合并帧拆分且保留结束原因工具增量和原始用量", func(t *testing.T) {
		wire, res := runKimiRawChat(t, PlatformKimi, opt, first+merged+done, true)
		chunks := strings.Split(strings.TrimSuffix(wire, "\n\n"), "\n\n")
		require.Len(t, chunks, 4)
		require.Equal(t, first, chunks[0]+"\n\n")
		require.JSONEq(t, `{`+strings.Replace(meta, "kimi-k3.2-flash", "public-kimi", 1)+","+finish+"}", strings.TrimPrefix(chunks[1], "data: "))
		require.JSONEq(t, strings.TrimSpace(strings.TrimPrefix(strings.Replace(standalone, "kimi-k3.2-flash", "public-kimi", 1), "data: ")), strings.TrimPrefix(chunks[2], "data: "))
		require.Equal(t, "data: [DONE]", chunks[3])
		require.Equal(t, 2048, res.Usage.CacheCreation1hTokens)
		require.Equal(t, 52, res.Usage.billingUsageTokens().InputTokens)
	})
	t.Run("多次快照只发送最后一份且正常停止", func(t *testing.T) {
		interim := `data: {"choices":[{"delta":{"content":"partial"},"finish_reason":null}],"usage":{"prompt_tokens":2100,"completion_tokens":1}}` + "\n\n"
		stop := `data:{"choices":[{"delta":{},"finish_reason":"stop"}],"usage":` + usage + "}\n\n"
		wire, res := runKimiRawChat(t, PlatformKimi, opt, interim+stop+done, true)
		require.Equal(t, `data: {"choices":[{"delta":{"content":"partial"},"finish_reason":null}]}`+"\n\n"+
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n"+
			`data: {"choices":[],"usage":`+usage+"}\n\n"+done, wire)
		require.Equal(t, 15, res.Usage.OutputTokens)
		require.Equal(t, 2048, res.Usage.CacheCreation1hTokens)
	})
	for _, tt := range []struct{ name, group, options, src, want string }{
		{"独立事件原样保留", PlatformKimi, opt, standalone + done, standalone + done},
		{"未请求统计", PlatformKimi, "", merged + done, merged + done},
		{"显式关闭", PlatformKimi, `,"stream_options":{"include_usage":false}`, merged + done, merged + done},
		{"综合分组不适配", PlatformComposite, opt, merged + done, merged + done},
		{"无用量不补造", PlatformKimi, opt, done, done},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wire, res := runKimiRawChat(t, tt.group, tt.options, first+tt.src, true)
			require.Equal(t, strings.ReplaceAll(first+tt.want, "kimi-k3.2-flash", "public-kimi"), wire)
			if tt.group == PlatformKimi && tt.src != done {
				require.Equal(t, 2048, res.Usage.CacheCreation1hTokens)
			} else {
				require.Zero(t, res.Usage.CacheCreation1hTokens)
			}
		})
	}
	for _, tt := range []struct {
		name, tail string
		want       int
	}{
		{"没有DONE也交付统计", "", 15},
		{"后续独立统计优先", strings.Replace(standalone, `"completion_tokens":15`, `"completion_tokens":26`, 1) + done, 26},
	} {
		t.Run(tt.name, func(t *testing.T) {
			wire, res := runKimiRawChat(t, PlatformKimi, opt, first+merged+tt.tail, true)
			require.Equal(t, 1, strings.Count(wire, `"usage":{`))
			require.Equal(t, 1, strings.Count(wire, `"choices":[]`))
			require.Contains(t, wire, fmt.Sprintf(`"completion_tokens":%d`, tt.want))
			require.Equal(t, tt.want, res.Usage.OutputTokens)
		})
	}
}

func TestKimiRawChatCacheCreation(t *testing.T) {
	for _, tt := range []struct {
		name, detail string
		short, long  int
	}{
		{"只有5m", `{"ephemeral_5m_input_tokens":2048}`, 2048, 0},
		{"只有1h", `{"ephemeral_1h_input_tokens":2048}`, 0, 2048},
		{"混合写入", `{"ephemeral_5m_input_tokens":512,"ephemeral_1h_input_tokens":1536}`, 512, 1536},
		{"没有分档", `null`, 0, 0},
		{"不足", `{"ephemeral_1h_input_tokens":1024}`, 0, 0},
		{"超过总写入", `{"ephemeral_5m_input_tokens":1,"ephemeral_1h_input_tokens":2048}`, 0, 0},
		{"负数", `{"ephemeral_5m_input_tokens":-1,"ephemeral_1h_input_tokens":2049}`, 0, 0},
		{"非整数", `{"ephemeral_1h_input_tokens":2048.3}`, 0, 0},
		{"字符串", `{"ephemeral_1h_input_tokens":"2048"}`, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw := `{"choices":[{"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2100,"completion_tokens":2,"prompt_tokens_details":{"cache_write_tokens":2048,"cache_creation":` + tt.detail + `}}}`
			got, res := runKimiRawChat(t, PlatformKimi, "", raw, false)
			require.Equal(t, raw, got)
			tokens := res.Usage.billingUsageTokens()
			require.Equal(t, 52, tokens.InputTokens)
			require.Equal(t, 2048, tokens.CacheCreationTokens)
			require.Equal(t, tt.short, tokens.CacheCreation5mTokens)
			require.Equal(t, tt.long, tokens.CacheCreation1hTokens)
			price := &ModelPricing{SupportsCacheBreakdown: true, CacheCreation5mPrice: 2e-6, CacheCreation1hPrice: 4e-6}
			cost := newTestBillingService().computeCacheCreationCost(price, tokens, 2e-6, 1)
			require.InDelta(t, float64(2048+tt.long)*2e-6, cost, 1e-12)
		})
	}
}

func TestKimiRawChatNoAuthoritativeCacheWrite(t *testing.T) {
	for _, total := range []string{"", `"cache_write_tokens":0,`, `"cache_write_tokens":2048.1,`, `"cache_write_tokens":"2048",`} {
		raw := `{"usage":{"prompt_tokens":2100,"prompt_tokens_details":{` + total + `"cache_creation":{"ephemeral_1h_input_tokens":2048}}}}`
		_, res := runKimiRawChat(t, PlatformKimi, "", raw, false)
		require.Zero(t, res.Usage.CacheCreation1hTokens)
	}
}

// 经已有的记账测试替身核对用量明细、账号成本和单次余额扣费。
func TestKimiRawChatCacheRecordUsage(t *testing.T) {
	body := []byte(`{"model":"k3","messages":[{"role":"user","content":"hi"}],"stream":true,"stream_options":{"include_usage":true}}`)
	c, _ := kimiCompatTestContext(body, "/v1/chat/completions")
	account := kimiCompatTestAccount()
	const chunk = `data: {"model":"k3","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":110,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":10,"cache_write_tokens":80,"cache_creation":{"ephemeral_5m_input_tokens":30,"ephemeral_1h_input_tokens":50}}}}`
	resp := kimiCompatTestResponse(http.StatusOK, []byte(chunk+"\n\ndata: [DONE]\n\n"))
	resp.Header.Set("Content-Type", "text/event-stream")
	result, err := kimiCompatTestService(&httpUpstreamRecorder{resp: resp}).ForwardAsChatCompletions(c.Request.Context(), c, account, body, "", "")
	require.NoError(t, err)
	require.Equal(t, 30, result.Usage.CacheCreation5mTokens)
	require.Equal(t, 50, result.Usage.CacheCreation1hTokens)
	assertNativeCacheRecordUsage(t, result, account, 20, 30*0.002+50*0.004)
}
