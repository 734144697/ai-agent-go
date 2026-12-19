package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"
)

/*
 * searchtool.go：联网搜索 → eino 内置工具（agent 级挂载，见 builtin.go）。
 *
 * 执行面在 bingsearch.go：Go 直连 cn.bing.com（无 SearXNG/API key/费用）。
 * 本文件负责编排与结果治理：
 *   1. 先查国内版（与浏览器直搜一致）
 *   2. 结果与查询词覆盖率过低（国内版被服务端降级，返回只含地名的实体页）
 *      时自动补一轮国际版（ensearch=1，两个市场降级的话题互补）
 *   3. 覆盖率优先排序：降级产生的实体介绍页沉底；标题去重；零覆盖保护
 *
 * 分工：本工具只负责"找"（标题/网址/摘要）；要看网页全文，把网址交给
 * browser_navigate + browser_read_page（浏览器工具走沙箱，天然带登录态）。
 * 与 search_knowledge 的边界：公开互联网内容用本工具，用户私有资料用知识检索。
 */

// webSearchArgs web_search 入参。
// 注意：参数描述必须用 jsonschema_description tag（eino-contrib/jsonschema 的
// jsonschema tag 只认 key=value 格式，裸字符串会被静默丢弃——模型就看不到说明了）
type webSearchArgs struct {
	Query string `json:"query" jsonschema_description:"要搜索的内容：直接传用户的原话或完整问题，搜索引擎会自己分词，不要改写成关键词堆砌（如把'太原市最近几年发生的火灾'改成'太原市 火灾 数量 统计 近三年'是错误的）。结果与问题明显无关时，换个说法重试一次"`
	// MaxResults 最多返回条数（默认 8，上限 20：摘要列表过长会挤占上下文）
	MaxResults int `json:"max_results,omitempty" jsonschema_description:"最多返回条数（默认 8，一般不用填）"`
}

// NewWebSearchTool 构造 web_search 工具。baseURL 空 = 直连 cn.bing.com
// （生产用共享客户端：连接池 + cookie 跨请求保持）；非空用于测试注入假服务。
// 工具实例随每轮对话重建（BuiltinTools.Build 在 Stream 里调用），调用上限
// 因此是"每轮回复"粒度：新一轮用户消息后计数自动归零。
func NewWebSearchTool(baseURL string) tool.BaseTool {
	c := bingShared
	if strings.TrimSpace(baseURL) != "" {
		c = newBingClient(baseURL)
	}
	info := &schema.ToolInfo{
		Name: "web_search",
		Desc: fmt.Sprintf("联网搜索公开信息（新闻、资料、价格、技术文档等互联网内容），返回标题、网址与摘要。"+
			"每轮回复最多调用 %d 次，调用前想清楚要查什么、用完整问题一次查全，不要反复微调关键词重搜。"+
			"要看某条结果的网页全文时，把网址交给 browser_navigate 打开、browser_read_page 读取。"+
			"用户的私有资料/上传文档用 search_knowledge 检索，不要用本工具。", maxWebSearchCalls),
		ParamsOneOf: schema.NewParamsOneOfByJSONSchema(jsonschema.Reflect(webSearchArgs{})),
	}
	return &webSearchTool{client: c, info: info}
}

type webSearchTool struct {
	client *bingClient
	info   *schema.ToolInfo
	// calls 本轮对话已调用次数（原子：模型可能并行发多个工具调用）。
	// 模型有时会反复微调关键词搜索而不读结果——超过上限后返回"停止搜索"
	// 的明确提示，逼它基于已有结果作答
	calls atomic.Int32
}

func (t *webSearchTool) Info(context.Context) (*schema.ToolInfo, error) { return t.info, nil }

// maxWebSearchCalls 每轮回复（工具实例生命周期）的搜索次数上限
const maxWebSearchCalls = 2

// ensearchTrigger 国内版结果覆盖率低于该阈值视为被降级，补查国际版。
// 降级结果是只含地名的实体页（通常命中 2/3 的查询分块），正常结果几乎全命中，
// 0.75 能区分开；宽泛查询偶尔误触发只是多一次请求，结果会被排序合并无害
const ensearchTrigger = 0.75

// irrelevantGuard 全部结果覆盖率低于该阈值视为 bing 反爬的"随机无关结果"
// 模式（不是验证码页，而是返回别的问题的结果），直接明说让模型重试
const irrelevantGuard = 0.15

