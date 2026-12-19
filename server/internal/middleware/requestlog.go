package middleware

import (
	"bytes"
	"io"
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/logger"
)

/*
 * RequestLog：统一记录每个 HTTP 请求的输入输出。
 *
 *   Info 级：一条摘要（method/path/status/耗时/ip/字节数），任何请求都有。
 *   Debug 级：请求体与响应体原文（截断到 maxBodyLog），排查问题开 debug 即可。
 *
 * 注意：
 *   - 请求体读出后重新包装回 Body，handler 照常解析，互不影响；
 *   - SSE 流式响应只记录前 maxBodyLog 字节，避免长流刷屏；
 *   - 二进制请求（multipart 等）不记录内容，只记录 content-type 与大小。
 */

const maxBodyLog = 16 * 1024 // 16KB

type bodyWriter struct {
	gin.ResponseWriter
	buf *bytes.Buffer
}

func (w *bodyWriter) Write(b []byte) (int, error) {
	if w.buf.Len() < maxBodyLog {
		rest := maxBodyLog - w.buf.Len()
		if len(b) <= rest {
			w.buf.Write(b)
		} else {
			w.buf.Write(b[:rest])
			w.buf.WriteString("...<truncated>")
		}
	}
	return w.ResponseWriter.Write(b)
}

func RequestLog() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()

		// ---- 请求体捕获并还原 ----
		var reqBody []byte
		if c.Request.Body != nil {
			raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBodyLog))
			if err == nil {
				reqBody = raw
				c.Request.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), c.Request.Body))
			}
		}

		w := &bodyWriter{ResponseWriter: c.Writer, buf: &bytes.Buffer{}}
		c.Writer = w

		c.Next()

		// logger 在 c.Next() 之后创建：此时 JWTAuth 已把 user_id 写入 ctx
		log := logger.From(c.Request.Context())

		isSSE := w.Header().Get("Content-Type") == "text/event-stream"
		// ---- 摘要（Info）----
		fields := []any{
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", w.Status(),
			"latency", time.Since(start).String(),
			"ip", c.ClientIP(),
			"req_bytes", len(reqBody),
			"resp_bytes", w.Size(),
		}
		if isSSE {
			fields = append(fields, "sse", true)
		}

		// ---- 摘要（Info）----
		log.Info("http", fields...)

		// ---- 原文（Debug）----
		if log.Enabled(c.Request.Context(), slog.LevelDebug) {
			if len(reqBody) > 0 && !isBinary(c.Request.Header.Get("Content-Type")) {
				log.Debug("http request body", "body", string(reqBody))
			}
			if w.buf.Len() > 0 && !isSSE {
				log.Debug("http response body", "body", w.buf.String())
			}
		}
	}
}

// isBinary 判断请求体是否为二进制（这类内容不进日志）
func isBinary(contentType string) bool {
	switch contentType {
	case "", "application/json":
		return false
	}
	return true // multipart、octet-stream 等一律视为二进制
}
