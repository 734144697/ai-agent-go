package agent

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"
)

/*
 * web_search 工具测试：不访问真实 bing，用 httptest 假服务回放 bing 结果页
 * HTML（按 ensearch 参数区分国内版/国际版），验证解析、自适应补查、
 * 覆盖率排序、去重、零覆盖保护与错误面。
 */

// newBingTestServer 假 bing：/search 带 ensearch=1 返回国际版页面，否则国内版。
// 返回服务与两个计数器（各自市场的命中次数）
func newBingTestServer(t *testing.T, domesticHTML, ensearchHTML string) (*httptest.Server, *int, *int) {
	t.Helper()
	domHits, enHits := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("ensearch") == "1" {
			enHits++
			_, _ = w.Write([]byte(ensearchHTML))
			return
		}
		domHits++
		_, _ = w.Write([]byte(domesticHTML))
	}))
	return srv, &domHits, &enHits
}

// bingPage 构造极简 bing 结果页；条目为 [标题, URL, 摘要]
func bingPage(items ...[3]string) string {
	var b strings.Builder
	b.WriteString(`<html><body><ol id="b_results">`)
	for _, it := range items {
		fmt.Fprintf(&b, `<li class="b_algo"><h2><a href="%s">%s</a></h2><p>%s</p></li>`, it[1], it[0], it[2])
	}
	b.WriteString(`</ol></body></html>`)
	return b.String()
}

func mustRun(t *testing.T, ft tool.BaseTool, args string) string {
	t.Helper()
	it, ok := ft.(tool.InvokableTool)
	if !ok {
		t.Fatalf("web_search 不是 InvokableTool: %T", ft)
	}
	out, err := it.InvokableRun(t.Context(), args)
	if err != nil {
		t.Fatalf("InvokableRun 出错: %v", err)
	}
	return out
}

func mustErr(t *testing.T, ft tool.BaseTool, args string) error {
	t.Helper()
	it, ok := ft.(tool.InvokableTool)
	if !ok {
		t.Fatalf("web_search 不是 InvokableTool: %T", ft)
	}
	_, err := it.InvokableRun(t.Context(), args)
	if err == nil {
		t.Fatalf("期望报错，实际成功")
	}
	return err
}

func TestWebSearchToolRun(t *testing.T) {
	dom := bingPage(
		[3]string{"上海天气预报，上海7天天气预报", "https://www.weather.com.cn/w", "上海天气预报一周"},
		[3]string{"今日天气-上海市气象局", "https://sh.cma.gov.cn", "上海天气实况"},
	)
	srv, domHits, enHits := newBingTestServer(t, dom, bingPage())
	defer srv.Close()

	out := mustRun(t, NewWebSearchTool(srv.URL), `{"query":"上海天气"}`)
	if !strings.Contains(out, "【1】上海天气预报") || !strings.Contains(out, "网址：https://www.weather.com.cn/w") {
		t.Fatalf("结果缺少标题/网址:\n%s", out)
	}
	if !strings.Contains(out, "摘要：") {
		t.Fatalf("结果缺少摘要:\n%s", out)
	}
	if *domHits != 1 || *enHits != 0 {
		t.Fatalf("正常查询不应触发国际版补查（国内 %d 次/国际 %d 次）", *domHits, *enHits)
	}
}

