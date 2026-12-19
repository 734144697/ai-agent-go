package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/sandbox"
	"ai-agent-go/server/internal/service"
)

/*
 * browsertool.go：浏览器自动化（RPA）→ eino 内置工具（agent 级挂载，见 builtin.go）。
 *
 * 执行面在沙箱内：常驻 browserd.py（Playwright + Chromium，按会话多标签页），
 * Go 侧经 RunCommand 调 browserctl.py（base64 JSON 传参）与守护进程通信。
 * cookie 持久在沙箱 /workspace/.browser/profile（随工作区快照跨会话保留）。
 *
 * 准确性设计：browser_snapshot 给交互元素分配 ref（data-ai-ref 属性），
 * click/fill 用 ref 定位（不猜 CSS 选择器）；元素随页面刷新失效时守护进程
 * 返回明确错误 → 模型重新 snapshot 自纠（配合 toolrescue 中间件）。
 *
 * 凭据安全：密码只在 worker 工具调用栈内解密、base64 后经沙箱内命令行直传
 * 守护进程（用户独占沙箱）；工具参数只有 connectionId，结果只有页面状态——
 * 密码不经过 LLM 上下文、聊天事件与 Go 日志。
 */

// BrowserConnectionStore 系统连接面（service.SystemConnectionService 实现；
// 引用 service 类型与 ScheduledManager 同模式）
type BrowserConnectionStore interface {
	// ListForAgent 用户的连接清单（不含密码）
	ListForAgent(ctx context.Context, userID model.ID) ([]service.ConnectionBrief, error)
	// GetForAgent 取登录凭据（含明文密码；严禁日志/序列化外发）
	GetForAgent(ctx context.Context, userID, id model.ID) (*service.AgentConnection, error)
}

// browserDaemonStart 冷启动命令：清残留（daemon 挂过/chromium 锁）→ 后台拉起。
// 残留 daemon 用 pidfile 精确 kill（不能用 pkill -f browserd.py：正则会匹配到本命令
// 行尾部的启动路径，把执行中的 shell 自己杀掉）；chromium 兜底用 [x] 技巧防自匹配。
// 完整 fd 重定向 + setsid 防 execd 等待后台进程退出。
const browserDaemonStart = `kill $(cat /tmp/browserd.pid) 2>/dev/null; ` +
	`pkill -f "[m]s-playwright" 2>/dev/null; ` +
	`sleep 0.5; rm -f /workspace/.browser/profile/Singleton* 2>/dev/null; ` +
	`setsid nohup python3 /opt/browser/browserd.py >>/tmp/browserd.log 2>&1 </dev/null & echo started`

// browserDialer 沙箱内 browserd 的调用端（每个 DeepSession 一份，会话 ID 隔离标签页）
type browserDialer struct {
	ins      sandbox.Instance
	convID   string
	daemonUp bool // 本会话内已确认存活（连接层失败时重置重试）
}

// probe 健康探测（daemon 活着时开销 ~10ms）
func (d *browserDialer) probe(ctx context.Context, timeoutSec int) bool {
	cmd := fmt.Sprintf("python3 /opt/browser/browserctl.py health %s %d",
		base64.StdEncoding.EncodeToString([]byte("{}")), timeoutSec)
	res, err := d.ins.RunCommand(ctx, cmd)
	return err == nil && res.ExitCode == 0
}

