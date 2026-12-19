package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/cloudwego/eino/schema"

	"ai-agent-go/server/internal/sandbox"
)

/*
 * sandboxfs.go：把沙箱实例适配成 eino DeepAgent 的文件系统执行面。
 *   - sandboxBackend  实现 adk/filesystem.Backend（ls/read/write/edit/glob/grep）
 *   - sandboxShell    实现 adk/filesystem.StreamingShell（execute 流式输出）
 * 所有操作都发生在用户的 OpenSandbox 里，本进程不落任何文件。
 */

// ----- 路径归一（所有文件工具统一入口） -----

// sandboxPath 归一文件工具路径。模型可能给 Windows 风格路径（如
// C:\Users\user\Desktop\make_word.py——eino 工具规范要求"绝对路径"，弱模型
// 常幻觉成 Windows 格式），不归一的话 Linux 会把整个串当文件名落到根目录下
// （产物回收扫不到，用户也拿不到文件）：
//   - 反斜杠 → 斜杠；
//   - 剥 Windows 盘符前缀（C:）；
//   - 相对路径锚定到工作区（与 execute 的 cwd 一致）。
func sandboxPath(p, workspace string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if len(p) >= 2 && p[1] == ':' && isASCIILetter(p[0]) {
		p = strings.TrimPrefix(p[2:], "/") // 剥盘符（含紧跟的 /），剩余部分按相对路径处理
	}
	if p == "" {
		return workspace
	}
	if !strings.HasPrefix(p, "/") {
		p = workspace + "/" + p
	}
	return path.Clean(p)
}

// ensureWorkspace 写类工具（write/edit）的路径约束：归一后必须落在工作区内。
// 超出工作区的绝对路径不改报错（会打断整个 agent 运行），而是剥掉前导 / 按
// 相对路径重定位进工作区——防呆优先：文件落在工作区内才能被产物回收、用户才能拿到。
func ensureWorkspace(p, workspace string) string {
	norm := sandboxPath(p, workspace)
	if norm == workspace || strings.HasPrefix(norm, workspace+"/") {
		return norm
	}
	// /etc/x.txt → /workspace/etc/x.txt（保留目录结构，避免同名冲突）
	return path.Clean(workspace + "/" + strings.TrimPrefix(norm, "/"))
}

func isASCIILetter(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// ----- Backend -----

// sandboxBackend eino filesystem.Backend 的沙箱实现
type sandboxBackend struct {
	ins       sandbox.Instance
	workspace string // 工作区根（路径归一锚点，与 execute 的 cwd 一致）
}

// NewSandboxBackend 把沙箱实例包装为 eino filesystem.Backend。
// workspace：沙箱工作区根路径（cfg.Sandbox.Workspace）。
func NewSandboxBackend(ins sandbox.Instance, workspace string) filesystem.Backend {
	return &sandboxBackend{ins: ins, workspace: workspace}
}

func (b *sandboxBackend) LsInfo(ctx context.Context, req *filesystem.LsInfoRequest) ([]filesystem.FileInfo, error) {
	// 目录不存在等预期内失败由 toolrescue 中间件统一转成文本结果回传模型
	entries, err := b.ins.ListDir(ctx, sandboxPath(req.Path, b.workspace))
	if err != nil {
		return nil, err
	}
	out := make([]filesystem.FileInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, toEinoFileInfo(e))
	}
	return out, nil
}

// maxReadBytes 单次读文件上限（防超大文件撑爆上下文）
const maxReadBytes = 2 << 20

func (b *sandboxBackend) Read(ctx context.Context, req *filesystem.ReadRequest) (*filesystem.FileContent, error) {
	// 文件不存在等预期内失败由 toolrescue 中间件统一转成文本结果回传模型
	rc, err := b.ins.Download(ctx, sandboxPath(req.FilePath, b.workspace))
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxReadBytes))
	if err != nil {
		return nil, err
	}
	content := applyLineWindow(string(data), req.Offset, req.Limit)
	return &filesystem.FileContent{Content: content}, nil
}

