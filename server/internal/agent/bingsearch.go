package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
)

/*
 * bingsearch.go：cn.bing.com 网页搜索直连层（web_search 工具的执行面，
 * 替代原先的 SearXNG）。
 *
 * 为什么直连：cn.bing 会对部分查询做服务端降级（国内版降级敏感事故类、
 * 国际版降级政策民生类，返回只含地名的城市百科/政府页）。直连后可以在
 * 工具层做自适应补救：先查国内版，结果与查询词覆盖率过低时补一轮国际版
 *（ensearch=1），两个市场降级的话题互补（见 searchtool.go 的排序）。
 *
 * 部署友好：纯 Go（无 cgo、无 TLS 指纹库，实测 Go 默认指纹 cn.bing.com
 * 正常返回），Linux / Docker 直接跑；cookie 跨请求保持（进程内存），
 * 比每次全新会话更接近真实浏览器。
 */

const bingDefaultBaseURL = "https://cn.bing.com"

// 请求头按真实 Chrome 配置（UA + Accept + Accept-Language 足够，
// 实测 cn.bing.com 不校验更细的指纹）
const bingUA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// webResult 单条搜索结果（Position 是结果页内排名，1 起，用于排序）
type webResult struct {
	Title    string
	URL      string
	Content  string
	Domestic bool // true=国内版，false=国际版（ensearch）
	Position int
}

// bingShared 进程级共享客户端：连接池 + cookie 跨会话保持（worker 单例场景）
var bingShared = newBingClient(bingDefaultBaseURL)

// bingClient 直连客户端
type bingClient struct {
	base   string
	client *http.Client
}

func newBingClient(baseURL string) *bingClient {
	jar, _ := cookiejar.New(nil) // 无持久化需求，内存 jar 即可
	return &bingClient{
		base: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client: &http.Client{
			Timeout: 15 * time.Second,
			Jar:     jar,
		},
	}
}

// search 执行一次查询并解析结果页；ensearch=true 走国际版市场
func (c *bingClient) search(ctx context.Context, query string, ensearch bool) ([]webResult, error) {
	vals := url.Values{"q": {query}}
	if ensearch {
		vals.Set("ensearch", "1")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/search?"+vals.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("构造搜索请求失败: %w", err)
	}
	req.Header.Set("User-Agent", bingUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("搜索请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("读取搜索结果失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("搜索服务返回 %d：%s", resp.StatusCode, browserTruncate(string(body), 200))
	}
	results, err := parseBingHTML(body)
	if err != nil {
		return nil, err
	}
	for i := range results {
		results[i].Domestic = !ensearch
	}
	return results, nil
}

// parseBingHTML 解析 bing 结果页：
//
//	<ol id="b_results">
//	  <li class="b_algo">
//	    <h2><a href="...">标题（含 <strong> 高亮）</a></h2>
//	    <p>摘要…（内含 <span class="algoSlug_icon">图标</span> 要剔除）</p>
func parseBingHTML(body []byte) ([]webResult, error) {
	root, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("结果页解析失败: %w", err)
	}
	ol := findNode(root, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "ol" && attrOf(n, "id") == "b_results"
	})
	if ol == nil {
		// 无结果列表（空结果页/风控页），交给上层按零结果处理
		return nil, nil
	}
	var results []webResult
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "li" && hasClass(n, "b_algo") {
			if r, ok := parseBingItem(n); ok {
				r.Position = len(results) + 1
				results = append(results, r)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(ol)
	return results, nil
}

// parseBingItem 解析单条结果（选择器沿用上游 SearXNG bing 引擎的成熟经验）
func parseBingItem(li *html.Node) (webResult, bool) {
	h2 := findNode(li, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "h2"
	})
	if h2 == nil {
		return webResult{}, false
	}
	a := findNode(h2, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "a" && attrOf(n, "href") != ""
	})
	if a == nil {
		return webResult{}, false
	}
	title := strings.Join(strings.Fields(nodeText(a, "")), " ")
	href := decodeBingLink(attrOf(a, "href"))
	if title == "" || href == "" {
		return webResult{}, false
	}
	// 摘要 = li 内所有 <p> 的文本（剔除 bing 的图标 span），拼成一段
	var content strings.Builder
	var walkP func(n *html.Node)
	walkP = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "p" {
			content.WriteString(strings.Join(strings.Fields(nodeText(n, "algoSlug_icon")), " "))
			content.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkP(c)
		}
	}
	walkP(li)
	return webResult{Title: title, URL: href, Content: strings.TrimSpace(content.String())}, true
}

// decodeBingLink 解码 bing 跳转链：https://www.bing.com/ck/a?...&u=a1<base64url>，
// u 参数去掉 "a1" 前缀后是 base64url 编码的真实网址；非跳转链/解码失败原样返回
func decodeBingLink(href string) string {
	if !strings.Contains(href, "/ck/a?") {
		return href
	}
	u, err := url.Parse(href)
	if err != nil {
		return href
	}
	v := u.Query().Get("u")
	if !strings.HasPrefix(v, "a1") {
		return href
	}
	dec, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(v[2:], "="))
	if err != nil {
		return href
	}
	if s := string(dec); strings.HasPrefix(s, "http") {
		return s
	}
	return href
}

// ----- HTML 工具（golang.org/x/net/html 的薄封装） -----

// attrOf 取节点属性值
func attrOf(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attrOf(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

// findNode 深度优先查找第一个满足条件的节点
func findNode(n *html.Node, pred func(*html.Node) bool) *html.Node {
	if n == nil {
		return nil
	}
	if pred(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if r := findNode(c, pred); r != nil {
			return r
		}
	}
	return nil
}

// nodeText 拼接节点内全部文本（跳过指定 class 的元素，如 bing 的图标 span）
func nodeText(n *html.Node, skipClass string) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && skipClass != "" && hasClass(n, skipClass) {
			return
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}
