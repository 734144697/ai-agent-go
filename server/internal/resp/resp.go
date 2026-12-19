package resp

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/logger"
)

/*
 * 统一响应出口：所有 handler 的成功/失败都经过这里，
 * 保证响应结构恒为 { code, message, data }，与前端 request.js 的约定一致。
 */

type Body struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func OK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, Body{Code: 0, Message: "ok", Data: data})
}

// Handle 把 handler 返回的 error 归一化后写入响应并记录日志。
// 业务错误（*errs.BusinessError）不记 error 级日志；其余按内部错误处理。
func Handle(c *gin.Context, err error) {
	code := codeOf(err)
	status := http.StatusOK
	if code == 401 {
		status = http.StatusUnauthorized // 前端拦截器依赖真实 401 状态码
	}
	c.JSON(status, Body{Code: code, Message: MessageOf(err)})
	if !isBusiness(err) {
		logger.From(c.Request.Context()).Error("internal error",
			"path", c.Request.URL.Path, "err", err)
	}
}

// MessageOf 提取错误对用户展示的消息（SSE 错误事件等非 JSON 场景使用）
func MessageOf(err error) string {
	switch {
	case err == nil:
		return "ok"
	case isBusiness(err):
		var biz *errs.BusinessError
		_ = errors.As(err, &biz)
		return biz.Message
	case errors.Is(err, gorm.ErrRecordNotFound):
		return "资源不存在"
	default:
		return "服务器开小差了，请稍后重试"
	}
}

// codeOf 错误码归一化：业务错误用自身 code，未分类错误归为 500
func codeOf(err error) int {
	switch {
	case isBusiness(err):
		var biz *errs.BusinessError
		_ = errors.As(err, &biz)
		return biz.Code
	case errors.Is(err, gorm.ErrRecordNotFound):
		return 404
	default:
		return 500
	}
}

func isBusiness(err error) bool {
	var biz *errs.BusinessError
	return errors.As(err, &biz)
}