// applyLineWindow 按 1-based 行号取窗口（与 eino read_file 语义一致）
func applyLineWindow(content string, offset, limit int) string {
	if offset < 1 {
		offset = 1
	}
	lines := strings.Split(content, "\n")
	if offset > len(lines) {
		return ""
	}
	end := len(lines)
	if limit > 0 && offset+limit-1 < end {
		end = offset + limit - 1
	}
	return strings.Join(lines[offset-1:end], "\n")
}

func (b *sandboxBackend) Write(ctx context.Context, req *filesystem.WriteRequest) error {
	return b.ins.Upload(ctx, ensureWorkspace(req.FilePath, b.workspace), strings.NewReader(req.Content))
}

func (b *sandboxBackend) Edit(ctx context.Context, req *filesystem.EditRequest) error {
	p := ensureWorkspace(req.FilePath, b.workspace)
	rc, err := b.ins.Download(ctx, p)
	if err != nil {
		return err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxReadBytes))
	if err != nil {
		return err
	}
	content := string(data)
	count := strings.Count(content, req.OldString)
	if count == 0 {
		return fmt.Errorf("编辑失败：%s 中未找到要替换的内容", p)
	}
	if count > 1 && !req.ReplaceAll {
		return fmt.Errorf("编辑失败：%s 中有 %d 处匹配，需指定全部替换或提供更精确的内容", p, count)
	}
	newContent := strings.Replace(content, req.OldString, req.NewString, 1)
	if req.ReplaceAll {
		newContent = strings.ReplaceAll(content, req.OldString, req.NewString)
	}
	return b.ins.Upload(ctx, p, strings.NewReader(newContent))
}

func (b *sandboxBackend) GlobInfo(ctx context.Context, req *filesystem.GlobInfoRequest) ([]filesystem.FileInfo, error) {
	base := sandboxPath(req.Path, b.workspace)
	files, err := b.ins.ListDirRecursive(ctx, base)
	if err != nil {
		return nil, err
	}
	out := make([]filesystem.FileInfo, 0)
	for _, f := range files {
		if f.IsDir {
			continue
		}
		// 模式可带相对基目录前缀（如 src/**/*.go），也允许只匹配文件名
		rel := strings.TrimPrefix(f.Path, strings.TrimSuffix(base, "/")+"/")
		if matchGlob(req.Pattern, rel) || matchGlob(req.Pattern, path.Base(f.Path)) {
			out = append(out, toEinoFileInfo(f))
		}
	}
	return out, nil
}

func (b *sandboxBackend) GrepRaw(ctx context.Context, req *filesystem.GrepRequest) ([]filesystem.GrepMatch, error) {
	// 用沙箱内 grep -rn 实现（ripgrep 不一定装了）；
	// 输出 NUL 分隔避免内容里的冒号干扰解析：path NUL line NUL content NUL
	var cmd strings.Builder
	cmd.WriteString("grep -rnIE --null ")
	if req.CaseInsensitive {
		cmd.WriteString("-i ")
	}
	if req.AfterLines > 0 {
		cmd.WriteString(fmt.Sprintf("-A %d ", req.AfterLines))
	}
	if req.BeforeLines > 0 {
		cmd.WriteString(fmt.Sprintf("-B %d ", req.BeforeLines))
	}
	if req.Glob != "" {
		cmd.WriteString(fmt.Sprintf("--include=%s ", shellQ(req.Glob)))
	}
	if req.FileType != "" {
		cmd.WriteString(fmt.Sprintf("--include='*.%s' ", req.FileType))
	}
	cmd.WriteString(shellQ(req.Pattern))
	cmd.WriteString(" ")
	cmd.WriteString(shellQ(sandboxPath(req.Path, b.workspace)))

	res, err := b.ins.RunCommand(ctx, cmd.String())
	if err != nil {
		return nil, err
	}
	// grep 无匹配退出码 1，不算错误
	if res.ExitCode != 0 && res.Stdout == "" {
		if res.Stderr != "" {
			return nil, fmt.Errorf("grep 失败: %s", firstLine(res.Stderr))
		}
		return nil, nil
	}
	return parseGrepOutput(res.Stdout), nil
}

