package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestForwardAsChatCompletions_ParameterValidation(t *testing.T) {
	for _, fields := range []string{
		`"max_completion_tokens":0`, `"max_tokens":-1`, `"max_completion_tokens":1.5`,
		`"logprobs":true,"top_logprobs":21`, `"logprobs":true,"top_logprobs":-1`,
		`"logprobs":false,"top_logprobs":5`, `"logprobs":"true"`,
		`"reasoning":{"summary":"invalid"}`, `"summary":"auto","reasoning":{"summary":"detailed"}`,
	} {
		t.Run(fields, func(t *testing.T) {
			body := []byte(`{"model":"gpt-6.1-terra","messages":[{"role":"user","content":"ping"}],` + fields + `}`)
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
			upstream := &httpUpstreamRecorder{}
			svc := &OpenAIGatewayService{cfg: structuredInputRetryTestConfig(), httpUpstream: upstream}
			_, err := svc.ForwardAsChatCompletions(context.Background(), c, structuredInputRetryTestAccount(), body, "", "")
			require.Error(t, err)
			require.Empty(t, upstream.requests, "参数错误不能发送上游请求")
			require.Equal(t, http.StatusBadRequest, recorder.Code)
			require.Equal(t, "invalid_request_error", gjson.Get(recorder.Body.String(), "error.type").String())
		})
	}
}

func TestForwardAsChatCompletions_ParameterRoundTrip(t *testing.T) {
	const logprobs = `[{"token":"pong","logprob":-0.1,"bytes":[112,111,110,103],"top_logprobs":[{"token":"ping","logprob":-0.2,"bytes":[112,105,110,103]}]}]`
	const output = `[{"type":"reasoning","summary":[{"type":"summary_text","text":"checked"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"pong","logprobs":` + logprobs + `}]}]`
	for _, stream := range []bool{false, true} {
		for _, emptyOutput := range []bool{false, true} {
			t.Run(fmt.Sprintf("stream=%t/empty=%t", stream, emptyOutput), func(t *testing.T) {
				body := []byte(fmt.Sprintf(`{"model":"gpt-4o","messages":[{"role":"user","content":"ping"}],"max_completion_tokens":96,"reasoning_effort":"high","reasoning":{"summary":"detailed"},"logprobs":true,"top_logprobs":5,"stream":%t,"stream_options":{"include_usage":true}}`, stream))
				terminalOutput := output
				if emptyOutput {
					terminalOutput = `[]`
				}
				events := []string{
					`{"type":"response.created","response":{"id":"resp_test","model":"gpt-4o","status":"in_progress"}}`,
					`{"type":"response.reasoning_summary_text.delta","output_index":0,"summary_index":0,"delta":"checked"}`,
					`{"type":"response.output_text.delta","output_index":1,"content_index":0,"delta":"pong","logprobs":` + logprobs + `}`,
					`{"type":"response.completed","response":{"id":"resp_test","model":"gpt-4o","status":"completed","output":` + terminalOutput + `,"usage":{"input_tokens":10,"output_tokens":5}}}`,
				}
				var wire strings.Builder
				for _, event := range events {
					_, _ = wire.WriteString("data: " + event + "\n\n")
				}
				upstream := &httpUpstreamRecorder{resp: &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(wire.String()))}}
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
				svc := &OpenAIGatewayService{cfg: structuredInputRetryTestConfig(), httpUpstream: upstream}
				result, err := svc.ForwardAsChatCompletions(context.Background(), c, structuredInputRetryTestAccount(), body, "", "")
				require.NoError(t, err)
				require.NotNil(t, result)
				require.Len(t, upstream.bodies, 1)
				require.Equal(t, int64(96), gjson.GetBytes(upstream.bodies[0], "max_output_tokens").Int())
				require.Equal(t, "detailed", gjson.GetBytes(upstream.bodies[0], "reasoning.summary").String())
				require.Equal(t, int64(5), gjson.GetBytes(upstream.bodies[0], "top_logprobs").Int())
				require.Equal(t, "/v1/responses", upstream.requests[0].URL.Path)
				require.Equal(t, 5, result.Usage.OutputTokens)
				if !stream {
					require.Equal(t, "checked", gjson.Get(recorder.Body.String(), "choices.0.message.reasoning_content").String())
					require.JSONEq(t, logprobs, gjson.Get(recorder.Body.String(), "choices.0.logprobs.content").Raw)
					return
				}
				var reasoning, content string
				var probabilities []string
				for _, line := range strings.Split(recorder.Body.String(), "\n") {
					data, ok := strings.CutPrefix(line, "data: ")
					if !ok || !gjson.Valid(data) {
						continue
					}
					reasoning += gjson.Get(data, "choices.0.delta.reasoning_content").String()
					content += gjson.Get(data, "choices.0.delta.content").String()
					for _, entry := range gjson.Get(data, "choices.0.logprobs.content").Array() {
						probabilities = append(probabilities, entry.Raw)
					}
				}
				require.Equal(t, "checked", reasoning)
				require.Equal(t, "pong", content)
				require.JSONEq(t, logprobs, "["+strings.Join(probabilities, ",")+"]")
			})
		}
	}
}
