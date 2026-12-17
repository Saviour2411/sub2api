package handler

import (
	"net/http"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	oauthSignupKey          = "signup_agent"
	oauthSignupAffiliateKey = "signup_affiliate"
)

// 代理码只在本站的注册流程中传递，不拼入第三方授权地址。绑定本次随机状态以隔离其他授权。
func captureOAuthSignup(c *gin.Context, state string, secure bool) {
	raw, _ := c.Get(oauthSignupKey)
	referral, ok := raw.(service.SignupReferral)
	if !ok || referral.AgentCode == "" || state == "" {
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:  oauthSignupKey,
		Value: encodeCookieValue(state + "." + referral.AgentCode + "." + referral.AffiliateCode),
		Path:  oauthPendingBrowserCookiePath, MaxAge: oauthPendingCookieMaxAgeSec,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode,
	})
}

// 调用方已验证授权状态。即使用户同时发起普通登录，也不会带入上一次的代理码。
func readOAuthSignup(c *gin.Context, affiliate string) service.SignupReferral {
	fallback := service.SignupReferral{AffiliateCode: affiliate}
	value, err := readCookieDecoded(c, oauthSignupKey)
	if err != nil {
		return fallback
	}
	parts := strings.Split(value, ".")
	if len(parts) != 3 || parts[0] == "" || parts[0] != c.Query("state") {
		return fallback
	}
	clearOAuthSignup(c, isRequestHTTPS(c))
	return service.SignupReferral{AgentCode: parts[1], AffiliateCode: parts[2]}
}

func clearOAuthSignup(c *gin.Context, secure bool) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name: oauthSignupKey, Path: oauthPendingBrowserCookiePath, MaxAge: -1,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode,
	})
}

// 补充邮箱、邀请码和新建账号时只读服务端保存的本次注册选择。
func pendingOAuthReferral(session *dbent.PendingAuthSession, affiliate string) service.SignupReferral {
	if session != nil && session.Intent == oauthIntentLogin {
		if agent := pendingSessionStringValue(session.LocalFlowState, oauthSignupKey); agent != "" {
			return service.SignupReferral{
				AgentCode:     agent,
				AffiliateCode: pendingSessionStringValue(session.LocalFlowState, oauthSignupAffiliateKey),
			}
		}
	}
	return service.SignupReferral{AffiliateCode: affiliate}
}