// parseGrepOutput 解析 grep --null 的输出：path\0line\0content\n
func parseGrepOutput(out string) []filesystem.GrepMatch {
	var matches []filesystem.GrepMatch
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\x00")
		if len(parts) != 3 {
			continue
		}
		var lineNo int
		fmt.Sscanf(parts[1], "%d", &lineNo)
		matches = append(matches, filesystem.GrepMatch{
			Path:    parts[0],
			Line:    lineNo,
			Content: strings.TrimRight(parts[2], "\r"),
		})
	}
	return matches
}

func toEinoFileInfo(f sandbox.FileInfo) filesystem.FileInfo {
	return filesystem.FileInfo{
		Path:       f.Path,
		IsDir:      f.IsDir,
		Size:       f.Size,
		ModifiedAt: f.ModifiedAt.Format(time.RFC3339),
	}
}

// ----- StreamingShell -----

// sandboxShell eino filesystem.StreamingShell 的沙箱实现（execute 工具）
type sandboxShell struct {
	ins sandbox.Instance
}

// NewSandboxShell 把沙箱实例包装为 eino filesystem.StreamingShell
func NewSandboxShell(ins sandbox.Instance) filesystem.StreamingShell {
	return &sandboxShell{ins: ins}
}

// ExecuteStreaming 流式执行命令：输出增量逐块推送，最后一块带退出码
func (s *sandboxShell) ExecuteStreaming(ctx context.Context, input *filesystem.ExecuteRequest) (*schema.StreamReader[*filesystem.ExecuteResponse], error) {
	sr, sw := schema.Pipe[*filesystem.ExecuteResponse](8)
	go func() {
		var execErr error
		var exitCode int
		err := s.ins.RunCommandStream(ctx, input.Command, &sandbox.CommandStream{
			OnOutput: func(o sandbox.CommandOutput) error {
				if o.Text == "" {
					return nil
				}
				// execd 按行投递且剥离换行（部分行缓冲到行尾才发），
				// 补回换行：否则终端卡片和回传模型的工具结果都会粘成一行
				sw.Send(&filesystem.ExecuteResponse{Output: o.Text + "\n"}, nil)
				return nil
			},
			OnResult: func(result sandbox.CommandResult, err error) error {
				exitCode = result.ExitCode
				execErr = err
				return nil
			},
		})
		if err != nil && execErr == nil {
			execErr = err
		}
		if execErr != nil {
			sw.Send(nil, execErr)
		} else {
			code := exitCode
			sw.Send(&filesystem.ExecuteResponse{ExitCode: &code}, nil)
		}
		sw.Close()
	}()
	return sr, nil
}

// matchGlob 支持 * ? 与 ** 的路径匹配（** 匹配任意层级，含零层）
func matchGlob(pattern, name string) bool {
	return matchSegments(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegments(pat, name []string) bool {
	if len(pat) == 0 {
		return len(name) == 0
	}
	if pat[0] == "**" {
		// ** 匹配零层或多层
		for skip := 0; skip <= len(name); skip++ {
			if matchSegments(pat[1:], name[skip:]) {
				return true
			}
		}
		return false
	}
	if len(name) == 0 {
		return false
	}
	if ok, err := path.Match(pat[0], name[0]); err != nil || !ok {
		return false
	}
	return matchSegments(pat[1:], name[1:])
}

func shellQ(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func firstLine(s string) string {
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return s[:idx]
	}
	return s
}

// 确保 sandbox.ErrNotFound 语义可被上层识别（编译期引用，防改名失联）
var _ = errors.Is(nil, sandbox.ErrNotFound)
