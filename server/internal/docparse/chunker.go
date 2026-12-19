package docparse

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"

	"ai-agent-go/server/internal/aiclient"
)

/*
 * chunker：切片规则决策（AI）+ 确定性切片执行。
 *
 * "切片规则 AI 确定"的实现方式：
 *   1. 由解析结果生成"文档画像"（页数/标题数/表格数/图片数/平均块长）；
 *   2. mode=auto 时用 chat 模型做一次决策（返回 method/targetTokens/overlap），
 *      结果钳制到安全区间（模型输出不可信，边界必须服务端定）；
 *   3. 切片执行本身是确定性的（heading/paragraph/fixed + 表格行窗口 + 图片独立片）。
 */

// Rules 生效的切片规则（AI 决策结果或手动配置）
type Rules struct {
	Method       string `json:"method"`       // heading | paragraph | fixed
	TargetTokens int    `json:"targetTokens"` // 目标 token 数
	Overlap      int    `json:"overlap"`      // 重叠 token 数（表格不重叠）
	DecidedBy    string `json:"decidedBy"`    // ai | manual | default
}

// 安全边界
const (
	minTargetTokens = 128
	maxTargetTokens = 2048
	maxOverlap      = 256
	maxTableTokens  = 2048 // 表格块切片上限（超出走行窗口）
)

// DecideRules AI 决策切片规则。chat 为 nil 或决策失败时回退默认规则（流水线不中断）。
func DecideRules(ctx context.Context, chat *aiclient.Client, st DocStats, manualMode bool, manual Rules) Rules {
	if manualMode {
		r := clampRules(manual)
		r.DecidedBy = "manual"
		return r
	}
	def := Rules{Method: "paragraph", TargetTokens: 512, Overlap: 64, DecidedBy: "default"}
	if chat == nil {
		return def
	}
	// 表格/图片占比高 → 按块切（不按字数硬切）
	if st.TableBlocks*3 > st.TextBlocks && st.TableBlocks > 0 {
		def = Rules{Method: "paragraph", TargetTokens: 1024, Overlap: 0, DecidedBy: "default"}
	}
	ctx2, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	profile := fmt.Sprintf(
		"文档画像：页数%d、文本块%d（标题行%d）、表格块%d、图片块%d、总字符%d、平均文本块字符%d",
		st.Pages, st.TextBlocks, st.HeadingLines, st.TableBlocks, st.ImageBlocks, st.TextChars,
		func() int {
			if st.TextBlocks == 0 {
				return 0
			}
			return st.TextChars / st.TextBlocks
		}())
	var out struct {
		Method       string `json:"method"`
		TargetTokens int    `json:"targetTokens"`
		Overlap      int    `json:"overlap"`
	}
	prompt := profile + `
请为该文档选择切片规则，输出 JSON：{"method":"heading|paragraph|fixed","targetTokens":数字,"overlap":数字}。
原则：有清晰标题结构选 heading；普通文档选 paragraph；纯流水文本选 fixed。
targetTokens 建议 256~1024（长上下文文档可 1024~1536）；overlap 建议 0~128（表格多则 0）。`
	if err := chat.ChatJSON(ctx2, "你是文档切片策略助手", prompt, &out); err != nil {
		return def
	}
	r := clampRules(Rules{
		Method:       out.Method,
		TargetTokens: out.TargetTokens,
		Overlap:      out.Overlap,
	})
	if r.Method == "" {
		r.Method = def.Method
	}
	r.DecidedBy = "ai"
	return r
}

// clampRules 规则钳制到安全区间
func clampRules(r Rules) Rules {
	switch r.Method {
	case "heading", "paragraph", "fixed":
	default:
		r.Method = "paragraph"
	}
	if r.TargetTokens < minTargetTokens {
		r.TargetTokens = minTargetTokens
	}
	if r.TargetTokens > maxTargetTokens {
		r.TargetTokens = maxTargetTokens
	}
	if r.Overlap < 0 {
		r.Overlap = 0
	}
	if r.Overlap > maxOverlap || r.Overlap >= r.TargetTokens/2 {
		r.Overlap = r.TargetTokens / 4
	}
	return r
}

