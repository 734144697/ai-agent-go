package sandbox

import (
	"context"
	"io"
	"time"
)

/*
 * sandbox：OpenSandbox 沙箱的抽象接口 + OpenSandbox 实现 + 生命周期管理。
 *
 * 职责边界：
 *   - Instance       —— 一个可用沙箱的执行面（命令/文件），供 eino Backend/Shell 与
 *                       task 包的附件推送/产物回传使用；
 *   - Manager        —— "每用户一个沙箱"的生命周期：创建/复用/续期/空闲销毁。
 * DB 映射行（sandboxes 表）由 Manager 维护，接口实现不感知数据库。
 * 这是唯一 import OpenSandbox SDK 的包，SDK 签名变化只改这里。
 */

// FileInfo 沙箱内文件元信息
type FileInfo struct {
	Path       string    `json:"path"`
	IsDir      bool      `json:"isDir"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

// CommandOutput 一条命令输出（stdout/stderr 增量）
type CommandOutput struct {
	Stream string // stdout / stderr
	Text   string
}

// CommandResult 命令执行终态
type CommandResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// CommandStream 命令流式执行的回调集合（nil 回调跳过）
type CommandStream struct {
	// OnOutput 每个 stdout/stderr 增量块（可选）
	OnOutput func(output CommandOutput) error
	// OnResult 命令结束（必调；err 非空表示执行失败）
	OnResult func(result CommandResult, err error) error
}

// Instance 一个已就绪的沙箱实例
type Instance interface {
	// ID 沙箱标识（OpenSandbox 服务端的 sandbox id）
	ID() string

	// RunCommand 同步执行 shell 命令，返回合并输出与退出码
	RunCommand(ctx context.Context, command string) (*CommandResult, error)
	// RunCommandStream 流式执行 shell 命令；回调在内部 goroutine 调用，
	// 返回前保证 OnResult 已被调过
	RunCommandStream(ctx context.Context, command string, stream *CommandStream) error

	// Upload 上传文件（内容整体读入内存；调用方控制大小）
	Upload(ctx context.Context, path string, r io.Reader) error
	// Download 下载文件内容（调用方负责 Close）
	Download(ctx context.Context, path string) (io.ReadCloser, error)
	// ListDir 列目录（单层）
	ListDir(ctx context.Context, path string) ([]FileInfo, error)
	// ListDirRecursive 递归列出目录下全部文件（含子目录，不含目录本身）
	ListDirRecursive(ctx context.Context, path string) ([]FileInfo, error)
	// Stat 文件元信息；不存在返回 ErrNotFound
	Stat(ctx context.Context, path string) (*FileInfo, error)
	// MkdirAll 递归建目录
	MkdirAll(ctx context.Context, path string) error
	// Delete 删除文件（幂等）
	Delete(ctx context.Context, paths ...string) error

	// Destroy 销毁沙箱（OpenSandbox 服务端删除）
	Destroy(ctx context.Context) error
}

// ErrNotFound 目标不存在（文件/路径）
var ErrNotFound = errNotFound{}

type errNotFound struct{}

func (errNotFound) Error() string { return "sandbox: 目标不存在" }
