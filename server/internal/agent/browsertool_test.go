package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/sandbox"
	"ai-agent-go/server/internal/service"
)

/*
 * 浏览器工具测试：工具清单/参数 schema、结果格式化，以及凭据安全回归——
 * 明文密码绝不出现在发出的命令行与工具结果里（只以 base64 载荷直达沙箱守护进程）。
 * 用假沙箱实例捕获命令，不依赖真实沙箱/浏览器。
 */

// fakeSandbox 假沙箱实例：记录全部命令，对 browserctl 调用回放固定 JSON
type fakeSandbox struct {
	commands []string
	response string // 所有 browserctl 调用的回放 stdout
}

func (f *fakeSandbox) ID() string { return "fake" }

func (f *fakeSandbox) RunCommand(_ context.Context, command string) (*sandbox.CommandResult, error) {
	f.commands = append(f.commands, command)
	out := f.response
	if out == "" {
		out = `{"ok":true,"url":"https://example.com/home","title":"首页","epoch":1}`
	}
	return &sandbox.CommandResult{Stdout: out + "\n", ExitCode: 0}, nil
}

func (f *fakeSandbox) RunCommandStream(_ context.Context, _ string, s *sandbox.CommandStream) error {
	return s.OnResult(sandbox.CommandResult{}, nil)
}

func (f *fakeSandbox) Upload(context.Context, string, io.Reader) error             { return nil }
func (f *fakeSandbox) Download(context.Context, string) (io.ReadCloser, error)     { return nil, nil }
func (f *fakeSandbox) ListDir(context.Context, string) ([]sandbox.FileInfo, error) { return nil, nil }
func (f *fakeSandbox) ListDirRecursive(context.Context, string) ([]sandbox.FileInfo, error) {
	return nil, nil
}
func (f *fakeSandbox) Stat(context.Context, string) (*sandbox.FileInfo, error) { return nil, nil }
func (f *fakeSandbox) MkdirAll(context.Context, string) error                  { return nil }
func (f *fakeSandbox) Delete(context.Context, ...string) error                 { return nil }
func (f *fakeSandbox) Destroy(context.Context) error                           { return nil }

// fakeConnStore 假系统连接仓储
type fakeConnStore struct{}

func (fakeConnStore) ListForAgent(context.Context, model.ID) ([]service.ConnectionBrief, error) {
	return []service.ConnectionBrief{{ID: 7, Name: "测试系统", URL: "https://t.example.com", Username: "tester@example.com", Note: "验证码是1234"}}, nil
}

func (fakeConnStore) GetForAgent(_ context.Context, _, _ model.ID) (*service.AgentConnection, error) {
	return &service.AgentConnection{
		Name: "测试系统", LoginURL: "https://t.example.com/login",
		Username: "tester@example.com", Password: "p@ss 'w\"ord 中文密码", Note: "",
	}, nil
}

func TestNewBrowserTools(t *testing.T) {
	if NewBrowserTools(nil, &fakeSandbox{}, 1, 2) != nil {
		t.Error("store 为 nil 应返回 nil")
	}
	if NewBrowserTools(fakeConnStore{}, nil, 1, 2) != nil {
		t.Error("沙箱为 nil 应返回 nil")
	}
	tools := NewBrowserTools(fakeConnStore{}, &fakeSandbox{}, 1, 2)
	if len(tools) != 12 {
		t.Fatalf("应有 12 个浏览器工具，得到 %d", len(tools))
	}
	ctx := context.Background()
	for _, tl := range tools {
		info, err := tl.Info(ctx)
		if err != nil {
			t.Fatalf("Info(%s): %v", info.Name, err)
		}
		if !strings.HasPrefix(info.Name, "browser_") {
			t.Errorf("工具名应带 browser_ 前缀: %s", info.Name)
		}
	}
}

// TestBrowserLoginSecretSafety 安全回归：明文密码不进命令行、不进工具结果
func TestBrowserLoginSecretSafety(t *testing.T) {
	const password = `p@ss 'w"ord 中文密码`
	ins := &fakeSandbox{}
	var login tool.InvokableTool
	ctx := context.Background()
	for _, tl := range NewBrowserTools(fakeConnStore{}, ins, 1, 42) {
		if it, ok := tl.(tool.InvokableTool); ok {
			info, _ := it.Info(ctx)
			if info.Name == "browser_login" {
				login = it
			}
		}
	}
	if login == nil {
		t.Fatal("找不到 browser_login 工具")
	}
	result, err := login.InvokableRun(ctx, `{"connection_id":"7"}`)
	if err != nil {
		t.Fatalf("browser_login 执行失败: %v", err)
	}
	if strings.Contains(result, password) {
		t.Errorf("工具结果泄漏明文密码:\n%s", result)
	}
	if strings.Contains(result, "tester@example.com") {
		t.Errorf("工具结果不应回显账号:\n%s", result)
	}
	for _, cmd := range ins.commands {
		if strings.Contains(cmd, password) {
			t.Errorf("命令行出现明文密码: %s", cmd)
		}
		if strings.Contains(cmd, "tester@example.com") && strings.Contains(cmd, " login ") {
			t.Errorf("login 命令行出现明文账号: %s", cmd)
		}
	}
	// 命令应包含 base64 载荷（密码经编码传输）
	found := false
	for _, cmd := range ins.commands {
		if strings.Contains(cmd, "browserctl.py login ") {
			found = true
			parts := strings.Fields(cmd)
			// parts: python3 /opt/browser/browserctl.py login <b64> 180
			if len(parts) < 5 {
				t.Fatalf("login 命令参数异常: %s", cmd)
			}
			raw, err := base64.StdEncoding.DecodeString(parts[3])
			if err != nil {
				t.Fatalf("login 载荷不是合法 base64: %v", err)
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatalf("login 载荷不是合法 JSON: %v", err)
			}
			if payload["password"] != password {
				t.Errorf("base64 载荷内密码不完整（转义问题）: %v", payload["password"])
			}
			if payload["session"] != "42" {
				t.Errorf("载荷应带会话 ID: %v", payload["session"])
			}
		}
	}
	if !found {
		t.Errorf("未发出 login 命令，实际命令: %v", ins.commands)
	}
}

