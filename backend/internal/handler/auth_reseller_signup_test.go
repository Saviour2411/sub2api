//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestResellerSignupOAuthScope(t *testing.T) {
	h, _ := newOAuthCaptchaTestHandler(false)
	start := func(method, path, contentType, body string) []*http.Cookie {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(method, "/api/v1/auth/oauth/oidc/"+path, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", contentType)
		require.True(t, h.requireActionCaptchaForOAuthLoginStart(c))
		captureOAuthSignup(c, "state-1", true)
		return rec.Result().Cookies()
	}
	body := `{"agent":"abc-123","aff_code":"REF_OTHER"}`
	require.Empty(t, start("GET", "start?agent=abc-123", "", ""))
	require.Empty(t, start("POST", "bind/start", "application/json", body))
	require.Empty(t, start("POST", "start?intent=bind_current_user", "application/json", body))
	require.Empty(t, start("POST", "start", "text/plain", body))
	require.Empty(t, start("POST", "start", "application/json", `{"agent":"12.34"}`))
	cookies := start("POST", "start", "application/json", body)
	require.Len(t, cookies, 1)
	require.True(t, cookies[0].HttpOnly && cookies[0].Secure)
	require.Equal(t, oauthPendingBrowserCookiePath, cookies[0].Path)
	callback := func(state string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/api/v1/auth/oauth/oidc/callback?state="+state, nil)
		c.Request.AddCookie(cookies[0])
		return c
	}
	want := service.SignupReferral{AgentCode: "ABC-123", AffiliateCode: "REF_OTHER"}
	require.Equal(t, service.SignupReferral{AffiliateCode: "OTHER"}, readOAuthSignup(callback("state-2"), "OTHER"))
	require.Equal(t, want, readOAuthSignup(callback("state-1"), ""))

	// 需要补充资料的流程仅信任服务端保存的选择，不读取上游资料或浏览器残留的代理码。
	handler, client := newOAuthPendingFlowTestHandler(t, false)
	c := callback("state-1")
	err := handler.createOAuthPendingSession(c, oauthPendingSessionPayload{
		Intent: oauthIntentLogin, Identity: service.PendingAuthIdentityKey{ProviderType: "oidc", ProviderKey: "oidc", ProviderSubject: "new-account"},
		BrowserSessionKey: "signup-browser", UpstreamIdentityClaims: map[string]any{"agent": "OTHER"},
		CompletionResponse: map[string]any{"step": oauthPendingChoiceStep},
	})
	require.NoError(t, err)
	session, err := client.PendingAuthSession.Query().Only(c.Request.Context())
	require.NoError(t, err)
	require.Equal(t, want, pendingOAuthReferral(session, "UNRELATED"))
	require.Empty(t, pendingOAuthReferral(&dbent.PendingAuthSession{Intent: oauthIntentBindCurrentUser, LocalFlowState: session.LocalFlowState}, "").AgentCode)
	require.Empty(t, pendingOAuthReferral(&dbent.PendingAuthSession{Intent: oauthIntentLogin, UpstreamIdentityClaims: session.UpstreamIdentityClaims}, "").AgentCode)
}
