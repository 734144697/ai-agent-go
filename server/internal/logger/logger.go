package logger

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"

	"ai-agent-go/server/internal/config"
)

/*
 * 统一日志入口（JSON 结构化）。
 *
 * 输出目标（LOG_OUTPUT）：stdout（默认）| file | both
 * 文件模式（LOG_ROTATE_MODE）：daily 按天 / size 按大小滚动，见 rotate.go
 * api 和 worker 两个进程的文件名不同（api-*.log / worker-*.log），互不干扰。
 *
 * 核心机制：ctx 感知。
 *   - middleware 在请求进入时把 request_id / user_id 写入 request context；
 *   - 任何代码用 logger.From(ctx) 打日志，这两个字段自动带上；
 *   - 和请求无关的日志（启动、定时任务）继续用 logger.L。
 *
 * 使用约定：
 *   请求链路上的代码一律 logger.From(ctx)，禁止用 logger.L（会丢 request_id）。
 */

var L *slog.Logger

// ctxKey 避免与其他包的 context key 冲突
type ctxKey string

const (
	keyRequestID ctxKey = "request_id"
	keyUserID    ctxKey = "user_id"
)

// Init 初始化全局 logger。proc 为进程名（api/worker），用作日志文件名前缀。
func Init(cfg config.LogConfig, proc string) {
	lv := parseLevel(cfg.Level)

	var w io.Writer = os.Stdout
	switch cfg.Output {
	case "file":
		w = NewRotateWriter(rotateConfigOf(cfg, proc))
	case "both":
		w = io.MultiWriter(os.Stdout, NewRotateWriter(rotateConfigOf(cfg, proc)))
	}

	L = slog.New(&ctxHandler{slog.NewJSONHandler(w, &slog.HandlerOptions{Level: lv})})
	slog.SetDefault(L)
}

func rotateConfigOf(cfg config.LogConfig, proc string) RotateConfig {
	return RotateConfig{
		Dir:        cfg.File.Dir,
		Name:       proc + ".log",
		Mode:       cfg.File.Mode,
		MaxSizeMB:  int64(cfg.File.MaxSizeMB),
		MaxAgeDays: cfg.File.MaxAgeDays,
		MaxBackups: cfg.File.MaxBackups,
	}
}

func parseLevel(level string) slog.Level {
	switch strings.ToLower(level) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// From 返回带 ctx 信息的 logger：自动附加 request_id / user_id（存在才附）。
func From(ctx context.Context) *slog.Logger {
	if ctx == nil {
		return slog.Default()
	}
	return slog.New(slog.Default().Handler().WithAttrs(ctxAttrs(ctx)))
}

// ----- context 读写（middleware 与跨层传递使用） -----

func ContextWithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, keyRequestID, id)
}

func RequestIDFrom(ctx context.Context) string {
	if v, ok := ctx.Value(keyRequestID).(string); ok {
		return v
	}
	return ""
}

func ContextWithUserID(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, keyUserID, id)
}

func UserIDFrom(ctx context.Context) int64 {
	if v, ok := ctx.Value(keyUserID).(int64); ok {
		return v
	}
	return 0
}

// ----- ctxHandler：把 context 里的追踪字段注入每条日志 -----

type ctxHandler struct {
	slog.Handler
}

func (h *ctxHandler) Handle(ctx context.Context, r slog.Record) error {
	for _, a := range ctxAttrs(ctx) {
		r.AddAttrs(a)
	}
	return h.Handler.Handle(ctx, r)
}

func (h *ctxHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &ctxHandler{h.Handler.WithAttrs(attrs)}
}

func (h *ctxHandler) WithGroup(name string) slog.Handler {
	return &ctxHandler{h.Handler.WithGroup(name)}
}

func ctxAttrs(ctx context.Context) []slog.Attr {
	attrs := make([]slog.Attr, 0, 2)
	if id := RequestIDFrom(ctx); id != "" {
		attrs = append(attrs, slog.String("request_id", id))
	}
	if uid := UserIDFrom(ctx); uid != 0 {
		attrs = append(attrs, slog.Int64("user_id", uid))
	}
	return attrs
}
