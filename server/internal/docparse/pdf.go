package docparse

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/ledongthuc/pdf"
	pdfapi "github.com/pdfcpu/pdfcpu/pkg/api"
	pdfcpuModel "github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

/*
 * PDF 解析：双通道。
 *   文本通道：ledongthuc/pdf 逐页取文本（含 X/Y 坐标）→ Y 聚簇成行 →
 *             行内 X 间隙切列 → 连续多列行判定为表格（markdown）；
 *             字号明显大于正文中位数的短行识别为标题（"#"）。
 *   图片通道：pdfcpu ExtractImages 逐对象回调（带 PageNr）→ 图片块。
 *             扫描件的"整页大图"即内容本身，VLM OCR 在流水线阶段处理。
 *
 * 已知取舍：文本层复杂表格是启发式还原；扫描件/图片页效果最好（走 VLM）。
 */

// 过滤阈值：过小/过少的内嵌图视为装饰性素材
const (
	pdfMinImageBytes = 8 * 1024
	pdfMinImageDim   = 64
)

// 行聚簇容差：Y 差在该比例的字号内视为同一行
const pdfRowTolerance = 0.55

// 列切分阈值：X 间隙超过该比例的字号视为列间隔
const pdfColGapRatio = 1.3

func parsePDF(data []byte) ([]Block, error) {
	textBlocks, err := pdfTextBlocks(data)
	if err != nil {
		textBlocks = nil // 文本层失败不阻塞（纯扫描件走图片通道）
	}
	imageBlocks, err := pdfImageBlocks(data)
	if err != nil {
		imageBlocks = nil
	}
	blocks := interleaveByPage(textBlocks, imageBlocks)
	if len(blocks) == 0 {
		return nil, fmt.Errorf("pdf 未解析出内容（无文本层也无图片，可能已加密）")
	}
	return blocks, nil
}

// interleaveByPage 图片块按页穿插进文本流（同页内：文本在前、图片在后）
func interleaveByPage(texts, images []Block) []Block {
	if len(images) == 0 {
		return texts
	}
	if len(texts) == 0 {
		return images
	}
	out := make([]Block, 0, len(texts)+len(images))
	ti := 0
	for _, img := range images {
		for ti < len(texts) && texts[ti].Page <= img.Page {
			out = append(out, texts[ti])
			ti++
		}
		out = append(out, img)
	}
	out = append(out, texts[ti:]...)
	return out
}

// pdfTextBlocks 文本通道主流程
func pdfTextBlocks(data []byte) ([]Block, error) {
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	n := r.NumPage()
	if n == 0 {
		return nil, fmt.Errorf("pdf 无页面")
	}
	var blocks []Block
	for p := 1; p <= n; p++ {
		page := r.Page(p)
		content := page.Content()
		if len(content.Text) == 0 {
			continue // 无文本层（扫描页）——内容由图片通道负责
		}
		pageBlocks := pdfPageBlocks(content.Text)
		for i := range pageBlocks {
			pageBlocks[i].Page = p
		}
		blocks = append(blocks, pageBlocks...)
	}
	return blocks, nil
}

// pdfLine 聚簇后的一行（含切好的列）
type pdfLine struct {
	cells []pdf.Text
}

// pdfPageBlocks 单页：坐标文本 → 行 → 列 → 块
func pdfPageBlocks(texts []pdf.Text) []Block {
	rows := clusterRows(texts)
	if len(rows) == 0 {
		return nil
	}
	bodySize := medianFont(rows)

	lines := make([]pdfLine, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, pdfLine{cells: splitRowCells(row)})
	}

	var blocks []Block
	var tableRows [][]string
	flushTable := func() {
		if len(tableRows) > 0 {
			blocks = append(blocks, Block{Type: BlockTable, Content: RenderMarkdownTable(tableRows)})
			tableRows = nil
		}
	}
	for i, ln := range lines {
		if len(ln.cells) >= 2 && looksLikeTable(lines, i, len(tableRows) > 0) {
			row := make([]string, 0, len(ln.cells))
			for _, c := range ln.cells {
				row = append(row, strings.TrimSpace(c.S))
			}
			tableRows = append(tableRows, row)
			continue
		}
		flushTable()
		text := strings.TrimSpace(joinTexts(ln.cells))
		if text == "" {
			continue
		}
		// 标题启发式：字号大于正文 1.35 倍 且 是短行
		if rowFontSize(ln.cells) > bodySize*1.35 && len([]rune(text)) < 80 {
			blocks = append(blocks, Block{Type: BlockText, Content: "# " + text})
		} else {
			blocks = append(blocks, Block{Type: BlockText, Content: text})
		}
	}
	flushTable()
	return blocks
}