func TestParseConnID(t *testing.T) {
	if id, err := parseConnID(" 123 "); err != nil || id != 123 {
		t.Errorf("parseConnID(123) = %d, %v", id, err)
	}
	for _, bad := range []string{"", "abc", "-1", "0"} {
		if _, err := parseConnID(bad); err == nil {
			t.Errorf("parseConnID(%q) 应报错", bad)
		}
	}
}

// TestFlexString 宽容解析：模型常把长 ID 写成裸数字，严格 string 会解析失败浪费重试
func TestFlexString(t *testing.T) {
	var a browserConnArgs
	if err := json.Unmarshal([]byte(`{"connection_id": 2121968413804359680}`), &a); err != nil {
		t.Fatalf("裸数字 ID 应解析成功: %v", err)
	}
	if a.ConnectionID != "2121968413804359680" {
		t.Errorf("解析结果不对: %q", a.ConnectionID)
	}
	if err := json.Unmarshal([]byte(`{"connection_id": "2121968413804359680"}`), &a); err != nil || a.ConnectionID != "2121968413804359680" {
		t.Errorf("字符串 ID 应解析成功: %v %q", err, a.ConnectionID)
	}
	var b browserConnArgs
	if err := json.Unmarshal([]byte(`{}`), &b); err != nil || b.ConnectionID != "" {
		t.Errorf("缺省应解析成功: %v", err)
	}
}

func TestFormatBrowserResult(t *testing.T) {
	m := map[string]any{
		"title": "报表系统", "url": "https://x.example.com/report",
		"preview":        []any{"[e1] button  查询", "[e2] input(text) 日期"},
		"truncated":      true,
		"hint":           "内容过长",
		"path":           "/workspace/outputs/browser-page-1.png",
		"still_on_login": true,
	}
	out := formatBrowserResult(m)
	for _, want := range []string{"报表系统", "https://x.example.com/report", "[e1] button  查询", "截图已保存", "登录后仍停留"} {
		if !strings.Contains(out, want) {
			t.Errorf("格式化结果缺少 %q:\n%s", want, out)
		}
	}
	if formatBrowserResult(map[string]any{}) != "" {
		t.Error("空结果应格式化为空串")
	}
	// read 的 text 是整段字符串（非行数组），必须原样输出——曾因只断言 []any 被静默丢弃
	out = formatBrowserResult(map[string]any{
		"title": "报表", "url": "https://x/r",
		"text": "产品线\t销售额\n智能终端\t1,286.5",
	})
	for _, want := range []string{"产品线", "智能终端", "1,286.5"} {
		if !strings.Contains(out, want) {
			t.Errorf("read 正文被丢弃，缺少 %q:\n%s", want, out)
		}
	}
}

func TestBrowserDaemonStartCommand(t *testing.T) {
	// 冷启动命令：完整 fd 重定向防 execd 挂起
	for _, want := range []string{"kill $(cat /tmp/browserd.pid)", `pkill -f "[m]s-playwright"`, "setsid nohup", "</dev/null", "&"} {
		if !strings.Contains(browserDaemonStart, want) {
			t.Errorf("冷启动命令缺少 %q: %s", want, browserDaemonStart)
		}
	}
	// 关键不变式：任何 pkill 的正则模式不得匹配命令自身（否则执行 shell 自杀，
	// 后续启动语句不会执行——曾因 [b]rowserd.py 匹配尾部启动路径真实踩坑）
	for _, m := range regexp.MustCompile(`pkill -f "([^"]+)"`).FindAllStringSubmatch(browserDaemonStart, -1) {
		pat := m[1]
		if re, err := regexp.Compile(pat); err == nil && re.MatchString(browserDaemonStart) {
			t.Errorf("pkill 模式 %q 匹配到命令自身（自杀）：\n%s", pat, browserDaemonStart)
		}
	}
}

// TestBuiltinBuildBrowser 注册表接线：启用 browser_rpa + 依赖齐备时产出工具，缺依赖跳过
func TestBuiltinBuildBrowser(t *testing.T) {
	b := &BuiltinTools{Connections: fakeConnStore{}}
	if got := b.Build([]string{BuiltinToolBrowser}, 1, 2, nil, &fakeSandbox{}, 42, nil); len(got) != 12 {
		t.Errorf("Build 应产出 12 个浏览器工具，得到 %d", len(got))
	}
	if got := b.Build([]string{BuiltinToolBrowser}, 1, 2, nil, nil, 42, nil); len(got) != 0 {
		t.Errorf("沙箱为 nil 时应跳过浏览器工具，得到 %d", len(got))
	}
	// 未装配 ScheduledManager 时（worker 不会出现，防御性验证）：只剩浏览器工具
	if got := b.Build(BuiltinToolNames, 1, 2, nil, &fakeSandbox{}, 42, nil); len(got) != 12 {
		t.Errorf("未装配定时任务依赖时应只有浏览器工具，得到 %d", len(got))
	}
}
