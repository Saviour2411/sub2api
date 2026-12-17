package handler

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type ResellerHandler struct{ service *service.ResellerService }

func NewResellerHandler(s *service.ResellerService) *ResellerHandler {
	return &ResellerHandler{service: s}
}

func (h *ResellerHandler) Admin(c *gin.Context) { h.handle(c, true) }
func (h *ResellerHandler) Self(c *gin.Context)  { h.handle(c, false) }
func (h *ResellerHandler) handle(c *gin.Context, admin bool) {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	role, _ := middleware.GetUserRoleFromContext(c)
	if !ok || (admin && (role != service.RoleAdmin || adminaccess.RestrictedFromContext(c.Request.Context()) != nil)) || (!admin && role != service.RoleReseller) {
		response.Forbidden(c, "没有代理操作权限")
		return
	}
	access := service.ResellerAccess{ActorID: subject.UserID, ResellerID: subject.UserID, Admin: admin}
	if admin {
		id, err := strconv.ParseInt(c.Param("reseller"), 10, 64)
		if err != nil || id < 0 {
			response.BadRequest(c, "无效代理编号")
			return
		}
		access.ResellerID = id
	}
	c.Header("Cache-Control", "private, no-store")
	ctx := c.Request.Context()
	var data json.RawMessage
	var err error
	if c.Request.Method == http.MethodGet {
		var f service.ResellerFilter
		if c.ShouldBindQuery(&f) != nil {
			response.BadRequest(c, "查询参数无效")
			return
		}
		data, err = h.service.Report(ctx, access, c.Param("resource"), f)
	} else {
		var in struct {
			service.ResellerChange
			LegacyCost json.RawMessage `json:"default_cost"`
		}
		if c.ShouldBindJSON(&in) != nil {
			response.BadRequest(c, "变更参数无效")
			return
		}
		// 旧页面无法表达跟随关系，直接保存会把全局成本误转成独立价。
		if admin && c.Param("resource") == "configure" && in.LegacyCost != nil {
			response.BadRequest(c, "默认成本已停用，请刷新页面后按分组配置")
			return
		}
		data, err = h.service.Change(ctx, access, c.Param("resource"), c.GetHeader("Idempotency-Key"), in.ResellerChange)
	}
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, data)
}