func TestWebSearchToolEnsearchFallback(t *testing.T) {
	// 国内版降级场景：返回只含地名的实体页（覆盖率 2/3 < 0.75），
	// 应自动补查国际版并让主题结果排最前
	dom := bingPage(
		[3]string{"太原市（山西省辖地级市、省会）_百度百科", "https://baike.baidu.com/ty", "太原市，山西省省会"},
		[3]string{"Taiyuan - 太原市人民政府", "https://taiyuan.gov.cn", "太原市人民政府门户网站"},
	)
	en := bingPage(
		[3]string{"11·8太原高层建筑火灾事故_百度百科", "https://baike.baidu.com/fire", "太原市高层建筑发生火灾事故"},
		[3]string{"3·28太原建筑火灾事故_百度百科", "https://baike.baidu.com/fire2", "太原市建筑火灾"},
	)
	srv, _, enHits := newBingTestServer(t, dom, en)
	defer srv.Close()

	out := mustRun(t, NewWebSearchTool(srv.URL), `{"query":"太原市最近几年发生的火灾"}`)
	if *enHits != 1 {
		t.Fatalf("降级查询应触发国际版补查（实际 %d 次）", *enHits)
	}
	if !strings.HasPrefix(out, "【1】11·8太原") {
		t.Fatalf("火灾结果应排第一（实体页沉底）:\n%s", out)
	}
	if !strings.Contains(out, "https://baike.baidu.com/fire2") {
		t.Fatalf("国际版结果缺失:\n%s", out)
	}
}

func TestWebSearchToolCoverageRank(t *testing.T) {
	// 同一页面内混排：垃圾实体页在首位（覆盖率低），主题页在后——覆盖率优先
	dom := bingPage(
		[3]string{"太原市（山西省辖地级市、省会）_百度百科", "https://baike.baidu.com/ty", "太原市，山西省省会"},
		[3]string{"Taiyuan - 太原市人民政府", "https://taiyuan.gov.cn", "太原市政府"},
		[3]string{"11·8太原高层建筑火灾事故_百度百科", "https://baike.baidu.com/fire", "太原市高层建筑火灾事故"},
	)
	srv, _, enHits := newBingTestServer(t, dom, bingPage())
	defer srv.Close()

	out := mustRun(t, NewWebSearchTool(srv.URL), `{"query":"太原市最近几年发生的火灾"}`)
	if !strings.HasPrefix(out, "【1】11·8太原") {
		t.Fatalf("覆盖率优先排序失败:\n%s", out)
	}
	// 垃圾页排到了后面（覆盖率 2/3，未被零覆盖保护拦截）
	if !strings.Contains(out, "太原市（山西省辖地级市、省会）") {
		t.Fatalf("低覆盖结果应保留在尾部:\n%s", out)
	}
	// 页内已有全命中结果（maxCov=1.0 ≥ 0.75），无需国际版补查
	if *enHits != 0 {
		t.Fatalf("页内有好结果时不应触发国际版补查（实际 %d 次）", *enHits)
	}
}

func TestWebSearchToolPositionOrder(t *testing.T) {
	// 覆盖率相同时按 bing 页内位置（它自己的相关度排序）
	var items [][3]string
	for i := 0; i < 4; i++ {
		items = append(items, [3]string{
			fmt.Sprintf("标题%d", 4-i), // 页内第 i 位放"标题(4-i)"，验证按位置还原
			fmt.Sprintf("https://example.com/%d", i),
			"测试内容",
		})
	}
	srv, _, _ := newBingTestServer(t, bingPage(items...), bingPage())
	defer srv.Close()

	out := mustRun(t, NewWebSearchTool(srv.URL), `{"query":"测试"}`)
	idx := []int{
		strings.Index(out, "【1】标题4"),
		strings.Index(out, "【2】标题3"),
		strings.Index(out, "【3】标题2"),
		strings.Index(out, "【4】标题1"),
	}
	for _, i := range idx {
		if i < 0 {
			t.Fatalf("结果不全:\n%s", out)
		}
	}
	if !(idx[0] < idx[1] && idx[1] < idx[2] && idx[2] < idx[3]) {
		t.Fatalf("未按页内位置排序:\n%s", out)
	}
}