// Chunk 切片结果（image 内容为占位，流水线阶段回填 VLM 描述）
type Chunk struct {
	Type      string // text | table | image
	Content   string
	Page      int
	Image     []byte
	ImageMime string
	ImageExt  string
}

// TokenEstimate 估算 token 数（CJK 约 1 字 1 token，非 CJK 约 4 字符 1 token）
func TokenEstimate(s string) int {
	cjk, other := 0, 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || (r >= 0x3000 && r <= 0x30FF) || (r >= 0xFF00 && r <= 0xFFEF) {
			cjk++
		} else if r > ' ' {
			other++
		}
	}
	return cjk + other/4
}

// ChunkBlocks 按规则切片。步骤：
//  1. 跨页表格合并（列签名相同的相邻表格块）
//  2. 图片块 → 独立切片
//  3. 文本块按 method 切（heading 按标题分组，段落累积，fixed 硬窗口）
//  4. 表格块超限走行窗口（带表头）
func ChunkBlocks(blocks []Block, rules Rules) []Chunk {
	blocks = MergeConsecutiveTables(blocks)
	var out []Chunk

	// 文本序列（按文档顺序累积；遇到表格/图片块时 flush）
	var textParts []string
	flushText := func() {
		if len(textParts) == 0 {
			return
		}
		joined := strings.Join(textParts, "\n\n")
		textParts = nil
		out = append(out, splitText(joined, rules)...)
	}

	for _, b := range blocks {
		switch b.Type {
		case BlockImage:
			flushText()
			// 图片块：Content 由流水线预填（VLM 描述/占位），Image 携带原件字节
			out = append(out, Chunk{Type: "image", Content: b.Content, Page: b.Page, Image: b.Image, ImageMime: b.ImageMime, ImageExt: b.ImageExt})
		case BlockTable:
			flushText()
			out = append(out, splitTable(b)...)
		case BlockText:
			textParts = append(textParts, b.Content)
			if TokenEstimate(strings.Join(textParts, "\n\n")) > rules.TargetTokens*3 {
				flushText() // 防止超长文档在内存中累积过大
			}
		}
	}
	flushText()
	return out
}

// splitText 文本切片（三种方法）
func splitText(text string, rules Rules) []Chunk {
	switch rules.Method {
	case "heading":
		return splitByHeading(text, rules)
	case "fixed":
		return splitByWindow([]string{text}, rules)
	default: // paragraph
		return splitByParagraphs(strings.Split(text, "\n\n"), rules)
	}
}

// splitByHeading 按标题分组：标题行作为组头；组内容超过目标 token 再按段落细分
func splitByHeading(text string, rules Rules) []Chunk {
	lines := strings.Split(text, "\n")
	type section struct {
		header string
		body   []string
	}
	var sections []section
	var cur *section
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if isMarkdownHeading(trimmed) {
			sections = append(sections, section{header: trimmed})
			cur = &sections[len(sections)-1]
			continue
		}
		if trimmed == "" {
			continue
		}
		if cur == nil {
			sections = append(sections, section{})
			cur = &sections[len(sections)-1]
		}
		cur.body = append(cur.body, trimmed)
	}
	var out []Chunk
	for _, sec := range sections {
		parts := make([]string, 0, len(sec.body)+1)
		if sec.header != "" {
			parts = append(parts, sec.header)
		}
		parts = append(parts, sec.body...)
		content := strings.TrimSpace(strings.Join(parts, "\n"))
		if TokenEstimate(content) <= maxTargetTokens {
			if content != "" {
				out = append(out, Chunk{Type: "text", Content: content})
			}
			continue
		}
		// 超长章节：按段落细分（标题随每片重复，保持上下文）
		sub := splitByParagraphs(parts, rules)
		if len(sub) > 0 && sec.header != "" {
			for i := range sub {
				if !strings.HasPrefix(sub[i].Content, "#") {
					sub[i].Content = sec.header + "\n" + sub[i].Content
				}
			}
		}
		out = append(out, sub...)
	}
	return out
}

