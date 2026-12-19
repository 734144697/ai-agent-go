package repository

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"ai-agent-go/server/internal/logger"
)

/*
 * SQL 日志适配器：把 gorm 的每条 SQL 执行转成结构化日志（经 slog，随 LOG_OUTPUT 落盘）。
 *
 * 妙处：ctx 链路打通——gorm 的 Trace 回调拿到的是 dbFrom(ctx) 里的 ctx，
 * logger.From(ctx) 自动带上 request_id/user_id。
 * 于是同一个请求的 "HTTP 进出 + 每条 SQL + worker 任务日志" 全部同链路可查。
 *
 * 级别策略：
 *   SQL 出错            → Error（ErrRecordNotFound 是正常业务流，降为 Debug 防噪音）
 *   超过慢查询阈值      → Warn（带 slow 标记）
 *   其余每条 SQL        → 配置的级别（默认 info）
 */

// SQLLogConfig SQL 日志配置（由 config.Log.SQL 映射而来）
type SQLLogConfig struct {
	Enabled bool
	Level   string // info | debug
	SlowMs  int    // 慢查询阈值（毫秒），0=不判
}

// maxSQLLogLen 单条 SQL 日志截断长度，防止超长语句刷爆日志
const maxSQLLogLen = 2000

type sqlLogger struct {
	level slog.Level
	slow  time.Duration
}

// newSQLLogger 构造 gorm 日志器；关闭时用 gorm 自带的 Discard（零开销）
func newSQLLogger(cfg SQLLogConfig) gormlogger.Interface {
	if !cfg.Enabled {
		return gormlogger.Discard
	}
	lv := slog.LevelInfo
	if cfg.Level == "debug" {
		lv = slog.LevelDebug
	}
	return &sqlLogger{level: lv, slow: time.Duration(cfg.SlowMs) * time.Millisecond}
}

// LogMode 固定级别，不支持运行时切换
func (l *sqlLogger) LogMode(gormlogger.LogLevel) gormlogger.Interface { return l }

// Info/Warn/Error gorm 自身的提示类日志（迁移等），转发到 slog
func (l *sqlLogger) Info(ctx context.Context, msg string, args ...any) {
	logger.L.Log(ctx, slog.LevelDebug, fmt.Sprintf(msg, args...))
}

func (l *sqlLogger) Warn(ctx context.Context, msg string, args ...any) {
	logger.L.Log(ctx, slog.LevelWarn, fmt.Sprintf(msg, args...))
}

func (l *sqlLogger) Error(ctx context.Context, msg string, args ...any) {
	logger.L.Log(ctx, slog.LevelError, fmt.Sprintf(msg, args...))
}

// Trace 每条 SQL 执行的回调：gorm 在这里给出耗时、SQL 原文（参数已内插）与影响行数。
// 统一走 logger.L.Log(ctx, ...)：request_id/user_id 由 ctxHandler 从 ctx 注入，恰好一次。
func (l *sqlLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	elapsed := time.Since(begin)

	switch {
	case err != nil && !errors.Is(err, gorm.ErrRecordNotFound):
		sql, rows := fc()
		logger.L.Log(ctx, slog.LevelError, "sql",
			"sql", truncSQL(sql), "rows", rows, "elapsed", elapsed.String(), "err", err.Error())

	case l.slow > 0 && elapsed > l.slow:
		sql, rows := fc()
		logger.L.Log(ctx, slog.LevelWarn, "sql",
			"sql", truncSQL(sql), "rows", rows, "elapsed", elapsed.String(), "slow", true)

	default:
		sql, rows := fc()
		logger.L.Log(ctx, l.level, "sql",
			"sql", truncSQL(sql), "rows", rows, "elapsed", elapsed.String())
	}
}

func truncSQL(sql string) string {
	if len(sql) <= maxSQLLogLen {
		return sql
	}
	return sql[:maxSQLLogLen] + "...<truncated>"
}
