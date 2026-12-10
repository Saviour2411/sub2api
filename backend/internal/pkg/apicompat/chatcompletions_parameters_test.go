package apicompat

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChatCompletionsParameterContract(t *testing.T) {
	for _, tc := range []struct {
		name, fields            string
		wantTokens              int
		wantSummary, wantEffort string
		wantLogprobs            bool
		wantTop                 int
		wantError               string
	}{
		{name: "未指定", fields: ``, wantTokens: -1},
		{name: "保留96上限", fields: `,"max_completion_tokens":96`, wantTokens: 96},
		{name: "保留1上限", fields: `,"max_tokens":1`, wantTokens: 1},
		{name: "新上限优先", fields: `,"max_tokens":512,"max_completion_tokens":64`, wantTokens: 64},
		{name: "拒绝零上限", fields: `,"max_completion_tokens":0`, wantError: "max_completion_tokens"},
		{name: "拒绝负数上限", fields: `,"max_tokens":-1`, wantError: "max_tokens"},
		{name: "顶层摘要", fields: `,"summary":"detailed","reasoning_effort":"high"`, wantTokens: -1, wantSummary: "detailed", wantEffort: "high"},
		{name: "嵌套摘要", fields: `,"reasoning":{"summary":"detailed","effort":"high"}`, wantTokens: -1, wantSummary: "detailed", wantEffort: "high"},
		{name: "仅请求摘要", fields: `,"reasoning":{"summary":"detailed"}`, wantTokens: -1, wantSummary: "detailed"},
		{name: "保留默认摘要", fields: `,"reasoning_effort":"high"`, wantTokens: -1, wantSummary: "auto", wantEffort: "high"},
		{name: "Chat强度优先", fields: `,"reasoning_effort":"low","reasoning":{"effort":"high","summary":"concise"}`, wantTokens: -1, wantSummary: "concise", wantEffort: "low"},
		{name: "拒绝摘要冲突", fields: `,"summary":"auto","reasoning":{"summary":"detailed"}`, wantError: "summary"},
		{name: "拒绝非法摘要", fields: `,"summary":"invalid"`, wantError: "summary"},
		{name: "拒绝21候选", fields: `,"logprobs":true,"top_logprobs":21`, wantError: "top_logprobs"},
		{name: "拒绝负候选", fields: `,"logprobs":true,"top_logprobs":-1`, wantError: "top_logprobs"},
		{name: "候选依赖概率开关", fields: `,"logprobs":false,"top_logprobs":5`, wantError: "logprobs"},
		{name: "保留5候选", fields: `,"logprobs":true,"top_logprobs":5`, wantTokens: -1, wantLogprobs: true, wantTop: 5},
		{name: "保留零候选", fields: `,"logprobs":true,"top_logprobs":0`, wantTokens: -1, wantLogprobs: true},
		{name: "保留20候选", fields: `,"logprobs":true,"top_logprobs":20`, wantTokens: -1, wantLogprobs: true, wantTop: 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req ChatCompletionsRequest
			require.NoError(t, json.Unmarshal([]byte(`{"model":"gpt-6.1-terra","messages":[{"role":"user","content":"hello"}]`+tc.fields+`}`), &req))
			before, _ := json.Marshal(req)
			out, err := ChatCompletionsToResponsesWithMinOutputTokens(&req, 128)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			after, _ := json.Marshal(req)
			require.JSONEq(t, string(before), string(after), "转换不能修改入站结构")
			raw, err := json.Marshal(out)
			require.NoError(t, err)
			if tc.wantTokens < 0 {
				require.False(t, gjson.GetBytes(raw, "max_output_tokens").Exists())
			} else {
				require.Equal(t, int64(tc.wantTokens), gjson.GetBytes(raw, "max_output_tokens").Int())
			}
			require.Equal(t, tc.wantSummary, gjson.GetBytes(raw, "reasoning.summary").String())
			require.Equal(t, tc.wantEffort, gjson.GetBytes(raw, "reasoning.effort").String())
			if tc.wantEffort == "" {
				require.False(t, gjson.GetBytes(raw, "reasoning.effort").Exists())
			}
			require.Equal(t, tc.wantLogprobs, gjson.GetBytes(raw, `include.#(=="message.output_text.logprobs")`).Exists())
			if tc.wantLogprobs {
				require.Equal(t, int64(tc.wantTop), gjson.GetBytes(raw, "top_logprobs").Int())
				require.True(t, gjson.GetBytes(raw, "top_logprobs").Exists())
			}
		})
	}
}