func isMarkdownHeading(line string) bool {
	if !strings.HasPrefix(line, "#") {
		return false
	}
	i := 0
	for i < len(line) && line[i] == '#' {
		i++
	}
	return i <= 6 && (i == len(line) || line[i] == ' ')
}

// splitByParagraphs 段落累积到目标 token（带 overlap：上一片尾部段落重叠）
func splitByParagraphs(paras []string, rules Rules) []Chunk {
	return splitByWindow(paras, rules)
}

// splitByWindow 通用窗口切片：元素累积到 targetTokens 为止；overlap 取尾部若干元素
func splitByWindow(items []string, rules Rules) []Chunk {
	var out []Chunk
	var cur []string
	curTokens := 0
	push := func() {
		if len(cur) == 0 {
			return
		}
		out = append(out, Chunk{Type: "text", Content: strings.Join(cur, "\n\n")})
		// overlap：保留尾部元素直到 overlap tokens
		if rules.Overlap > 0 {
			var tail []string
			tailTokens := 0
			for i := len(cur) - 1; i >= 0; i-- {
				t := TokenEstimate(cur[i])
				if tailTokens+t > rules.Overlap && len(tail) > 0 {
					break
				}
				tail = append([]string{cur[i]}, tail...)
				tailTokens += t
			}
			cur = tail
			curTokens = tailTokens
		} else {
			cur = nil
			curTokens = 0
		}
	}
	for _, p := range items {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		t := TokenEstimate(p)
		if curTokens > 0 && curTokens+t > rules.TargetTokens {
			push()
		}
		// 单段超长：硬切
		if t > maxTargetTokens {
			for _, seg := range hardSplit(p, rules.TargetTokens) {
				out = append(out, Chunk{Type: "text", Content: seg})
			}
			continue
		}
		cur = append(cur, p)
		curTokens += t
	}
	if len(cur) > 0 {
		out = append(out, Chunk{Type: "text", Content: strings.Join(cur, "\n\n")})
	}
	return out
}

// hardSplit 超长段按字符硬切（近似 targetTokens）
func hardSplit(s string, target int) []string {
	r := []rune(s)
	per := target * 3 // token→字符粗略换算（混合中英文偏保守）
	if per < 256 {
		per = 256
	}
	var out []string
	for start := 0; start < len(r); start += per {
		end := start + per
		if end > len(r) {
			end = len(r)
		}
		out = append(out, string(r[start:end]))
	}
	return out
}

// textChunk 小工具：parts 拼一个 text chunk（空则返回空串）
func textChunk(parts []string, _ int) Chunk {
	content := strings.TrimSpace(strings.Join(parts, "\n"))
	return Chunk{Type: "text", Content: content}
}

// splitTable 表格切片：≤上限整片；超出按行窗口（带表头行重复）
func splitTable(b Block) []Chunk {
	md := b.Content
	if TokenEstimate(md) <= maxTableTokens {
		return []Chunk{{Type: "table", Content: md, Page: b.Page}}
	}
	lines := strings.Split(md, "\n")
	if len(lines) < 4 {
		return []Chunk{{Type: "table", Content: md, Page: b.Page}}
	}
	header := lines[0:2] // 表头行 + 分隔行
	rows := lines[2:]

	// 每片容纳的行数（按 token 摊算）
	headerTokens := TokenEstimate(strings.Join(header, "\n"))
	perChunkTokens := maxTableTokens - headerTokens
	if perChunkTokens < 128 {
		perChunkTokens = 128
	}
	var out []Chunk
	var cur []string
	curTokens := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		content := strings.Join(header, "\n") + "\n" + strings.Join(cur, "\n")
		out = append(out, Chunk{Type: "table", Content: content, Page: b.Page})
		cur = nil
		curTokens = 0
	}
	for _, row := range rows {
		t := TokenEstimate(row)
		if curTokens > 0 && curTokens+t > perChunkTokens {
			flush()
		}
		cur = append(cur, row)
		curTokens += t
	}
	flush()
	return out
}