func TestWebSearchToolTitleDedup(t *testing.T) {
	// 同题不同 URL 的页面只保留一条（页内位置靠前的）
	dom := bingPage(
		[3]string{"上海天气预报，上海7天天气预报", "https://a.com/w", "上海天气"},
		[3]string{"上海天气预报，上海7天天气预报！", "https://b.com/w2", "上海天气"},
		[3]string{"今日天气-上海市气象局", "https://sh.cma.gov.cn", "上海天气"},
	)
	srv, _, _ := newBingTestServer(t, dom, bingPage())
	defer srv.Close()

	out := mustRun(t, NewWebSearchTool(srv.URL), `{"query":"上海天气"}`)
	if got := strings.Count(out, "网址："); got != 2 {
		t.Fatalf("同题去重后应为 2 条，实际 %d 条:\n%s", got, out)
	}
	if !strings.Contains(out, "https://a.com/w") || strings.Contains(out, "https://b.com/w2") {
		t.Fatalf("去重应保留靠前的条目:\n%s", out)
	}
}

func TestWebSearchToolIrrelevantGuard(t *testing.T) {
	// bing 反爬的"随机无关结果"模式：两个市场的结果都与查询零重合 → 重试提示
	junk := bingPage(
		[3]string{"电脑电池怎么设置上限", "https://a", "win10 电池"},
		[3]string{"什么是Z变换", "https://b", "拉普拉斯变换"},
	)
	srv, _, enHits := newBingTestServer(t, junk, junk)
	defer srv.Close()

	out := mustRun(t, NewWebSearchTool(srv.URL), `{"query":"北京落户政策"}`)
	if !strings.Contains(out, "完全不相关") || !strings.Contains(out, "重试") {
		t.Fatalf("零覆盖应返回重试提示:\n%s", out)
	}
	if *enHits != 1 {
		t.Fatalf("零覆盖前应先触发国际版补查（实际 %d 次）", *enHits)
	}
}

func TestWebSearchToolMaxResults(t *testing.T) {
	var items [][3]string
	for i := 0; i < 10; i++ {
		items = append(items, [3]string{
			fmt.Sprintf("标题%d", i), fmt.Sprintf("https://example.com/%d", i), "测试摘要",
		})
	}
	srv, _, _ := newBingTestServer(t, bingPage(items...), bingPage())
	defer srv.Close()

	// 每个断言用新实例（工具实例生命周期=一轮对话，受调用次数上限约束）
	if out := mustRun(t, NewWebSearchTool(srv.URL), `{"query":"测试","max_results":3}`); strings.Count(out, "网址：") != 3 {
		t.Fatalf("max_results=3 截断失败:\n%s", out)
	}
	if out := mustRun(t, NewWebSearchTool(srv.URL), `{"query":"测试","max_results":99}`); strings.Count(out, "网址：") != 10 {
		t.Fatalf("结果只有 10 条时不应凭空多出:\n%s", out)
	}
	if out := mustRun(t, NewWebSearchTool(srv.URL), `{"query":"测试"}`); strings.Count(out, "网址：") != 8 {
		t.Fatalf("默认应返回 8 条:\n%s", out)
	}
}

func TestWebSearchToolNoResults(t *testing.T) {
	srv, _, _ := newBingTestServer(t, bingPage(), bingPage())
	defer srv.Close()
	out := mustRun(t, NewWebSearchTool(srv.URL), `{"query":"不存在的东西"}`)
	if !strings.Contains(out, "没有搜到结果") {
		t.Fatalf("空结果提示不对: %s", out)
	}
}

func TestWebSearchToolCallLimit(t *testing.T) {
	// 每轮回复最多 2 次：第 3 次起返回"停止搜索"提示，不再打后端
	dom := bingPage([3]string{"上海天气预报", "https://www.weather.com.cn/w", "上海天气"})
	srv, domHits, _ := newBingTestServer(t, dom, bingPage())
	defer srv.Close()

	ft := NewWebSearchTool(srv.URL)
	for i := 1; i <= maxWebSearchCalls; i++ {
		out := mustRun(t, ft, `{"query":"上海天气"}`)
		if strings.Contains(out, "上限") {
			t.Fatalf("第 %d 次调用不应被限制", i)
		}
	}
	out := mustRun(t, ft, `{"query":"上海天气"}`)
	if !strings.Contains(out, "上限") || !strings.Contains(out, "不要") {
		t.Fatalf("超过上限应返回停止搜索提示:\n%s", out)
	}
	if *domHits != maxWebSearchCalls {
		t.Fatalf("后端应只被打 %d 次，实际 %d 次", maxWebSearchCalls, *domHits)
	}
	// 入参错误的调用不占预算（校验在计数之前）
	mustErr(t, ft, `{"query":"  "}`)
	mustErr(t, ft, `{bad json`)
}