// clusterRows Y 坐标聚簇成行（PDF 的 Y 自底向上，行序按 Y 降序 = 阅读顺序）
func clusterRows(texts []pdf.Text) [][]pdf.Text {
	items := make([]pdf.Text, 0, len(texts))
	for _, t := range texts {
		if strings.TrimSpace(t.S) != "" {
			items = append(items, t)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Y != items[j].Y {
			return items[i].Y > items[j].Y // Y 大 = 页面上方 = 先读
		}
		return items[i].X < items[j].X
	})
	var rows [][]pdf.Text
	var cur []pdf.Text
	curY, tolerance := 0.0, 0.0
	for _, t := range items {
		if len(cur) == 0 {
			cur = []pdf.Text{t}
			curY, tolerance = t.Y, t.FontSize*pdfRowTolerance
			continue
		}
		if curY-t.Y <= tolerance {
			cur = append(cur, t)
			if t.FontSize > tolerance/pdfRowTolerance {
				tolerance = t.FontSize * pdfRowTolerance
			}
		} else {
			rows = append(rows, cur)
			cur = []pdf.Text{t}
			curY, tolerance = t.Y, t.FontSize*pdfRowTolerance
		}
	}
	if len(cur) > 0 {
		rows = append(rows, cur)
	}
	return rows
}

// splitRowCells 行内 X 间隙切列
func splitRowCells(row []pdf.Text) []pdf.Text {
	if len(row) == 0 {
		return nil
	}
	// 行内按 X 排序
	sorted := make([]pdf.Text, len(row))
	copy(sorted, row)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].X < sorted[j].X })

	var cells []pdf.Text
	cur := []pdf.Text{sorted[0]}
	for _, t := range sorted[1:] {
		prev := cur[len(cur)-1]
		prevEnd := prev.X + prev.W
		gap := t.X - prevEnd
		refSize := prev.FontSize
		if t.FontSize > refSize {
			refSize = t.FontSize
		}
		if gap > refSize*pdfColGapRatio && gap > 8 { // 8pt 绝对下限，避免窄列误切
			cells = append(cells, cur...)
			cur = []pdf.Text{t}
		} else {
			cur = append(cur, t)
		}
	}
	cells = append(cells, cur...)
	return cells
}

// looksLikeTable 表格行判定：本行多列且（前一行已是表格行 或 后一行也多列）
func looksLikeTable(lines []pdfLine, i int, inTable bool) bool {
	if inTable {
		return true
	}
	if i+1 < len(lines) && len(lines[i+1].cells) >= 2 {
		return true
	}
	return false
}

// joinTexts 行内文本拼接（列间 X 间隙超过字距时补空格；中英文混排不加多余空格）
func joinTexts(cells []pdf.Text) string {
	var sb strings.Builder
	prevEnd := 0.0
	for i, c := range cells {
		if i > 0 && c.X-prevEnd > 0.8*c.FontSize && needsSpace(sb.String(), c.S) {
			sb.WriteString(" ")
		}
		sb.WriteString(c.S)
		prevEnd = c.X + c.W
	}
	return sb.String()
}

// needsSpace 两个片段之间是否需要空格（中文相邻不加，英文单词间加）
func needsSpace(prev, next string) bool {
	if prev == "" || next == "" {
		return false
	}
	lastR := []rune(prev)[len([]rune(prev))-1]
	firstR := []rune(next)[0]
	cjk := func(r rune) bool { return r >= 0x2E80 }
	if cjk(lastR) || cjk(firstR) {
		return false
	}
	return true
}

// rowFontSize 行的主字号（最大）
func rowFontSize(cells []pdf.Text) float64 {
	max := 0.0
	for _, c := range cells {
		if c.FontSize > max {
			max = c.FontSize
		}
	}
	return max
}

// medianFont 正文字号中位数（行级）
func medianFont(rows [][]pdf.Text) float64 {
	if len(rows) == 0 {
		return 10
	}
	sizes := make([]float64, 0, len(rows))
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		sizes = append(sizes, rowFontSize(row))
	}
	if len(sizes) == 0 {
		return 10
	}
	sort.Float64s(sizes)
	return sizes[len(sizes)/2]
}

// pdfImageBlocks 图片通道：pdfcpu 回调式提取内嵌图
func pdfImageBlocks(data []byte) ([]Block, error) {
	var blocks []Block
	err := pdfapi.ExtractImages(context.Background(), bytes.NewReader(data), nil,
		func(img pdfcpuModel.Image, singleImgPerPage bool, digits int) error {
			if img.Width < pdfMinImageDim && img.Height < pdfMinImageDim {
				return nil // 装饰小图
			}
			raw, err := readAll(img)
			if err != nil || len(raw) < pdfMinImageBytes {
				return nil
			}
			ext := "." + strings.ToLower(strings.TrimPrefix(img.FileType, "."))
			if ext == "." || len(ext) > 6 {
				ext = ".png"
			}
			blocks = append(blocks, Block{
				Type:      BlockImage,
				Page:      img.PageNr,
				Image:     raw,
				ImageMime: imageMimeByExt(ext),
				ImageExt:  ext,
			})
			return nil
		}, nil)
	if err != nil && len(blocks) == 0 {
		return nil, err
	}
	return blocks, nil
}

func readAll(r io.Reader) ([]byte, error) {
	const chunk = 64 * 1024
	buf := make([]byte, 0, chunk)
	tmp := make([]byte, chunk)
	for {
		n, err := r.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if len(buf) > 40<<20 { // 单图上限 40MB
				return buf, nil
			}
		}
		if err != nil {
			return buf, nil // EOF 或读取异常：返回已读部分（图片通道尽力而为）
		}
	}
}
