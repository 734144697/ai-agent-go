package middleware

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/logger"
)

/*
 * 功能权限中间件（RBAC）：管理域接口挂 RequirePerm("user:manage") 等。
 * 判定委托给注入的 checker（service.AccessService 实现，查 users.is_org_admin + 角色权限码，
 * 带短缓存），middleware 保持横切、不依赖 service/repository。
 * org admin 直通全部权限。
 */

// PermissionChecker 权限判定函数：userID 是否拥有 perm（org admin 恒为 true）
type PermissionChecker func(ctx context.Context, userID int64, perm string) (bool, error)

// RequirePerm 要求当前用户拥有指定功能权限码，否则 403
func RequirePerm(checker PermissionChecker, perm string) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, err := CurrentUserID(c)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "登录已过期"})
			return
		}
		ok, err := checker(c.Request.Context(), userID, perm)
		if err != nil {
			logger.From(c.Request.Context()).Error("permission check error", "perm", perm, "err", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "服务器内部错误"})
			return
		}
		if !ok {
			// 与统一响应约定一致：业务错误 HTTP 200 + code；但中间件没有 resp 依赖时直接 JSON
			c.AbortWithStatusJSON(http.StatusOK, gin.H{"code": errs.Forbidden("没有操作权限").Code, "message": "没有操作权限"})
			return
		}
		c.Next()
	}
}
