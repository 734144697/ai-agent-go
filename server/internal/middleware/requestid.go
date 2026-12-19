package middleware

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"ai-agent-go/server/internal/logger"
)

/*
 * RequestID：每个请求生成唯一 request_id。
 *   - 写入 response header X-Request-ID（前端/用户报障时可提供）；
 *   - 写入 request context，logger.From(ctx) 的所有日志自动携带；
 *   - 请求头自带 X-Request-ID 时沿用（接入网关/链路追踪时用）。
 */

const HeaderRequestID = "X-Request-ID"

func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(HeaderRequestID)
		if id == "" {
			id = uuid.NewString()
		}
		c.Writer.Header().Set(HeaderRequestID, id)
		ctx := logger.ContextWithRequestID(c.Request.Context(), id)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}
