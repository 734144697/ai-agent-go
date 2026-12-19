package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

/*
 * RotateWriter：线程安全的滚动日志文件写入器。
 *
 *   daily 模式：永远写"当天日期"的文件（api-2026-11-13.log），跨天自动切换新文件；
 *   size  模式：写固定名（api.log），超过 MaxSizeMB 后把当前文件改名滚出，再开新文件。
 *
 * 保留策略：
 *   MaxAgeDays>0 —— 删除修改时间早于 N 天前的历史日志（两种模式通用）
 *   MaxBackups>0 —— size 模式下最多保留 N 个滚出的历史文件
 *
 * 线程安全：写与切换互斥。多进程不要写同一个文件（api/worker 各自文件名，见 Init）。
 */

type RotateConfig struct {
	Dir        string // 日志目录
	Name       string // 基础文件名，如 api.log
	Mode       string // daily | size
	MaxSizeMB  int64  // size 模式：单文件上限（MB）
	MaxAgeDays int    // 历史日志保留天数，0=永久
	MaxBackups int    // size 模式：最多保留的历史文件数，0=不限
}

type RotateWriter struct {
	mu    sync.Mutex
	cfg   RotateConfig
	file  *os.File
	size  int64
	day   string
	seq   int
	now   func() time.Time // 可注入，测试跨天用
	onErr func(err error)  // 出错回调（兜底打 stderr）
}

func NewRotateWriter(cfg RotateConfig) *RotateWriter {
	return NewRotateWriterAt(cfg, time.Now)
}

// NewRotateWriterAt 同 NewRotateWriter，但可注入时钟（测试跨天滚动场景用）
func NewRotateWriterAt(cfg RotateConfig, now func() time.Time) *RotateWriter {
	w := &RotateWriter{cfg: cfg, now: now}
	w.onErr = func(err error) {
		fmt.Fprintln(os.Stderr, "logger rotate error:", err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.openLocked(w.now())
	return w
}

func (w *RotateWriter) base() string {
	return strings.TrimSuffix(w.cfg.Name, filepath.Ext(w.cfg.Name))
}

// currentName 当前活跃文件名
func (w *RotateWriter) currentName(now time.Time) string {
	if w.cfg.Mode == "daily" {
		return fmt.Sprintf("%s-%s.log", w.base(), now.Format("2006-01-02"))
	}
	return w.cfg.Name // size 模式固定名，滚动时改名
}

func (w *RotateWriter) openLocked(now time.Time) {
	if err := os.MkdirAll(w.cfg.Dir, 0o755); err != nil {
		w.onErr(err)
	}
	path := filepath.Join(w.cfg.Dir, w.currentName(now))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		w.onErr(err)
		w.file = nil
		return
	}
	st, err := f.Stat()
	w.size, w.day = 0, now.Format("2006-01-02")
	if err == nil {
		w.size = st.Size()
	}
	w.file = f
}

// Write 实现 io.Writer（slog 每条日志调一次，一行一个 JSON）
func (w *RotateWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	now := w.now()
	if w.needRotateLocked(now, len(p)) {
		w.rotateLocked(now)
	}
	if w.file == nil { // 打开失败时的兜底：丢给 stderr，日志不丢
		return os.Stderr.Write(p)
	}
	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *RotateWriter) needRotateLocked(now time.Time, incoming int) bool {
	if w.cfg.Mode == "daily" {
		return now.Format("2006-01-02") != w.day
	}
	if w.cfg.MaxSizeMB <= 0 {
		return false
	}
	return w.size+int64(incoming) > w.cfg.MaxSizeMB*1024*1024
}

func (w *RotateWriter) rotateLocked(now time.Time) {
	if w.file != nil {
		_ = w.file.Close()
		// size 模式：把刚写满的文件改名滚出，腾出固定名给新文件
		if w.cfg.Mode == "size" {
			w.seq++
			rolled := filepath.Join(w.cfg.Dir, fmt.Sprintf("%s-%s.%03d.log",
				w.base(), now.Format("20060102-150405"), w.seq))
			_ = os.Rename(filepath.Join(w.cfg.Dir, w.cfg.Name), rolled)
		}
	}
	w.openLocked(now)
	w.cleanupLocked(now)
}

// cleanupLocked 应用保留策略
func (w *RotateWriter) cleanupLocked(now time.Time) {
	matches, _ := filepath.Glob(filepath.Join(w.cfg.Dir, w.base()+"-*.log"))
	if len(matches) == 0 {
		return
	}

	switch {
	case w.cfg.Mode == "daily" && w.cfg.MaxAgeDays > 0:
		// 按天模式：删修改时间早于 N 天前的
		cutoff := now.AddDate(0, 0, -w.cfg.MaxAgeDays)
		for _, f := range matches {
			st, err := os.Stat(f)
			if err == nil && st.ModTime().Before(cutoff) {
				_ = os.Remove(f)
			}
		}

	case w.cfg.Mode == "size" && w.cfg.MaxBackups > 0:
		// size 模式：按修改时间倒序，只保留最新 N 个历史文件
		sort.Slice(matches, func(i, j int) bool {
			si, erri := os.Stat(matches[i])
			sj, errj := os.Stat(matches[j])
			if erri != nil || errj != nil {
				return matches[i] < matches[j]
			}
			return si.ModTime().After(sj.ModTime())
		})
		if len(matches) > w.cfg.MaxBackups {
			for _, f := range matches[w.cfg.MaxBackups:] {
				_ = os.Remove(f)
			}
		}
	}
}

func (w *RotateWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		return w.file.Close()
	}
	return nil
}