func (t *webSearchTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	args := webSearchArgs{}
	if argumentsInJSON != "" {
		if err := json.Unmarshal([]byte(argumentsInJSON), &args); err != nil {
			return "", fmt.Errorf("web_search 入参解析失败: %w", err)
		}
	}
	q := strings.TrimSpace(args.Query)
	if q == "" {
		return "", fmt.Errorf("web_search 的 query 不能为空")
	}
	// 次数上限（入参校验之后才计数：参数错误的调用不占预算）
	if n := t.calls.Add(1); n > maxWebSearchCalls {
		return fmt.Sprintf("已达到本轮搜索次数上限（%d 次）。不要再调用 web_search：请基于已获得的搜索结果直接回答用户；"+
			"信息确实不足就明确告诉用户缺少什么，不要编造。", maxWebSearchCalls), nil
	}
	max := args.MaxResults
	if max <= 0 {
		max = 8
	}
	if max > 20 {
		max = 20
	}

	// 第一轮：国内版（与浏览器直搜一致）
	results, err := t.client.search(ctx, q, false)
	if err != nil {
		return "", err
	}

	chunks := queryChunks(q)
	maxCov := maxCoverage(results, chunks)
	if len(results) == 0 || maxCov < ensearchTrigger {
		if en, enErr := t.client.search(ctx, q, true); enErr == nil {
			results = append(results, en...)
			maxCov = maxCoverage(results, chunks)
		}
	}
	if len(results) == 0 {
		return "没有搜到结果，可换个说法重试。", nil
	}
	if maxCov < irrelevantGuard {
		return "搜索结果与查询完全不相关（搜索服务可能被临时限流），请稍等后用同样的查询重试一次。", nil
	}

	// 排序：覆盖率优先（降级的实体页沉底），同覆盖率按页内位置
	//（bing 自己的相关度排序），国内版先于国际版（插入序天然如此）
	type rankedResult struct {
		r   webResult
		cov float64
	}
	list := make([]rankedResult, 0, len(results))
	for _, r := range results {
		list = append(list, rankedResult{
			r:   r,
			cov: coverage([]string{r.Title, r.Content}, chunks),
		})
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].cov != list[j].cov {
			return list[i].cov > list[j].cov
		}
		return list[i].r.Position < list[j].r.Position
	})

	// 两个市场会返回近似重复的页面（同题不同 URL），按归一化标题去重
	seen := map[string]bool{}
	var b strings.Builder
	n := 0
	for _, it := range list {
		if n >= max {
			break
		}
		r := it.r
		key := normalizeTitle(r.Title)
		if key != "" && seen[key] {
			continue
		}
		if key != "" {
			seen[key] = true
		}
		n++
		fmt.Fprintf(&b, "【%d】%s\n网址：%s\n", n, r.Title, r.URL)
		if c := strings.TrimSpace(r.Content); c != "" {
			fmt.Fprintf(&b, "摘要：%s\n", browserTruncate(c, 400))
		}
		b.WriteString("\n")
	}
	return b.String(), nil
}

func maxCoverage(results []webResult, chunks []string) float64 {
	m := 0.0
	for _, r := range results {
		if c := coverage([]string{r.Title, r.Content}, chunks); c > m {
			m = c
		}
	}
	return m
}

// coverageStopChars 查询分块的虚词字符：含这些字符的 2 字滑窗是纯噪音
// （"市最/年发/生的"之类），丢掉不影响同一查询内结果间的可比性
var coverageStopChars = map[rune]bool{
	'的': true, '了': true, '在': true, '是': true, '有': true, '和': true,
	'与': true, '及': true, '或': true, '最': true, '很': true, '几': true,
	'么': true, '怎': true, '什': true, '吗': true, '呢': true, '吧': true,
	'呀': true, '哦': true, '个': true, '发': true, '生': true, '年': true,
	'月': true, '日': true,
}

/*
 * queryChunks 把查询拆成用于"结果相关性"匹配的分块（只影响本地排序，
 * 不改动发往搜索引擎的查询）：空格/标点分词；CJK 连续段取 2 字滑窗并丢弃
 * 含虚词字符的窗口；ASCII 取 ≥2 字符的词。例："太原市最近几年发生的火灾"
 * → [太原 原市 火灾]，降级产生的"太原市百科/政府网"只命中前两块，
 * 覆盖率低即可与正常结果区分开。
 */
func queryChunks(q string) []string {
	var chunks []string
	seen := map[string]bool{}
	add := func(s string) {
		if len(s) >= 2 && !seen[s] {
			seen[s] = true
			chunks = append(chunks, s)
		}
	}
	var cjk []rune
	flushCJK := func() {
		for i := 0; i+2 <= len(cjk); i++ {
			if !coverageStopChars[cjk[i]] && !coverageStopChars[cjk[i+1]] {
				add(string(cjk[i : i+2]))
			}
		}
		cjk = cjk[:0]
	}
	var ascii strings.Builder
	flushASCII := func() {
		add(strings.ToLower(ascii.String()))
		ascii.Reset()
	}
	for _, r := range q {
		switch {
		case isHan(r):
			flushASCII()
			cjk = append(cjk, r)
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
			flushCJK()
			ascii.WriteRune(r)
		default:
			flushCJK()
			flushASCII()
		}
	}
	flushCJK()
	flushASCII()
	return chunks
}

// coverage 分块在文本中的命中率（0~1）；无分块时返回 1（无可比性，不降权）
func coverage(texts []string, chunks []string) float64 {
	if len(chunks) == 0 {
		return 1
	}
	hay := strings.ToLower(strings.Join(texts, " "))
	n := 0
	for _, c := range chunks {
		if strings.Contains(hay, c) {
			n++
		}
	}
	return float64(n) / float64(len(chunks))
}

// normalizeTitle 标题归一化（只留字母数字并小写、截前 24 字符），双市场去重键
func normalizeTitle(s string) string {
	var b []rune
	for _, r := range s {
		if isLetterOrDigit(r) {
			b = append(b, lowerRune(r))
		}
	}
	if len(b) > 24 {
		b = b[:24]
	}
	return string(b)
}

// isHan 简化判断：CJK 统一表意文字区
func isHan(r rune) bool {
	return r >= 0x4E00 && r <= 0x9FFF
}

func isLetterOrDigit(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
		(r >= 0x4E00 && r <= 0x9FFF)
}

func lowerRune(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + 32
	}
	return r
}
