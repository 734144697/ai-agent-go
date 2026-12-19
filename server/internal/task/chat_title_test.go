package task

import (
	"testing"
	"time"
)

func TestSanitizeTitle(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"写一个爬虫脚本", "写一个爬虫脚本"},
		{"\"数据库优化方案\"", "数据库优化方案"},      // 剥掉成对引号
		{"《数据库优化方案》", "数据库优化方案"},        // 剥掉成对书名号
		{"《红楼梦》读后感", "《红楼梦》读后感"},        // 括号只包了一部分：视为内容保留
		{"《红楼梦》读后感\n第二行", "《红楼梦》读后感"},   // 取首行
		{"  Go 并发最佳实践。  ", "Go 并发最佳实践"}, // 去首尾空白与结尾标点
		{"「MCP 协议」解读", "「MCP 协议」解读"},    // 括号只包了一部分：视为内容保留
		{"\"\"嵌套《书名》\"\"", "嵌套《书名》"},    // 多层包裹递归剥掉
		{"", ""},
		{"   \n  ", ""},
		{"一二三四五六七八九十一二三四五六七八九十一二三四五", "一二三四五六七八九十一二三四五六七八九十一二三四"}, // 截 24 字
	}
	for _, c := range cases {
		if got := sanitizeTitle(c.in); got != c.want {
			t.Errorf("sanitizeTitle(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("你好世界", 3); got != "你好世" {
		t.Errorf("truncateRunes UTF-8 截断错误: %q", got)
	}
	if got := truncateRunes("abc", 5); got != "abc" {
		t.Errorf("短串应原样返回: %q", got)
	}
	if got := truncateRunes("任意", 0); got != "" {
		t.Errorf("n=0 应返回空串: %q", got)
	}
	// 中文字节安全：不能截在 UTF-8 多字节中间
	if got := truncateRunes("你好", 1); got != "你" {
		t.Errorf("单字符截断错误: %q", got)
	}
}

func TestWithTitle(t *testing.T) {
	ev := withTitle(map[string]any{"event": "done"}, "")
	if _, ok := ev["title"]; ok {
		t.Error("空标题不应写入 title 字段")
	}
	ev = withTitle(map[string]any{"event": "done"}, "新标题")
	if ev["title"] != "新标题" {
		t.Error("标题应写入 title 字段")
	}
}

func TestWaitTitleNil(t *testing.T) {
	if got := waitTitle(nil); got != "" {
		t.Errorf("nil 通道应返回空: %q", got)
	}
}

func TestWaitTitleValue(t *testing.T) {
	ch := make(chan string, 1)
	ch <- "标题"
	if got := waitTitle(ch); got != "标题" {
		t.Errorf("应取到通道值: %q", got)
	}
}

func TestIsTerminalEventName(t *testing.T) {
	for _, name := range []any{"done", "error", "cancelled"} {
		if !isTerminalEventName(name) {
			t.Errorf("%v 应为终态事件", name)
		}
	}
	for _, name := range []any{"delta", "thinking", "tool_start", "file", "", nil, 42} {
		if isTerminalEventName(name) {
			t.Errorf("%v 不应为终态事件", name)
		}
	}
}

// TestWaitTitleTimeout 汇合超时返回空（注入短超时，不真等 15s）
func TestWaitTitleTimeout(t *testing.T) {
	old := waitTitleTimeout
	waitTitleTimeout = 30 * time.Millisecond
	defer func() { waitTitleTimeout = old }()

	ch := make(chan string) // 永不写入
	start := time.Now()
	if got := waitTitle(ch); got != "" {
		t.Errorf("超时应返回空: %q", got)
	}
	if elapsed := time.Since(start); elapsed < 25*time.Millisecond {
		t.Errorf("应等待到超时: %v", elapsed)
	}
}
