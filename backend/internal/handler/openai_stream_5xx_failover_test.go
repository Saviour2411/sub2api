//go:build unit

package handler

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAIStructured5xxSwitchesAccountOnlyBeforeOutput(t *testing.T) {
	stream := func(events string) *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(events)),
		}
	}
	const success = "data: " + `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"recovered"}` + "\n\n" +
		"data: " + `{"type":"response.completed","response":{"id":"resp_ok","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n\n"
	for _, tt := range []struct {
		name    string
		failure string
	}{
		{"失败终态", `{"type":"response.failed","response":{"status":"failed","error":{"code":"upstream_http_502","message":"Upstream access forbidden, please contact administrator","status":502,"status_code":502,"type":"upstream_error","upstream_code":"upstream_http_502"}}}`},
		{"独立错误帧", `{"type":"error","error":{"status":503,"message":"forbidden"}}`},
		{"仅上游错误码", `{"type":"error","error":{"upstream_code":"upstream_http_503","message":"forbidden"}}`},
	} {
		for _, stage := range []string{"输出前", "输出后"} {
			t.Run(tt.name+"/"+stage, func(t *testing.T) {
				first := "data: " + tt.failure + "\n\n"
				if stage == "输出后" {
					first = "data: " + `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"partial"}` + "\n\n" + first
				}
				upstream := newAstraProCapturedUpstream(stream(first), stream(success))
				handler := newOpenAIResponsesFailoverTestHandler(t, upstream)
				c, rec := newAstraProFailoverContext(t, `{"model":"gpt-6.3-astra","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
				c.Request.URL.Path = "/v1/chat/completions"

				handler.ChatCompletions(c)

				_, ids, _ := upstream.snapshot()
				if stage == "输出后" {
					require.Equal(t, []int64{1}, ids)
					require.Contains(t, rec.Body.String(), "partial")
					require.NotContains(t, rec.Body.String(), "recovered")
					return
				}
				require.Equal(t, []int64{1, 2}, ids)
				require.Equal(t, http.StatusOK, rec.Code)
				require.Contains(t, rec.Body.String(), "recovered")
				require.NotContains(t, rec.Body.String(), "forbidden")
			})
		}
	}
}
