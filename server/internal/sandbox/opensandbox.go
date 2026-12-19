package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	opensandbox "github.com/alibaba/OpenSandbox/sdks/sandbox/go"

	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/safe"
)

/*
 * opensandbox.go：Instance 接口的 OpenSandbox SDK 实现。
 * 注意：SDK 的 Sandbox 句柄不保存连接状态（HTTP 客户端无态），
 * 同一沙箱每次调用都带 sandbox id 请求服务端，因此可安全跨任务复用。
 */

// Client OpenSandbox 客户端封装（连接配置 + 便捷创建/连接/销毁）
type Client struct {
	cfg config.SandboxConfig
	log *slog.Logger
}

// NewClient 创建 OpenSandbox 客户端
func NewClient(cfg config.SandboxConfig) *Client {
	return &Client{cfg: cfg, log: logger.L}
}

// connectionConfig 组装 SDK 连接配置
func (c *Client) connectionConfig() opensandbox.ConnectionConfig {
	return opensandbox.ConnectionConfig{
		Domain:              c.cfg.ServerURL,
		Protocol:            c.cfg.Protocol,
		APIKey:              c.cfg.APIKey,
		EndpointHostRewrite: c.cfg.EndpointHostRewrite,
		// ServerProxy：命令/文件请求经 server 反代（而非直连沙箱容器）。
		// macOS Docker Desktop 上宿主机无法路由容器 bridge IP，本地必须开启；
		// 生产 K8s（ingress 直连）关闭。
		UseServerProxy: c.cfg.ServerProxy,
		// 创建沙箱（首次可能拉镜像）/ 文件下载等非流式请求放宽容忍度；
		// SSE 流与上传下载不受此值约束
		RequestTimeout: 5 * time.Minute,
	}
}

