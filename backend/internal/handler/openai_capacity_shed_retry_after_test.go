//go:build unit

package handler

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func capacityShedSSEOverloadResponse(retryAfterSec string) *http.Response {
	stream := fmt.Sprintf(
		"event: response.created\n"+
			"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_shed\"}}\n\n"+
			"event: error\n"+
			"data: {\"type\":\"error\",\"error\":{\"type\":\"service_unavailable_error\",\"code\":\"server_is_overloaded\",\"message\":\"Our servers are currently overloaded. Please try again later.\",\"headers\":{\"retry-after\":%q}}}\n\n",
		retryAfterSec,
	)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(bytes.NewBufferString(stream)),
	}
}

func capacityShedHTTPOverloadResponse(retryAfterMs string) *http.Response {
	h := http.Header{"Content-Type": []string{"application/json"}}
	if retryAfterMs != "" {
		h.Set("Retry-After-Ms", retryAfterMs)
	}
	return &http.Response{
		StatusCode: http.StatusServiceUnavailable,
		Header:     h,
		Body: io.NopCloser(bytes.NewBufferString(
			`{"error":{"type":"service_unavailable_error","code":"server_is_overloaded","message":"Our servers are currently overloaded. Please try again later."}}`,
		)),
	}
}

func TestOpenAIGatewayHandlerResponses_LongOverloadRetryAfterSwitchesImmediately(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := newAstraProCapturedUpstream(capacityShedSSEOverloadResponse("315"), astra200())
	handler := newOpenAIResponsesFailoverTestHandler(t, upstream)
	c, rec := newAstraProFailoverContext(t, astraProRequestBody)

	handler.Responses(c)

	_, accountIDs, _ := upstream.snapshot()
	require.Equal(t, []int64{1, 2}, accountIDs)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "completed", gjson.GetBytes(rec.Body.Bytes(), "status").String())
}

func TestOpenAIGatewayHandlerResponses_ShortOverloadRetryAfterHonorsAccountRetrySetting(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name           string
		accountType    string
		poolMode       bool
		retryCount     any
		wantAccountIDs []int64
	}{
		{"OAuth账号切号", service.AccountTypeOAuth, false, nil, []int64{1, 2}},
		{"未开启池模式切号", service.AccountTypeAPIKey, false, nil, []int64{1, 2}},
		{"池模式默认重试", service.AccountTypeAPIKey, true, nil, []int64{1, 1}},
		{"池模式显式重试", service.AccountTypeAPIKey, true, 1, []int64{1, 1}},
		{"显式零重试切号", service.AccountTypeAPIKey, true, 0, []int64{1, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accounts := make([]service.Account, 2)
			for i := range accounts {
				accounts[i] = service.Account{
					ID:          int64(i + 1),
					Name:        fmt.Sprintf("capacity-shed-account-%d", i+1),
					Platform:    service.PlatformOpenAI,
					Type:        tc.accountType,
					Status:      service.StatusActive,
					Schedulable: true,
					Priority:    i,
					Credentials: map[string]any{
						"access_token":          "local-test-token",
						"api_key":               "local-test-key",
						"pool_mode":             tc.poolMode,
						"pool_mode_retry_count": tc.retryCount,
					},
				}
			}
			upstream := newAstraProCapturedUpstream(capacityShedHTTPOverloadResponse("10"), astra200())
			handler := newOpenAIResponsesFailoverTestHandlerWithAccounts(t, upstream, accounts)
			c, rec := newAstraProFailoverContext(t, astraProRequestBody)

			handler.Responses(c)

			_, accountIDs, _ := upstream.snapshot()
			require.Equal(t, tc.wantAccountIDs, accountIDs)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, "completed", gjson.GetBytes(rec.Body.Bytes(), "status").String())
		})
	}
}

func TestOpenAIGatewayHandlerResponses_AllAccountsLongOverloadFailsFast503(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstream := newAstraProCapturedUpstream(
		capacityShedSSEOverloadResponse("315"),
		capacityShedSSEOverloadResponse("335"),
	)
	handler := newOpenAIResponsesFailoverTestHandler(t, upstream)
	c, rec := newAstraProFailoverContext(t, astraProRequestBody)

	handler.Responses(c)

	_, accountIDs, _ := upstream.snapshot()
	require.Equal(t, []int64{1, 2}, accountIDs)
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Contains(t, gjson.GetBytes(rec.Body.Bytes(), "error.message").String(), "servers are currently overloaded")
}