const parameterLogprobs = `[{"token":"Hi","logprob":-0.1,"bytes":[72,105],"top_logprobs":[{"token":"Hello","logprob":-0.2,"bytes":[72,101,108,108,111]}]}]`

func TestChatCompletionsResponseLogprobs(t *testing.T) {
	t.Run("完整响应", func(t *testing.T) {
		var response ResponsesResponse
		require.NoError(t, json.Unmarshal([]byte(`{"id":"resp_test","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hi","logprobs":`+parameterLogprobs+`}]}]}`), &response))
		out := ResponsesToChatCompletions(&response, "gpt-6.1-terra")
		raw, err := json.Marshal(out)
		require.NoError(t, err)
		require.JSONEq(t, parameterLogprobs, gjson.GetBytes(raw, "choices.0.logprobs.content").Raw)
	})
	t.Run("流式增量和空终态聚合", func(t *testing.T) {
		var event ResponsesStreamEvent
		require.NoError(t, json.Unmarshal([]byte(`{"type":"response.output_text.delta","delta":"Hi","output_index":0,"content_index":0,"logprobs":`+parameterLogprobs+`}`), &event))
		chunks := ResponsesEventToChatChunks(&event, NewResponsesEventToChatState())
		require.Len(t, chunks, 1)
		raw, err := json.Marshal(chunks[0])
		require.NoError(t, err)
		require.JSONEq(t, parameterLogprobs, gjson.GetBytes(raw, "choices.0.logprobs.content").Raw)
		wire, err := json.Marshal(event)
		require.NoError(t, err)
		require.JSONEq(t, parameterLogprobs, gjson.GetBytes(wire, "logprobs").Raw)
		acc := NewBufferedResponseAccumulator()
		acc.ProcessEvent(&event)
		response := &ResponsesResponse{Status: "completed"}
		acc.SupplementResponseOutput(response)
		out := ResponsesToChatCompletions(response, "gpt-6.1-terra")
		raw, err = json.Marshal(out)
		require.NoError(t, err)
		require.JSONEq(t, parameterLogprobs, gjson.GetBytes(raw, "choices.0.logprobs.content").Raw)
	})
}

func TestChatCompletionsBufferedLogprobsMatchText(t *testing.T) {
	var probabilities []json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(parameterLogprobs), &probabilities))
	acc := NewBufferedResponseAccumulator()
	acc.ProcessEvent(&ResponsesStreamEvent{Type: "response.output_text.delta", OutputIndex: 0, ContentIndex: 0, Delta: "Hi", Logprobs: probabilities})
	for _, text := range []string{"Hi", "rewritten"} {
		t.Run(text, func(t *testing.T) {
			response := &ResponsesResponse{Status: "completed", Output: []ResponsesOutput{{Type: "message", Content: []ResponsesContentPart{{Type: "output_text", Text: text}}}}}
			acc.SupplementResponseOutput(response)
			raw, err := json.Marshal(ResponsesToChatCompletions(response, "gpt-6.1-terra"))
			require.NoError(t, err)
			if text == "Hi" {
				require.JSONEq(t, parameterLogprobs, gjson.GetBytes(raw, "choices.0.logprobs.content").Raw)
			} else {
				require.False(t, gjson.GetBytes(raw, "choices.0.logprobs").Exists())
			}
		})
	}
}

func TestChatCompletionsLogprobsWithoutCandidates(t *testing.T) {
	for _, fields := range []string{`"logprobs":true`, `"logprobs":false`, `"logprobs":null`} {
		var request ChatCompletionsRequest
		require.NoError(t, json.Unmarshal([]byte(`{"model":"gpt-6.1-terra","messages":[],`+fields+`}`), &request))
		response, err := ChatCompletionsToResponses(&request)
		require.NoError(t, err)
		raw, err := json.Marshal(response)
		require.NoError(t, err)
		require.False(t, gjson.GetBytes(raw, "top_logprobs").Exists())
		require.Equal(t, fields == `"logprobs":true`, gjson.GetBytes(raw, `include.#(=="message.output_text.logprobs")`).Exists())
	}
}
