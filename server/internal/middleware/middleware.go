package middleware

import (
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/logger"
)

// CORS 允许跨域：开发时 vite 代理同源不触发，直连后端调试时兜底
func CORS() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

// Recovery panic 兜底：转成 JSON 500，不让连接挂死；日志带完整堆栈
func Recovery() gin.HandlerFunc {
	return gin.CustomRecovery(func(c *gin.Context, recovered any) {
		logger.From(c.Request.Context()).Error("panic recovered",
			"path", c.Request.URL.Path,
			"panic", recovered,
			"stack", string(debug.Stack()))
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
			"code": 500, "message": "服务器内部错误",
		})
	})
}

// appClaims JWT 载荷：身份（Subject=userID 字符串）+ 租户（orgId）。
// 与 service/auth.go 的签发结构保持同一形状（各层自有定义，token 字段变更需两侧同步）。
type appClaims struct {
	jwt.RegisteredClaims
	OrgID int64 `json:"orgId"`
}

// JWTAuth 校验 Authorization: Bearer <token>，通过后：
//   - userID / orgID 放入 gin Context（CurrentUserID / CurrentOrgID 读取）
//   - userID 写入 request context（logger.From(ctx) 自动带 user_id）
func JWTAuth(secret string) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
		if token == "" {
			// <img src> 场景无法带 Authorization 头：回退读 query 参数 access_token
			// （图片原件展示用；权限语义与 header 相同）
			token = c.Query("access_token")
		}
		if token == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "未登录"})
			return
		}
		claims := appClaims{}
		id, err := jwt.ParseWithClaims(token, &claims, func(t *jwt.Token) (any, error) {
			return []byte(secret), nil
		}, jwt.WithValidMethods([]string{"HS256"}))
		if err != nil || !id.Valid || claims.Subject == "" || claims.OrgID == 0 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "登录已过期"})
			return
		}
		// Subject 存 userID 字符串（雪花 ID 十进制），由 handler 侧转换
		c.Set("userID", claims.Subject)
		c.Set("orgID", claims.OrgID)
		if uid, err := strconv.ParseInt(claims.Subject, 10, 64); err == nil {
			c.Request = c.Request.WithContext(logger.ContextWithUserID(c.Request.Context(), uid))
		}
		c.Next()
	}
}

// CurrentUserID 取当前登录用户 ID（JWTAuth 之后才可用）
func CurrentUserID(c *gin.Context) (int64, error) {
	sub, _ := c.Get("userID")
	s, ok := sub.(string)
	if !ok {
		return 0, errs.Unauthorized("登录已过期")
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, errs.Unauthorized("登录已过期")
	}
	return id, nil
}

// CurrentOrgID 取当前用户所属企业 ID（租户；JWTAuth 之后才可用）
func CurrentOrgID(c *gin.Context) (int64, error) {
	v, ok := c.Get("orgID")
	if !ok {
		return 0, errs.Unauthorized("登录已过期")
	}
	orgID, ok := v.(int64)
	if !ok || orgID == 0 {
		return 0, errs.Unauthorized("登录已过期")
	}
	return orgID, nil
}
