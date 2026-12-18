package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestResellerEndpointBoundaries(t *testing.T) {
	for _, tc := range []struct {
		role, path, method string
		admin              bool
	}{
		{"user", "/usage", "GET", false},
		{"user", "/balance-history", "GET", false},
		{"user", "/notes", "POST", false},
		{"reseller", "/1/balance-history", "GET", true},
		{"reseller", "/1/notes", "POST", true},
		{"admin", "/usage", "GET", false},
		{"reseller", "/1/members", "GET", true},
		{"reseller", "/audit", "GET", false},
		{"reseller", "/groups", "GET", false},
		{"reseller", "/global-costs", "POST", false},
		{"reseller", "/0/global-costs", "POST", true},
		{"reseller", "/candidates", "GET", false},
		{"reseller", "/settle", "POST", false},
		{"reseller", "/allocate", "POST", false},
		{"reseller", "/bind", "POST", false},
	} {
		t.Run(tc.role+tc.path, func(t *testing.T) {
			h := NewResellerHandler(service.NewResellerService(nil, nil))
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 2})
				c.Set(string(middleware.ContextKeyUserRole), tc.role)
			})
			if tc.admin {
				router.Any("/:reseller/:resource", h.Admin)
			} else {
				router.Any("/:resource", h.Self)
			}
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.method == "POST" {
				req = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader("{}"))
				req.Header.Set("Idempotency-Key", "test-operation")
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.Equal(t, http.StatusForbidden, w.Code)
		})
	}
}

func TestResellerRejectLegacyConfiguration(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
	c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
	c.Params = gin.Params{{Key: "reseller", Value: "2"}, {Key: "resource", Value: "configure"}}
	c.Request = httptest.NewRequest(http.MethodPost, "/2/configure", strings.NewReader(`{"share":"35","default_cost":"1"}`))
	NewResellerHandler(nil).Admin(c)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "默认成本已停用")
}