// ensureDaemon 幂等确保守护进程存活（两任务同时冷启动：后者端口冲突视为已启动）
func (d *browserDialer) ensureDaemon(ctx context.Context) error {
	if d.daemonUp {
		return nil
	}
	if d.probe(ctx, 5) {
		d.daemonUp = true
		return nil
	}
	// 镜像自检：旧镜像/旧快照恢复的沙箱没有浏览器组件，直接给可定位的错误
	// （避免空跑 25 秒轮询才发现；这是切换沙箱镜像后旧快照未清理的典型症状）
	if res, err := d.ins.RunCommand(ctx, "test -f /opt/browser/browserctl.py && echo ok"); err == nil &&
		strings.TrimSpace(res.Stdout) != "ok" {
		return fmt.Errorf("沙箱内没有浏览器组件（/opt/browser 缺失）：当前沙箱可能由旧镜像的快照恢复。" +
			"请如实告知用户：需要管理员销毁该用户的沙箱并清理旧快照后重试（沙箱将从新镜像重建）")
	}
	if _, err := d.ins.RunCommand(ctx, browserDaemonStart); err != nil {
		return fmt.Errorf("启动浏览器服务失败: %w", err)
	}
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if d.probe(ctx, 3) {
			d.daemonUp = true
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("浏览器服务启动超时（可让用户稍后重试；详情见沙箱内 /tmp/browserd.log）")
}

// call 调守护进程动作：payload 自动带 session；ok=false 时把守护进程的
// 中文错误作为 error 返回（经 toolrescue 转文本给模型自纠）
func (d *browserDialer) call(ctx context.Context, action string, payload map[string]any) (map[string]any, error) {
	if err := d.ensureDaemon(ctx); err != nil {
		return nil, err
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["session"] = d.convID
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	cmd := fmt.Sprintf("python3 /opt/browser/browserctl.py %s %s 180",
		action, base64.StdEncoding.EncodeToString(raw))
	res, err := d.ins.RunCommand(ctx, cmd)
	if err != nil {
		d.daemonUp = false // 传输层失败：下次调用重新 ensure
		return nil, fmt.Errorf("浏览器命令执行失败: %w", err)
	}
	out := strings.TrimSpace(res.Stdout)
	if out == "" {
		d.daemonUp = false
		return nil, fmt.Errorf("浏览器服务无响应（exit=%d，stderr: %s）", res.ExitCode, firstLine(res.Stderr))
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		return nil, fmt.Errorf("浏览器服务返回异常: %s", browserTruncate(out, 200))
	}
	if ok, _ := m["ok"].(bool); !ok {
		msg, _ := m["error"].(string)
		if msg == "" {
			msg = "未知错误"
		}
		return m, fmt.Errorf("%s", msg)
	}
	return m, nil
}

// ----- 结果格式化（给模型看的紧凑文本） -----

// formatBrowserResult 守护进程 JSON → 模型友好文本（title/url + preview/text + 提示）
func formatBrowserResult(m map[string]any) string {
	var b strings.Builder
	if t, _ := m["title"].(string); t != "" {
		fmt.Fprintf(&b, "页面：%s\n", t)
	}
	if u, _ := m["url"].(string); u != "" {
		fmt.Fprintf(&b, "网址：%s\n", u)
	}
	// snapshot/find 的 text 是行数组，read 的 text 是整段字符串，两种都要接
	// （只断言 []any 会把 read 的字符串静默丢掉——曾致 read_page 返回空正文）
	for _, key := range []string{"preview", "text"} {
		switch v := m[key].(type) {
		case []any:
			for _, line := range v {
				fmt.Fprintf(&b, "%v\n", line)
			}
		case string:
			b.WriteString(strings.TrimRight(v, "\n"))
			b.WriteString("\n")
		}
	}
	if n, ok := m["count"]; ok {
		fmt.Fprintf(&b, "共匹配 %v 个元素\n", n)
	}
	if tr, _ := m["truncated"].(bool); tr {
		b.WriteString("（内容过长已截断；元素过多时可用 browser_find 按文本定位）\n")
	}
	if h, _ := m["hint"].(string); h != "" {
		fmt.Fprintf(&b, "提示：%s\n", h)
	}
	if p, _ := m["path"].(string); p != "" {
		fmt.Fprintf(&b, "截图已保存：%s（已作为文件卡片提供给用户查看）\n", p)
	}
	if f, ok := m["found"].(bool); ok && !f {
		b.WriteString("未等到目标（超时）。\n")
	}
	if s, _ := m["still_on_login"].(bool); s {
		b.WriteString("⚠️ 登录后仍停留在登录页：账号密码可能有误，或出现验证码/扫码。")
		b.WriteString("请 browser_snapshot 查看页面（有验证码就 browser_screenshot 截图向用户求助，用户回复验证码后用 browser_fill 填入）。\n")
	}
	return b.String()
}

func browserTruncate(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

// ----- 工具参数 -----

// flexString 宽容字符串：同时接受 JSON 字符串与裸数字。
// 雪花 ID 有 19 位，模型经常把它写成数字（"connection_id": 123...）——
// 严格 string 解析会失败并浪费重试轮次，这里统一收敛成字符串。
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) >= 2 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	*f = flexString(b) // 数字字面量
	return nil
}

type browserConnArgs struct {
	ConnectionID flexString `json:"connection_id" jsonschema:"系统连接 ID（从 browser_list_connections 获取）"`
}

type browserNavigateArgs struct {
	URL string `json:"url" jsonschema:"要打开的完整网址（必须以 http:// 或 https:// 开头）"`
}

type browserSnapshotArgs struct {
	MaxElements int `json:"max_elements,omitempty" jsonschema:"最多返回的元素数（默认 300，可减小省篇幅）"`
}

type browserClickArgs struct {
	Ref string `json:"ref" jsonschema:"要点击的元素 ref（browser_snapshot/browser_find 返回的 e数字）"`
}

type browserFillArgs struct {
	Ref        string     `json:"ref" jsonschema:"要填写的输入框 ref（browser_snapshot/browser_find 返回的 e数字）"`
	Text       flexString `json:"text" jsonschema:"要填入的文本内容"`
	PressEnter bool       `json:"press_enter,omitempty" jsonschema:"填完后按回车（搜索框场景常用）"`
}

type browserFillSecretArgs struct {
	ConnectionID flexString `json:"connection_id" jsonschema:"系统连接 ID（从 browser_list_connections 获取）"`
	Ref          string     `json:"ref" jsonschema:"目标输入框 ref（browser_snapshot 返回的 e数字）"`
	Field        string     `json:"field" jsonschema:"要填的凭据：username 账号 / password 密码"`
}

type browserReadArgs struct {
	MaxChars int `json:"max_chars,omitempty" jsonschema:"最多返回的字符数（默认 20000）"`
}

type browserFindArgs struct {
	Text string `json:"text" jsonschema:"要查找的元素可见文本（按钮文字、链接文字、placeholder 等）"`
}

type browserScreenshotArgs struct {
	Name     string `json:"name,omitempty" jsonschema:"截图文件名前缀（默认 page）"`
	FullPage bool   `json:"full_page,omitempty" jsonschema:"是否整页截图（长报表用，默认只截可视区域）"`
}

type browserWaitArgs struct {
	Text      string `json:"text,omitempty" jsonschema:"等待页面出现这段文本（不填=等待加载完成）"`
	TimeoutMs int    `json:"timeout_ms,omitempty" jsonschema:"超时毫秒数（默认 15000）"`
}

type browserScrollArgs struct {
	Direction string `json:"direction" jsonschema:"滚动方向：down 下 / up 上 / top 顶部 / bottom 底部"`
}

// browserFnTool 通用工具壳（12 个工具行为同构：解析参数 → 调 dialer/仓储 → 格式化）
type browserFnTool struct {
	dial *browserDialer
	info *schema.ToolInfo
	run  func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error)
}

