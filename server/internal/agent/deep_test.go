package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/service"
)

func TestMatchGlob(t *testing.T) {
	cases := []struct {
		pattern, name string
		want          bool
	}{
		{"**/*.go", "main.go", true},
		{"**/*.go", "cmd/api/main.go", true},
		{"**/*.go", "a/b/c/x.go", true},
		{"**/*.go", "cmd/api/main.go.bak", false},
		{"src/**/*.go", "src/main.go", true},
		{"src/**/*.go", "src/a/b/main.go", true},
		{"src/**/*.go", "lib/main.go", false},
		{"*.md", "README.md", true},
		{"*.md", "doc/README.md", false},
		{"a?c.txt", "abc.txt", true},
		{"a?c.txt", "abbc.txt", false},
	}
	for _, c := range cases {
		if got := matchGlob(c.pattern, c.name); got != c.want {
			t.Errorf("matchGlob(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

func TestApplyLineWindow(t *testing.T) {
	content := "l1\nl2\nl3\nl4\nl5"
	cases := []struct {
		offset, limit int
		want          string
	}{
		{0, 0, "l1\nl2\nl3\nl4\nl5"}, // 全量
		{1, 2, "l1\nl2"},             // 头两行
		{2, 2, "l2\nl3"},             // 中间
		{4, 0, "l4\nl5"},             // 到结尾
		{9, 0, ""},                   // 越界
	}
	for _, c := range cases {
		if got := applyLineWindow(content, c.offset, c.limit); got != c.want {
			t.Errorf("applyLineWindow(offset=%d, limit=%d) = %q, want %q", c.offset, c.limit, got, c.want)
		}
	}
}

func TestParseGrepOutput(t *testing.T) {
	out := "a.go\x001\x00hello\nb/c.go\x0012\x00world: colon\n"
	matches := parseGrepOutput(out)
	if len(matches) != 2 {
		t.Fatalf("expect 2 matches, got %d", len(matches))
	}
	if matches[0].Path != "a.go" || matches[0].Line != 1 || matches[0].Content != "hello" {
		t.Errorf("match[0] = %+v", matches[0])
	}
	if matches[1].Path != "b/c.go" || matches[1].Line != 12 || matches[1].Content != "world: colon" {
		t.Errorf("match[1] = %+v", matches[1])
	}
	if parseGrepOutput("") != nil {
		t.Errorf("empty input should return nil")
	}
}

func TestParseAgentModelConfig(t *testing.T) {
	cfg := service.ParseAgentModelConfig(model.JSONB(
		`{"providerId":"123","temperature":0.7,"compression":{"enabled":true,"triggerTokens":50000}}`))
	if cfg.ProviderID != "123" || cfg.Temperature != 0.7 {
		t.Errorf("basic fields = %+v", cfg)
	}
	if cfg.Compression == nil || !cfg.Compression.Enabled || cfg.Compression.TriggerTokens != 50000 {
		t.Errorf("compression = %+v", cfg.Compression)
	}
	// 空串与非法输入
	if zero := service.ParseAgentModelConfig(""); zero.ProviderID != "" || zero.Compression != nil {
		t.Errorf("empty config should be zero value")
	}
	if bad := service.ParseAgentModelConfig("not-json"); bad.ProviderID != "" {
		t.Errorf("invalid json should be zero value")
	}
}

func TestParseMcpToolWhitelist(t *testing.T) {
	wl := service.ParseMcpToolWhitelist(model.JSONB(`{"tools":["a","b"]}`))
	if !wl["a"] || !wl["b"] || len(wl) != 2 {
		t.Errorf("whitelist = %+v", wl)
	}
	if empty := service.ParseMcpToolWhitelist(""); len(empty) != 0 {
		t.Errorf("empty config should be empty map")
	}
}

// 路径归一：模型可能给 Windows 风格路径（eino 工具规范要求"绝对路径"，
// 弱模型常幻觉成 Windows 格式），必须锚定回工作区
func TestSandboxPath(t *testing.T) {
	const ws = "/workspace"
	cases := []struct{ in, want string }{
		// Windows 路径幻觉：剥盘符、反斜杠转斜杠、锚定工作区
		{`C:\Users\user\Desktop\make_word.py`, "/workspace/Users/user/Desktop/make_word.py"},
		{`d:\x\y.py`, "/workspace/x/y.py"},
		{`scripts\run.py`, "/workspace/scripts/run.py"},
		// 相对路径锚定工作区（与 execute 的 cwd 一致）
		{"a/b.txt", "/workspace/a/b.txt"},
		{"", ws},
		// 工作区内绝对路径原样；读类允许读系统文件（execute 之外的环境探查）
		{"/workspace/report.docx", "/workspace/report.docx"},
		{"/etc/os-release", "/etc/os-release"},
		// 冗余分隔符收敛
		{"/workspace//a//b.txt", "/workspace/a/b.txt"},
	}
	for _, c := range cases {
		if got := sandboxPath(c.in, ws); got != c.want {
			t.Errorf("sandboxPath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// 写类路径约束：超出工作区的路径重定位进工作区（不报错——报错会被当成
// 工具失败打断 agent；重定位保证文件可被产物回收）
func TestEnsureWorkspace(t *testing.T) {
	const ws = "/workspace"
	cases := []struct{ in, want string }{
		// Windows 幻觉路径归一后落在工作区内
		{`C:\Users\user\Desktop\make_word.py`, "/workspace/Users/user/Desktop/make_word.py"},
		// 相对路径 → 工作区
		{"a.txt", "/workspace/a.txt"},
		// 工作区内原样
		{"/workspace/report.docx", "/workspace/report.docx"},
		// 工作区外的 Unix 绝对路径 → 剥前导 / 重定位（保留目录结构防同名冲突）
		{"/etc/passwd", "/workspace/etc/passwd"},
		{"/tmp/x.txt", "/workspace/tmp/x.txt"},
	}
	for _, c := range cases {
		if got := ensureWorkspace(c.in, ws); got != c.want {
			t.Errorf("ensureWorkspace(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// 工具失败兜底：取消/超时类错误要透传（保留终止语义），其他错误转文本
func TestIsFatalToolErr(t *testing.T) {
	if !isFatalToolErr(context.Canceled) {
		t.Error("context.Canceled should be fatal")
	}
	if !isFatalToolErr(context.DeadlineExceeded) {
		t.Error("context.DeadlineExceeded should be fatal")
	}
	if isFatalToolErr(errors.New("路径不存在")) {
		t.Error("普通工具错误不应是 fatal")
	}
	// 包装过的取消错误也要能识别（eino 层会包一层）
	if !isFatalToolErr(fmt.Errorf("wrapped: %w", context.Canceled)) {
		t.Error("包装的 context.Canceled 应识别为 fatal")
	}
}
