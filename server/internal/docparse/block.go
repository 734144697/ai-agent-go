package docparse

import "strings"

/*
 * docparse：文档解析统一块模型。
 * 各格式解析器（pdf/docx/pptx/xlsx/plain）都产出 []Block，
 * 后续切片（chunker）与图片处理（VLM OCR）只面对块模型，与格式解耦。
 */

// BlockType 块类型
type BlockType string

const (
	BlockText  BlockType = "text"  // 文本块（markdown；标题行为 "# ..." 形式保留结构）
	BlockTable BlockType = "table" // 表格块（markdown 表格）
	BlockImage BlockType = "image" // 图片块（Image 为原始字节）
)

// Block 解析块
type Block struct {
	Type      BlockType
	Content   string // text/table：markdown；image：空（VLM 描述在流水线阶段回填）
	Page      int    // 来源页（PDF 页/幻灯片号/工作表序号；0=无页概念）
	Image     []byte // image 块的原始字节
	ImageMime string
	ImageExt  string // 扩展名（推断保存文件名用）
}

// DocStats 文档画像（AI 切片规则决策的输入）
type DocStats struct {
	Pages        int `json:"pages"`
	TextBlocks   int `json:"textBlocks"`
	TableBlocks  int `json:"tableBlocks"`
	ImageBlocks  int `json:"imageBlocks"`
	HeadingLines int `json:"headingLines"`
	TextChars    int `json:"textChars"`
}

// Stats 统计块画像
func Stats(blocks []Block) DocStats {
	var st DocStats
	pages := map[int]struct{}{}
	for _, b := range blocks {
		switch b.Type {
		case BlockText:
			st.TextBlocks++
			st.TextChars += len([]rune(b.Content))
			for _, line := range strings.Split(b.Content, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "#") {
					st.HeadingLines++
				}
			}
		case BlockTable:
			st.TableBlocks++
		case BlockImage:
			st.ImageBlocks++
		}
		if b.Page > 0 {
			pages[b.Page] = struct{}{}
		}
	}
	st.Pages = len(pages)
	return st
}

// RenderMarkdownTable 行列表 → markdown 表格（转义竖线与换行）
func RenderMarkdownTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	var sb strings.Builder
	writeRow := func(cells []string) {
		sb.WriteString("|")
		for _, c := range cells {
			c = strings.ReplaceAll(c, "|", "\\|")
			c = strings.ReplaceAll(c, "\n", " ")
			c = strings.ReplaceAll(c, "\r", "")
			sb.WriteString(" ")
			sb.WriteString(strings.TrimSpace(c))
			sb.WriteString(" |")
		}
		sb.WriteString("\n")
	}
	writeRow(rows[0])
	sb.WriteString("|")
	for range rows[0] {
		sb.WriteString(" --- |")
	}
	sb.WriteString("\n")
	for _, r := range rows[1:] {
		// 列数对齐（缺列补空）
		row := r
		if len(row) < len(rows[0]) {
			row = append(append([]string{}, row...), make([]string, len(rows[0])-len(row))...)
		}
		writeRow(row)
	}
	return sb.String()
}

// TableColumnCount markdown 表格的列数（按表头行数竖线）
func TableColumnCount(md string) int {
	lines := strings.Split(md, "\n")
	if len(lines) == 0 {
		return 0
	}
	return strings.Count(lines[0], "|") - 1
}

// TableHeaderRow 取表格首行（跨页表格合并时判重）
func TableHeaderRow(md string) string {
	if i := strings.IndexByte(md, '\n'); i >= 0 {
		return strings.TrimSpace(md[:i])
	}
	return strings.TrimSpace(md)
}

// MergeConsecutiveTables 跨页/跨块表格合并：相邻表格块列数相同且表头一致 → 行合并。
// 返回新块序列（"文档可能一页放不下"的大表还原为一张表）。
func MergeConsecutiveTables(blocks []Block) []Block {
	out := make([]Block, 0, len(blocks))
	for _, b := range blocks {
		if b.Type != BlockTable || len(out) == 0 {
			out = append(out, b)
			continue
		}
		last := &out[len(out)-1]
		if last.Type == BlockTable &&
			TableColumnCount(last.Content) == TableColumnCount(b.Content) &&
			TableHeaderRow(last.Content) == TableHeaderRow(b.Content) {
			// 去掉第二段重复表头后拼接
			trimmed := strings.Join(strings.Split(b.Content, "\n")[2:], "\n")
			last.Content = strings.TrimRight(last.Content, "\n") + "\n" + trimmed
			continue
		}
		out = append(out, b)
	}
	return out
}