func (t *browserFnTool) Info(context.Context) (*schema.ToolInfo, error) { return t.info, nil }

func (t *browserFnTool) InvokableRun(ctx context.Context, argsInJSON string, _ ...tool.Option) (string, error) {
	return t.run(ctx, t, argsInJSON)
}

// parseBrowserArgs 反序列化参数（空参数兼容）
func parseBrowserArgs[T any](argsInJSON string, name string) (T, error) {
	var zero T
	if argsInJSON != "" {
		var a T
		if err := json.Unmarshal([]byte(argsInJSON), &a); err != nil {
			return zero, fmt.Errorf("%s 入参解析失败: %w", name, err)
		}
		return a, nil
	}
	return zero, nil
}

// parseConnID 连接 ID 字符串 → 雪花 ID
func parseConnID(s string) (model.ID, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("connection_id 不正确（从 browser_list_connections 获取）")
	}
	return id, nil
}

// NewBrowserTools 构造浏览器工具集（沙箱或连接仓储未装配时返回 nil）
func NewBrowserTools(store BrowserConnectionStore, ins sandbox.Instance, userID, convID model.ID) []tool.BaseTool {
	if store == nil || ins == nil {
		return nil
	}
	dial := &browserDialer{ins: ins, convID: strconv.FormatInt(convID, 10)}

	mk := func(name, desc string, args any, run func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error)) tool.BaseTool {
		return &browserFnTool{
			dial: dial,
			info: &schema.ToolInfo{
				Name:        name,
				Desc:        desc,
				ParamsOneOf: schema.NewParamsOneOfByJSONSchema(jsonschema.Reflect(args)),
			},
			run: run,
		}
	}

	return []tool.BaseTool{
		mk("browser_list_connections",
			"列出用户已保存的系统连接（ID、名称、网址、账号、备注）。"+
				"要登录某个系统/网站取数据时先调用本工具，把 connection_id 用于 browser_login。"+
				"备注里常有登录窍门（如验证码说明）。用户要访问的系统不在清单里时，请引导用户到网页端「系统连接」页面添加。",
			struct{}{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				list, err := store.ListForAgent(ctx, userID)
				if err != nil {
					return "", err
				}
				if len(list) == 0 {
					return "用户还没有保存任何系统连接。请引导用户到网页端「系统连接」页面添加（网址 + 账号密码），之后就能用 browser_login 自动登录。", nil
				}
				var b strings.Builder
				for _, c := range list {
					fmt.Fprintf(&b, "ID=%d｜%s｜%s｜账号：%s", c.ID, c.Name, c.URL, c.Username)
					if c.Note != "" {
						fmt.Fprintf(&b, "｜备注：%s", c.Note)
					}
					b.WriteString("\n")
				}
				return b.String(), nil
			}),

		mk("browser_login",
			"用系统连接里保存的账号密码自动登录目标系统：打开登录页→识别账号/密码框→填入→点登录→返回登录后页面状态。"+
				"已登录过时 cookie 会自动生效，无需重复登录（返回的页面若直接是系统内容即已登录）。"+
				"若返回 still_on_login 提示：可能密码有误或出现验证码/扫码——browser_snapshot 查看，"+
				"验证码用 browser_screenshot 截图发给用户，等用户在聊天里回复验证码后用 browser_fill 填入并点击登录按钮。"+
				"复杂登录页（找不到账号框）时改用 browser_navigate 打开登录页 + browser_fill_secret 手动填凭据。",
			browserConnArgs{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				args, err := parseBrowserArgs[browserConnArgs](argsInJSON, "browser_login")
				if err != nil {
					return "", err
				}
				connID, err := parseConnID(string(args.ConnectionID))
				if err != nil {
					return "", err
				}
				conn, err := store.GetForAgent(ctx, userID, connID)
				if err != nil {
					return "", err
				}
				m, err := t.dial.call(ctx, "login", map[string]any{
					"url": conn.LoginURL, "username": conn.Username, "password": conn.Password,
				})
				if err != nil {
					return "", err
				}
				out := "已使用系统连接「" + conn.Name + "」执行自动登录：\n" + formatBrowserResult(m)
				if conn.Note != "" {
					out += "该连接备注：" + conn.Note + "\n"
				}
				return out, nil
			}),

		mk("browser_navigate",
			"在当前会话的浏览器标签页打开网址（仅 http/https）。返回页面标题与新页面的元素预览。",
			browserNavigateArgs{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				args, err := parseBrowserArgs[browserNavigateArgs](argsInJSON, "browser_navigate")
				if err != nil {
					return "", err
				}
				if strings.TrimSpace(args.URL) == "" {
					return "", fmt.Errorf("url 不能为空")
				}
				m, err := t.dial.call(ctx, "navigate", map[string]any{"url": args.URL})
				if err != nil {
					return "", err
				}
				return formatBrowserResult(m), nil
			}),

		mk("browser_snapshot",
			"获取当前页面的可交互元素清单（链接/按钮/输入框/下拉框/标题），每个元素带 [e数字] ref。"+
				"后续 click/fill 用 ref 精确定位。页面刷新或跳转后旧 ref 会失效（报错时重新 snapshot）。",
			browserSnapshotArgs{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				args, err := parseBrowserArgs[browserSnapshotArgs](argsInJSON, "browser_snapshot")
				if err != nil {
					return "", err
				}
				payload := map[string]any{}
				if args.MaxElements > 0 {
					payload["max_elements"] = args.MaxElements
				}
				m, err := t.dial.call(ctx, "snapshot", payload)
				if err != nil {
					return "", err
				}
				return formatBrowserResult(m), nil
			}),

		mk("browser_click",
			"点击页面元素（用 browser_snapshot/browser_find 返回的 ref）。点击后返回新页面状态与元素预览；"+
				"元素已失效时会报错，重新 snapshot 后再试。",
			browserClickArgs{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				args, err := parseBrowserArgs[browserClickArgs](argsInJSON, "browser_click")
				if err != nil {
					return "", err
				}
				if args.Ref == "" {
					return "", fmt.Errorf("ref 不能为空")
				}
				m, err := t.dial.call(ctx, "click", map[string]any{"ref": args.Ref})
				if err != nil {
					return "", err
				}
				return formatBrowserResult(m), nil
			}),

		mk("browser_fill",
			"向输入框填写文本（搜索词、验证码、日期等非敏感内容），可选拍回车提交。"+
				"填账号/密码请用 browser_fill_secret（凭据不经过对话）。",
			browserFillArgs{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				args, err := parseBrowserArgs[browserFillArgs](argsInJSON, "browser_fill")
				if err != nil {
					return "", err
				}
				if args.Ref == "" {
					return "", fmt.Errorf("ref 不能为空")
				}
				payload := map[string]any{"ref": args.Ref, "text": string(args.Text)}
				if args.PressEnter {
					payload["press_enter"] = true
				}
				m, err := t.dial.call(ctx, "fill", payload)
				if err != nil {
					return "", err
				}
				return "已填写。\n" + formatBrowserResult(m), nil
			}),

		mk("browser_fill_secret",
			"把系统连接里保存的账号或密码填入指定输入框（复杂登录页用：browser_navigate 打开登录页 → "+
				"browser_snapshot 拿 ref → 本工具填写 → browser_click 点登录）。凭据不经过对话内容。",
			browserFillSecretArgs{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				args, err := parseBrowserArgs[browserFillSecretArgs](argsInJSON, "browser_fill_secret")
				if err != nil {
					return "", err
				}
				connID, err := parseConnID(string(args.ConnectionID))
				if err != nil {
					return "", err
				}
				if args.Ref == "" {
					return "", fmt.Errorf("ref 不能为空")
				}
				if args.Field != "username" && args.Field != "password" {
					return "", fmt.Errorf("field 只支持 username / password")
				}
				conn, err := store.GetForAgent(ctx, userID, connID)
				if err != nil {
					return "", err
				}
				secret := conn.Username
				if args.Field == "password" {
					secret = conn.Password
				}
				m, err := t.dial.call(ctx, "fill", map[string]any{"ref": args.Ref, "text": secret})
				if err != nil {
					return "", err
				}
				fieldName := "账号"
				if args.Field == "password" {
					fieldName = "密码"
				}
				return "已把" + fieldName + "填入指定输入框。\n" + formatBrowserResult(m), nil
			}),

		mk("browser_read_page",
			"提取当前页面正文文本（去掉导航等噪音），用于读取报表/订单/公告等内容生成摘要或报告。"+
				"内容过长会截断，可先滚动（browser_scroll）分段读取。",
			browserReadArgs{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				args, err := parseBrowserArgs[browserReadArgs](argsInJSON, "browser_read_page")
				if err != nil {
					return "", err
				}
				payload := map[string]any{}
				if args.MaxChars > 0 {
					payload["max_chars"] = args.MaxChars
				}
				m, err := t.dial.call(ctx, "read", payload)
				if err != nil {
					return "", err
				}
				return formatBrowserResult(m), nil
			}),

		mk("browser_find",
			"按可见文本查找页面元素（按钮文字/链接文字/placeholder），返回匹配元素的 ref。"+
				"元素太多被截断时用它精确定位，找到后用 browser_click/browser_fill 操作。",
			browserFindArgs{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				args, err := parseBrowserArgs[browserFindArgs](argsInJSON, "browser_find")
				if err != nil {
					return "", err
				}
				if strings.TrimSpace(args.Text) == "" {
					return "", fmt.Errorf("text 不能为空")
				}
				m, err := t.dial.call(ctx, "find", map[string]any{"text": args.Text})
				if err != nil {
					return "", err
				}
				return formatBrowserResult(m), nil
			}),

		mk("browser_screenshot",
			"截取当前页面截图，保存为文件（自动出现在聊天的文件卡片里，用户可见）。"+
				"用途：向用户展示页面/登录结果；遇到验证码时截图求助（用户回复验证码后用 browser_fill 填入）。",
			browserScreenshotArgs{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				args, err := parseBrowserArgs[browserScreenshotArgs](argsInJSON, "browser_screenshot")
				if err != nil {
					return "", err
				}
				payload := map[string]any{}
				if args.Name != "" {
					payload["name"] = args.Name
				}
				if args.FullPage {
					payload["full_page"] = true
				}
				m, err := t.dial.call(ctx, "screenshot", payload)
				if err != nil {
					return "", err
				}
				return formatBrowserResult(m), nil
			}),

		mk("browser_wait",
			"等待页面出现某段文本或加载完成（跳转/加载慢的页面）。超时不报错，返回未找到的提示。",
			browserWaitArgs{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				args, err := parseBrowserArgs[browserWaitArgs](argsInJSON, "browser_wait")
				if err != nil {
					return "", err
				}
				payload := map[string]any{}
				if args.Text != "" {
					payload["text"] = args.Text
				}
				if args.TimeoutMs > 0 {
					payload["timeout_ms"] = args.TimeoutMs
				}
				m, err := t.dial.call(ctx, "wait", payload)
				if err != nil {
					return "", err
				}
				return formatBrowserResult(m), nil
			}),

		mk("browser_scroll",
			"滚动页面（长表格/长列表分段浏览：down/up 滚一屏，top/bottom 到顶/到底）。滚动后用 browser_read_page 读取新内容。",
			browserScrollArgs{},
			func(ctx context.Context, t *browserFnTool, argsInJSON string) (string, error) {
				args, err := parseBrowserArgs[browserScrollArgs](argsInJSON, "browser_scroll")
				if err != nil {
					return "", err
				}
				d := args.Direction
				if d == "" {
					d = "down"
				}
				m, err := t.dial.call(ctx, "scroll", map[string]any{"direction": d})
				if err != nil {
					return "", err
				}
				return formatBrowserResult(m), nil
			}),
	}
}