func TestWebSearchToolErrors(t *testing.T) {
	ft := NewWebSearchTool("http://127.0.0.1:1") // 不可达地址
	mustErr(t, ft, `{"query":"x"}`)
	mustErr(t, ft, ``)
	mustErr(t, ft, `{"query":"  "}`)
	mustErr(t, ft, `{bad json`)

	// 非 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	mustErr(t, NewWebSearchTool(srv.URL), `{"query":"x"}`)
}

func TestParseBingHTML(t *testing.T) {
	// 标题带 <strong> 高亮、摘要里混入图标 span、实体字符、bing 跳转链
	raw := `<html><body><ol id="b_results">` +
		`<li class="b_algo"><h2><a href="https://www.bing.com/ck/a?ckparam=1&amp;u=a1aHR0cHM6Ly9leGFtcGxlLmNvbS9h">` +
		`11&#183;8<strong>太原</strong>火灾事故</a></h2>` +
		`<p><span class="algoSlug_icon">图标</span>太原市发生火灾</p></li>` +
		`<li class="b_algo"><h2><a href="https://example.com/b">普通链接</a></h2><p>摘要B</p></li>` +
		`</ol></body></html>`
	rs, err := parseBingHTML([]byte(raw))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(rs) != 2 {
		t.Fatalf("应解析出 2 条，实际 %d", len(rs))
	}
	if rs[0].Title != "11·8太原火灾事故" {
		t.Fatalf("标题解析不对: %q（<strong>/实体字符应被处理）", rs[0].Title)
	}
	if rs[0].URL != "https://example.com/a" {
		t.Fatalf("跳转链解码不对: %q", rs[0].URL)
	}
	if rs[0].Content != "太原市发生火灾" {
		t.Fatalf("摘要应剔除图标 span: %q", rs[0].Content)
	}
	if rs[0].Position != 1 || rs[1].Position != 2 {
		t.Fatalf("页内位置不对: %d %d", rs[0].Position, rs[1].Position)
	}
}

func TestDecodeBingLink(t *testing.T) {
	enc := base64.RawURLEncoding.EncodeToString([]byte("https://example.com/x?a=1"))
	got := decodeBingLink("https://www.bing.com/ck/a?!&&p=1&u=a1" + enc)
	if got != "https://example.com/x?a=1" {
		t.Fatalf("解码失败: %q", got)
	}
	// 非跳转链原样返回
	if got := decodeBingLink("https://example.com/direct"); got != "https://example.com/direct" {
		t.Fatalf("普通链接被误改: %q", got)
	}
	// u 参数无 a1 前缀 → 原样返回
	if got := decodeBingLink("https://www.bing.com/ck/a?u=abc"); got != "https://www.bing.com/ck/a?u=abc" {
		t.Fatalf("异常 u 参数应原样返回: %q", got)
	}
}

func TestQueryChunks(t *testing.T) {
	got := queryChunks("太原市最近几年发生的火灾")
	want := []string{"太原", "原市", "火灾"}
	if len(got) != len(want) {
		t.Fatalf("queryChunks = %v, 期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("queryChunks = %v, 期望 %v", got, want)
		}
	}
	// 空格分词 + ASCII 词
	got = queryChunks("Go 语言 cron 定时任务")
	for _, w := range []string{"go", "语言", "cron", "定时", "任务"} {
		if !chunkContains(got, w) {
			t.Fatalf("queryChunks 缺少 %q: %v", w, got)
		}
	}
}

func chunkContains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
