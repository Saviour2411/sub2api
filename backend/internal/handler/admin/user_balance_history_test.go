package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type historyAdminStub struct {
	service.AdminService
	t *testing.T
}

func (s historyAdminStub) GetUserBalanceHistory(_ context.Context, userID int64, page, size int, codeType string) (*service.UserBalanceHistory, error) {
	require.Equal(s.t, int64(50), userID)
	require.Equal(s.t, 2, page)
	require.Equal(s.t, 1, size)
	require.Equal(s.t, "reseller_recover", codeType)
	before, after := decimal.RequireFromString("0.00000001"), decimal.Zero
	at := time.Now()
	return &service.UserBalanceHistory{
		Total: 2, TotalRecharged: 3, TotalResellerGranted: decimal.NewFromInt(2), TotalResellerRecovered: before,
		Items: []service.BalanceHistoryEntry{{
			RedeemCode: service.RedeemCode{ID: 41, Type: codeType, Value: -0.00000001, UsedAt: &at, Notes: "代理回收备注"},
			Reseller: &service.ResellerBalanceDetail{
				ID: 33, Email: "reseller@example.invalid", Delta: before.Neg(), UserBefore: &before, UserAfter: &after,
			},
		}},
	}, nil
}

func TestUserBalanceHistoryResellerFields(t *testing.T) {
	for _, restricted := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Params = gin.Params{{Key: "id", Value: "50"}}
		c.Request = httptest.NewRequest(http.MethodGet, "/users/50/balance-history?type=reseller_recover&page=2&page_size=1", nil)
		if restricted {
			ctx := adminaccess.WithPrincipal(c.Request.Context(), &adminaccess.Principal{
				Policy: adminaccess.Policy{GlobalPermissions: []string{"users.balance.read"}},
			})
			c.Request = c.Request.WithContext(ctx)
		}
		h := &UserHandler{adminService: historyAdminStub{t: t}}
		h.GetBalanceHistory(c)
		require.Equal(t, http.StatusOK, w.Code)
		var response struct {
			Data struct {
				Items      []map[string]any
				Pages      int
				Total      int
				Recharge   float64 `json:"total_recharged"`
				Grants     string  `json:"total_reseller_granted"`
				Recoveries string  `json:"total_reseller_recovered"`
			}
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		data := response.Data
		require.Equal(t, 2, data.Pages)
		require.Equal(t, 2, data.Total)
		require.Equal(t, 3.0, data.Recharge)
		require.Equal(t, "2", data.Grants)
		require.Equal(t, "0.00000001", data.Recoveries)
		require.Len(t, data.Items, 1)
		item := data.Items[0]
		require.Equal(t, "-0.00000001", item["user_delta"])
		require.Equal(t, "0.00000001", item["user_before"])
		require.Equal(t, "0", item["user_after"])
		require.Equal(t, -0.00000001, item["value"])
		require.Equal(t, "reseller_recover", item["type"])
		if restricted {
			require.NotContains(t, item, "reseller_id")
			require.NotContains(t, item, "reseller_email")
			require.NotContains(t, w.Body.String(), "代理回收备注")
		} else {
			require.Equal(t, 33.0, item["reseller_id"])
			require.Equal(t, "reseller@example.invalid", item["reseller_email"])
			require.Equal(t, "代理回收备注", item["notes"])
		}
	}
}
