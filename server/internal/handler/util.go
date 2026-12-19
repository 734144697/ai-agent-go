package handler

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

// idStr int64 → 字符串（雪花 ID 对外 JSON 一律字符串）
func idStr(id int64) string { return strconv.FormatInt(id, 10) }

// idPtrStr 可空 int64 → 可空字符串
func idPtrStr(p *int64) *string {
	if p == nil {
		return nil
	}
	s := strconv.FormatInt(*p, 10)
	return &s
}

// parseIDParam 读取任意路径参数 ID（雪花 ID 字符串）
func parseIDParam(c *gin.Context, name string) (int64, error) {
	return strconv.ParseInt(c.Param(name), 10, 64)
}

// parseID 字符串 ID → int64
func parseID(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}