// Create 新建沙箱（等待就绪后返回 Instance）
func (c *Client) Create(ctx context.Context) (Instance, error) {
	ttl := int(c.cfg.TTL.Seconds())
	opts := opensandbox.SandboxCreateOptions{
		Image:          c.cfg.Image,
		TimeoutSeconds: &ttl,
		ReadyTimeout:   c.cfg.ReadyTimeout,
	}
	if rl := c.resourceLimits(); rl != nil {
		opts.ResourceLimits = rl
	}
	sbx, err := opensandbox.CreateSandbox(ctx, c.connectionConfig(), opts)
	if err != nil {
		return nil, fmt.Errorf("创建沙箱失败: %w", err)
	}
	ins := &openSandboxInstance{sbx: sbx, cfg: c.cfg}
	// 初始化工作目录
	if err := ins.MkdirAll(ctx, c.cfg.Workspace); err != nil {
		_ = sbx.Kill(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("初始化沙箱工作目录失败: %w", err)
	}
	return ins, nil
}

// resourceLimits CPU/内存上限（.env SANDBOX_CPU/SANDBOX_MEMORY，K8s 格式如 "2"/"2Gi"）。
// 沙箱内跑 Chromium（浏览器工具），此前不传时一直落在 SDK 默认 1 CPU/2Gi，配置不生效。
func (c *Client) resourceLimits() opensandbox.ResourceLimits {
	if c.cfg.CPU == "" && c.cfg.Memory == "" {
		return nil
	}
	rl := opensandbox.ResourceLimits{}
	if c.cfg.CPU != "" {
		rl["cpu"] = c.cfg.CPU
	}
	if c.cfg.Memory != "" {
		rl["memory"] = c.cfg.Memory
	}
	return rl
}

// Connect 按沙箱 ID 连接已有沙箱（连接失败返回错误，调用方决定是否重建）
func (c *Client) Connect(ctx context.Context, sandboxID string) (Instance, error) {
	sbx, err := opensandbox.ConnectSandbox(ctx, c.connectionConfig(), sandboxID,
		opensandbox.ReadyOptions{Timeout: c.cfg.ReadyTimeout})
	if err != nil {
		return nil, fmt.Errorf("连接沙箱失败: %w", err)
	}
	return &openSandboxInstance{sbx: sbx, cfg: c.cfg}, nil
}

// Destroy 按沙箱 ID 直接销毁（GC 用，无需连接）
func (c *Client) Destroy(ctx context.Context, sandboxID string) error {
	lc := opensandbox.NewLifecycleClient(
		c.cfg.Protocol+"://"+c.cfg.ServerURL, c.cfg.APIKey)
	return lc.DeleteSandbox(ctx, sandboxID)
}

// CreateFromSnapshot 从快照恢复新沙箱（用户工作区持久化：快照=上次工作区状态）
func (c *Client) CreateFromSnapshot(ctx context.Context, snapshotID string) (Instance, error) {
	ttl := int(c.cfg.TTL.Seconds())
	opts := opensandbox.SandboxCreateOptions{
		SnapshotID:     snapshotID,
		TimeoutSeconds: &ttl,
		ReadyTimeout:   c.cfg.ReadyTimeout,
	}
	if rl := c.resourceLimits(); rl != nil {
		opts.ResourceLimits = rl
	}
	sbx, err := opensandbox.CreateSandbox(ctx, c.connectionConfig(), opts)
	if err != nil {
		return nil, fmt.Errorf("从快照恢复沙箱失败: %w", err)
	}
	ins := &openSandboxInstance{sbx: sbx, cfg: c.cfg}
	// 恢复的快照可能没有工作目录（防御：首次打快照前被销毁等场景）
	if err := ins.MkdirAll(ctx, c.cfg.Workspace); err != nil {
		_ = sbx.Kill(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("初始化沙箱工作目录失败: %w", err)
	}
	return ins, nil
}

// SnapshotSandbox 给运行中的沙箱打快照（返回的快照可能还在 Creating，调用方按需等待）
func (c *Client) SnapshotSandbox(ctx context.Context, sandboxID, name string) (*opensandbox.SnapshotInfo, error) {
	lc := opensandbox.NewLifecycleClient(
		c.cfg.Protocol+"://"+c.cfg.ServerURL, c.cfg.APIKey)
	info, err := lc.CreateSnapshot(ctx, sandboxID, opensandbox.CreateSnapshotRequest{Name: name})
	if err != nil {
		return nil, fmt.Errorf("创建快照失败: %w", err)
	}
	return info, nil
}

// ListSnapshotsByName 按名字查快照（分页取一页，一般只有一两份）
func (c *Client) ListSnapshotsByName(ctx context.Context, name string) ([]opensandbox.SnapshotInfo, error) {
	lc := opensandbox.NewLifecycleClient(
		c.cfg.Protocol+"://"+c.cfg.ServerURL, c.cfg.APIKey)
	resp, err := lc.ListSnapshots(ctx, opensandbox.ListSnapshotsOptions{Name: name, PageSize: 20})
	if err != nil {
		return nil, fmt.Errorf("查询快照失败: %w", err)
	}
	return resp.Items, nil
}

// DeleteSnapshot 删除快照（rotation 清理旧快照用）
func (c *Client) DeleteSnapshot(ctx context.Context, snapshotID string) error {
	lc := opensandbox.NewLifecycleClient(
		c.cfg.Protocol+"://"+c.cfg.ServerURL, c.cfg.APIKey)
	return lc.DeleteSnapshot(ctx, snapshotID)
}

// WaitSnapshotReady 等快照进入 Ready（轮询；Creating 通常秒级，超时返回最后状态）
func (c *Client) WaitSnapshotReady(ctx context.Context, snapshotID string, timeout time.Duration) (*opensandbox.SnapshotInfo, error) {
	lc := opensandbox.NewLifecycleClient(
		c.cfg.Protocol+"://"+c.cfg.ServerURL, c.cfg.APIKey)
	deadline := time.Now().Add(timeout)
	for {
		info, err := lc.GetSnapshot(ctx, snapshotID)
		if err != nil {
			return nil, err
		}
		switch info.Status.State {
		case opensandbox.SnapshotStateReady:
			return info, nil
		case opensandbox.SnapshotStateFailed, opensandbox.SnapshotStateDeleting:
			return nil, fmt.Errorf("快照不可用: state=%s reason=%s", info.Status.State, info.Status.Reason)
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待快照 Ready 超时: state=%s", info.Status.State)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// openSandboxInstance Instance 的 SDK 实现
type openSandboxInstance struct {
	sbx *opensandbox.Sandbox
	cfg config.SandboxConfig

	// execd 数据面客户端（取消命令用；SDK 门面未暴露 InterruptCommand，
	// 这里用公开 API 复刻，端点解析结果惰性缓存）
	execdOnce sync.Once
	execdCli  *opensandbox.ExecdClient
	execdErr  error
}

func (i *openSandboxInstance) ID() string { return i.sbx.ID() }

// RunCommand 同步执行命令，合并 stdout/stderr
func (i *openSandboxInstance) RunCommand(ctx context.Context, command string) (*CommandResult, error) {
	res, err := i.run(ctx, command)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// run 执行命令并等待完成（工作目录 = 配置的 Workspace）
func (i *openSandboxInstance) run(ctx context.Context, command string) (*CommandResult, error) {
	return i.runAt(ctx, command, i.cfg.Workspace)
}

// runAt 在指定目录执行命令（目录必须已存在，execd 会校验 cwd）
func (i *openSandboxInstance) runAt(ctx context.Context, command, cwd string) (*CommandResult, error) {
	execution, err := i.sbx.RunCommandWithOpts(ctx, opensandbox.RunCommandRequest{
		Command: command,
		Cwd:     cwd,
		Timeout: i.cfg.CommandTimeoutMs,
	}, nil)
	if err != nil {
		return nil, err
	}
	result := &CommandResult{
		Stdout:   joinOutputs(execution.Stdout),
		Stderr:   joinOutputs(execution.Stderr),
		ExitCode: 0,
	}
	if execution.ExitCode != nil {
		result.ExitCode = *execution.ExitCode
	}
	return result, nil
}

// joinOutputs 合并 execd 输出事件为完整文本。
// execd 的 SSE 传输按行投递且剥离换行符（部分行会缓冲到行尾才发），
// 直接拼接会把多行粘成一行——产物回收解析 find 输出时踩过（路径粘连导致下载失败），
// 必须逐事件补回换行。
func joinOutputs(msgs []opensandbox.OutputMessage) string {
	if len(msgs) == 0 {
		return ""
	}
	var b strings.Builder
	for i, m := range msgs {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(m.Text)
	}
	return b.String()
}

// RunCommandStream 流式执行命令（SSE）。ctx 取消时除了断开数据连接（放弃接收），
// 还会尽力调用 execd 的 InterruptCommand 让服务端真正杀掉沙箱内进程——
// 用户停止生成时正在执行的命令不能留到命令超时才结束。
func (i *openSandboxInstance) RunCommandStream(ctx context.Context, command string, stream *CommandStream) error {
	var (
		lastErr  error
		exitCode int
		execID   string
	)
	_, err := i.sbx.RunCommandWithOpts(ctx, opensandbox.RunCommandRequest{
		Command: command,
		Cwd:     i.cfg.Workspace,
		Timeout: i.cfg.CommandTimeoutMs,
	}, &opensandbox.ExecutionHandlers{
		SkipAccumulation: true, // 流式场景不需要 SDK 侧攒内存
		OnInit: func(init opensandbox.ExecutionInit) error {
			execID = init.ID // 命令执行 ID（中断用）
			return nil
		},
		OnStdout: func(m opensandbox.OutputMessage) error {
			if stream != nil && stream.OnOutput != nil {
				return stream.OnOutput(CommandOutput{Stream: "stdout", Text: m.Text})
			}
			return nil
		},
		OnStderr: func(m opensandbox.OutputMessage) error {
			if stream != nil && stream.OnOutput != nil {
				return stream.OnOutput(CommandOutput{Stream: "stderr", Text: m.Text})
			}
			return nil
		},
		OnComplete: func(opensandbox.ExecutionComplete) error { return nil },
		OnError: func(e opensandbox.ExecutionError) error {
			// 非零退出码是正常工具结果：退出码经 RunCommandStream 的 OnResult
			// 带回（eino 渲染成 "[Command failed with exit code N]" 给模型自纠，
			// stderr 已随 OnOutput 转发）。只有无退出码的异常才算执行错误。
			if e.ExitCode != nil {
				exitCode = *e.ExitCode
				return nil
			}
			lastErr = fmt.Errorf("命令执行异常: %s", e.Value)
			return nil
		},
	})
	if err != nil && lastErr == nil {
		lastErr = err
	}
	if stream != nil && stream.OnResult != nil {
		stream.OnResult(CommandResult{ExitCode: exitCode}, lastErr)
	}
	// 取消（用户停止生成）：异步中断服务端进程，不阻塞调用方保存部分结果
	if ctx.Err() != nil && execID != "" {
		execID := execID
		safe.Go(logger.L, "sandbox.interrupt", func() { i.interruptCommand(execID) })
	}
	return lastErr
}

// interruptCommand 让 execd 服务端中断正在执行的命令（杀掉沙箱内进程）。
// 失败只记日志：命令自身有超时（SANDBOX_COMMAND_TIMEOUT_MS）兜底。
func (i *openSandboxInstance) interruptCommand(execID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := i.execdClient(ctx)
	if err != nil {
		logger.L.Warn("解析 execd 数据面端点失败，跳过命令中断", "sandbox", i.ID(), "err", err)
		return
	}
	if err := cli.InterruptCommand(ctx, execID); err != nil {
		logger.L.Warn("中断沙箱命令失败（依赖命令超时兜底）", "sandbox", i.ID(), "execID", execID, "err", err)
		return
	}
	logger.L.Info("已中断沙箱命令", "sandbox", i.ID(), "execID", execID)
}

// execdClient 惰性构建 execd 数据面客户端。SDK 的 Sandbox 门面把 execd 藏在私有字段，
// 这里按 resolveExecd 的实现用公开 API 复刻：lifecycle 解析端点（含 server 代理鉴权头）
// → NewExecdClient。端点解析结果跨调用缓存（同一沙箱不变）。
func (i *openSandboxInstance) execdClient(ctx context.Context) (*opensandbox.ExecdClient, error) {
	i.execdOnce.Do(func() {
		lc := opensandbox.NewLifecycleClient(i.cfg.Protocol+"://"+i.cfg.ServerURL, i.cfg.APIKey)
		useProxy := i.cfg.ServerProxy
		ep, err := lc.GetEndpoint(ctx, i.sbx.ID(), opensandbox.DefaultExecdPort, &useProxy)
		if err != nil {
			i.execdErr = fmt.Errorf("解析 execd 端点失败: %w", err)
			return
		}
		url := ep.Endpoint
		for from, to := range i.cfg.EndpointHostRewrite {
			url = strings.ReplaceAll(url, from, to)
		}
		if !strings.HasPrefix(url, "http") {
			url = i.cfg.Protocol + "://" + url
		}
		headers := make(map[string]string, len(ep.Headers)+1)
		for k, v := range ep.Headers {
			headers[k] = v
		}
		if i.cfg.ServerProxy && i.cfg.APIKey != "" {
			// server 代理鉴权头（与 SDK 内部 resolveExecd 一致）
			headers["OPEN-SANDBOX-API-KEY"] = i.cfg.APIKey
		}
		i.execdCli = opensandbox.NewExecdClient(url, "", opensandbox.WithHeaders(headers))
	})
	return i.execdCli, i.execdErr
}

// Upload 上传文件（整体读入内存；附件/技能文件都在 MB 级，可接受）
func (i *openSandboxInstance) Upload(ctx context.Context, path string, r io.Reader) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	name := path
	if idx := strings.LastIndexByte(path, '/'); idx >= 0 {
		name = path[idx+1:]
	}
	return i.sbx.UploadFile(ctx, strings.NewReader(string(data)), opensandbox.UploadFileOptions{
		FileName: name,
		Metadata: opensandbox.FileMetadata{Path: path},
	})
}

// Download 下载文件
func (i *openSandboxInstance) Download(ctx context.Context, path string) (io.ReadCloser, error) {
	rc, err := i.sbx.DownloadFile(ctx, path, "")
	if err != nil {
		return nil, translateFileError(err, path)
	}
	return rc, nil
}

// translateFileError 把 SDK 404 翻译为 ErrNotFound（其余原样返回）
func translateFileError(err error, path string) error {
	if err == nil {
		return nil
	}
	var apiErr *opensandbox.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	return err
}

// ListDir 列目录（单层）
func (i *openSandboxInstance) ListDir(ctx context.Context, path string) ([]FileInfo, error) {
	entries, err := i.sbx.ListDirectory(ctx, path)
	if err != nil {
		return nil, translateFileError(err, path)
	}
	return convertFileInfos(entries), nil
}

// ListDirRecursive 递归列目录（用 find 命令实现，一次拿全量）
func (i *openSandboxInstance) ListDirRecursive(ctx context.Context, path string) ([]FileInfo, error) {
	// 输出格式：type(f/d)\tsize\tmtime(unix)\tpath
	cmd := fmt.Sprintf(
		`find %s -mindepth 1 -printf '%%y\t%%s\t%%T@\t%%p\n' 2>/dev/null`, shellQuote(path))
	res, err := i.RunCommand(ctx, cmd)
	if err != nil {
		return nil, err
	}
	out := res.Stdout
	if out == "" {
		return nil, nil
	}
	var files []FileInfo
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) != 4 {
			continue
		}
		var size int64
		fmt.Sscanf(parts[1], "%d", &size)
		var mtime float64
		fmt.Sscanf(parts[2], "%f", &mtime)
		files = append(files, FileInfo{
			Path:       parts[3],
			IsDir:      parts[0] == "d",
			Size:       size,
			ModifiedAt: time.Unix(int64(mtime), 0),
		})
	}
	return files, nil
}

// Stat 文件元信息
func (i *openSandboxInstance) Stat(ctx context.Context, path string) (*FileInfo, error) {
	infos, err := i.sbx.GetFileInfo(ctx, path)
	if err != nil {
		return nil, translateFileError(err, path)
	}
	info, ok := infos[path]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	return &FileInfo{
		Path:       path,
		IsDir:      isDirType(info.Type),
		Size:       info.Size,
		ModifiedAt: info.ModifiedAt,
	}, nil
}

// MkdirAll 递归建目录（在根目录执行：目标目录可能还不存在，不能作为 cwd）
func (i *openSandboxInstance) MkdirAll(ctx context.Context, path string) error {
	res, err := i.runAt(ctx, "mkdir -p "+shellQuote(path), "/")
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("mkdir %s 失败: %s", path, res.Stderr)
	}
	return nil
}

// Delete 删除文件
func (i *openSandboxInstance) Delete(ctx context.Context, paths ...string) error {
	if len(paths) == 0 {
		return nil
	}
	quoted := make([]string, len(paths))
	for idx, p := range paths {
		quoted[idx] = shellQuote(p)
	}
	res, err := i.RunCommand(ctx, "rm -rf "+strings.Join(quoted, " "))
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("删除失败: %s", res.Stderr)
	}
	return nil
}

// Destroy 销毁沙箱
func (i *openSandboxInstance) Destroy(ctx context.Context) error {
	return i.sbx.Kill(ctx)
}

func convertFileInfos(entries []opensandbox.FileInfo) []FileInfo {
	out := make([]FileInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, FileInfo{
			Path:       e.Path,
			IsDir:      isDirType(e.Type),
			Size:       e.Size,
			ModifiedAt: e.ModifiedAt,
		})
	}
	return out
}

// isDirType 兼容服务端可能的 "directory"/"dir" 取值
func isDirType(t string) bool {
	return t == "directory" || t == "dir"
}

// shellQuote shell 安全引号（单引号包裹，内部单引号转义）
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
