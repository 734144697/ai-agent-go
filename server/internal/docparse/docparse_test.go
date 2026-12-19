package docparse

import (
	"archive/zip"
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

/*
 * docparse 单元测试：切片器（含跨页表合并/行窗口）、frontmatter、
 * docx/pptx/xlsx 解析（fixture 在测试内生成，零外部依赖）。
 */

// ---------- chunker ----------

func TestChunkBlocks_BasicParagraph(t *testing.T) {
	blocks := []Block{
		{Type: BlockText, Content: "# 第一章"},
		{Type: BlockText, Content: "这是第一章的正文内容。"},
		{Type: BlockText, Content: "这是第一章的第二段。"},
	}
	rules := Rules{Method: "paragraph", TargetTokens: 128, Overlap: 0}
	chunks := ChunkBlocks(blocks, rules)
	if len(chunks) == 0 {
		t.Fatal("expected chunks")
	}
	if chunks[0].Type != "text" || !strings.Contains(chunks[0].Content, "第一章") {
		t.Fatalf("unexpected first chunk: %+v", chunks[0])
	}
}

func TestChunkBlocks_ImageIndependent(t *testing.T) {
	blocks := []Block{
		{Type: BlockText, Content: "前文"},
		{Type: BlockImage, Content: "图片描述", Image: []byte("fake-img"), ImageMime: "image/png", ImageExt: ".png"},
		{Type: BlockText, Content: "后文"},
	}
	chunks := ChunkBlocks(blocks, Rules{Method: "paragraph", TargetTokens: 512, Overlap: 0})
	var imgChunks int
	for _, c := range chunks {
		if c.Type == "image" {
			imgChunks++
			if c.Content != "图片描述" {
				t.Fatalf("image chunk content should be preserved, got %q", c.Content)
			}
		}
	}
	if imgChunks != 1 {
		t.Fatalf("expected 1 image chunk, got %d (all=%+v)", imgChunks, chunks)
	}
}

func TestMergeConsecutiveTables(t *testing.T) {
	header := "| A | B |\n| --- | --- |\n"
	blocks := []Block{
		{Type: BlockTable, Content: header + "| 1 | 2 |\n", Page: 1},
		{Type: BlockTable, Content: header + "| 3 | 4 |\n", Page: 2},
		{Type: BlockTable, Content: "| C | D | E |\n| --- | --- | --- |\n| x | y | z |\n", Page: 2},
	}
	merged := MergeConsecutiveTables(blocks)
	if len(merged) != 2 {
		t.Fatalf("expected 2 blocks after merge, got %d", len(merged))
	}
	if !strings.Contains(merged[0].Content, "| 3 | 4 |") {
		t.Fatalf("cross-page rows not merged: %s", merged[0].Content)
	}
	if TableColumnCount(merged[1].Content) != 3 {
		t.Fatalf("different-signature table should not merge")
	}
}

func TestSplitTable_RowWindow(t *testing.T) {
	// 超长表格 → 行窗口切分且每片带表头
	var sb strings.Builder
	sb.WriteString("| A | B |\n| --- | --- |\n")
	for i := 0; i < 500; i++ {
		sb.WriteString("| 很长的内容" + strings.Repeat("字", 100) + strconv.Itoa(i) + " | 短 |\n")
	}
	blocks := []Block{{Type: BlockTable, Content: sb.String()}}
	chunks := ChunkBlocks(blocks, Rules{Method: "paragraph", TargetTokens: 512, Overlap: 0})
	if len(chunks) < 2 {
		t.Fatalf("expected row-window split, got %d chunks", len(chunks))
	}
	for i, c := range chunks {
		if !strings.HasPrefix(c.Content, "| A | B |") {
			t.Fatalf("chunk %d missing repeated header: %s...", i, c.Content[:minInt(len(c.Content), 30)])
		}
	}
}

func TestDecideRules_Clamp(t *testing.T) {
	r := clampRules(Rules{Method: "bogus", TargetTokens: 99999, Overlap: 9999})
	if r.Method != "paragraph" || r.TargetTokens > maxTargetTokens || r.Overlap >= r.TargetTokens/2 {
		t.Fatalf("clamp failed: %+v", r)
	}
}

func TestTokenEstimate(t *testing.T) {
	if got := TokenEstimate("hello world"); got == 0 {
		t.Fatal("non-zero expected")
	}
	if got := TokenEstimate("中文一句话"); got < 5 {
		t.Fatalf("cjk tokens underestimated: %d", got)
	}
}

// ---------- frontmatter（skill，见 service 包测试） ----------

// ---------- docx ----------

const docxRels = `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId5" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image1.png"/>
</Relationships>`

const docxDocument = `<?xml version="1.0" encoding="UTF-8"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"
            xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"
            xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main">
<w:body>
  <w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>季度报告</w:t></w:r></w:p>
  <w:p><w:r><w:t>本季度业绩表现良好。</w:t></w:r></w:p>
  <w:tbl>
    <w:tr><w:tc><w:p><w:r><w:t>地区</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>销售额</w:t></w:r></w:p></w:tc></w:tr>
    <w:tr><w:tc><w:p><w:r><w:t>华北</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>100</w:t></w:r></w:p></w:tc></w:tr>
  </w:tbl>
  <w:p><w:r><w:drawing><a:blip r:embed="rId5"/></w:drawing></w:r></w:p>
</w:body>
</w:document>`

func buildZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestParseDocx(t *testing.T) {
	data := buildZip(t, map[string][]byte{
		"[Content_Types].xml":          []byte("<Types/>"),
		"word/document.xml":            []byte(docxDocument),
		"word/_rels/document.xml.rels": []byte(docxRels),
		"word/media/image1.png":        bytes.Repeat([]byte{0x89, 0x50, 0x4E, 0x47}, 3000), // >8KB 模拟真图
	})
	blocks, err := parseDocx(data)
	if err != nil {
		t.Fatal(err)
	}
	var hasHeading, hasText, hasTable, hasImage bool
	for _, b := range blocks {
		switch {
		case b.Type == BlockText && strings.HasPrefix(b.Content, "# "):
			hasHeading = true
		case b.Type == BlockText:
			hasText = strings.Contains(b.Content, "业绩")
		case b.Type == BlockTable:
			hasTable = strings.Contains(b.Content, "华北") && strings.Contains(b.Content, "100")
		case b.Type == BlockImage:
			hasImage = true
		}
	}
	if !hasHeading || !hasText || !hasTable || !hasImage {
		t.Fatalf("docx parse incomplete: heading=%v text=%v table=%v image=%v blocks=%+v",
			hasHeading, hasText, hasTable, hasImage, blocks)
	}
}

// ---------- pptx ----------

func TestParsePptx(t *testing.T) {
	slide := `<?xml version="1.0" encoding="UTF-8"?>
<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"
       xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"
       xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <p:cSld>
    <p:spTree>
      <p:sp><p:nvSpPr><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr>
        <p:txBody><a:p><a:r><a:t>产品发布</a:t></a:r></a:p></p:txBody></p:sp>
      <p:sp><p:txBody><a:p><a:r><a:t>三个亮点</a:t></a:r></a:p></p:txBody></p:sp>
      <p:pic><p:blipFill><a:blip r:embed="rId7"/></p:blipFill></p:pic>
    </p:spTree>
  </p:cSld>
</p:sld>`
	rels := `<?xml version="1.0"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId7" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/pic1.jpg"/>
</Relationships>`
	data := buildZip(t, map[string][]byte{
		"ppt/slides/slide1.xml":            []byte(slide),
		"ppt/slides/_rels/slide1.xml.rels": []byte(rels),
		"ppt/media/pic1.jpg":               bytes.Repeat([]byte{0xFF, 0xD8, 0xFF}, 4000),
	})
	blocks, err := parsePptx(data)
	if err != nil {
		t.Fatal(err)
	}
	var hasTitle, hasBody, hasImage bool
	for _, b := range blocks {
		if b.Page != 1 {
			t.Fatalf("page should be 1, got %d", b.Page)
		}
		if b.Type == BlockText && strings.HasPrefix(b.Content, "# 产品发布") {
			hasTitle = true
		}
		if b.Type == BlockText && strings.Contains(b.Content, "亮点") {
			hasBody = true
		}
		if b.Type == BlockImage {
			hasImage = true
		}
	}
	if !hasTitle || !hasBody || !hasImage {
		t.Fatalf("pptx parse incomplete: title=%v body=%v image=%v", hasTitle, hasBody, hasImage)
	}
}

// ---------- xlsx ----------

func TestParseXlsx(t *testing.T) {
	f := excelize.NewFile()
	sheet := f.GetSheetName(0)
	for r := 1; r <= 10; r++ {
		for c := 1; c <= 3; c++ {
			cell, _ := excelize.CoordinatesToCellName(c, r)
			if r == 1 {
				_ = f.SetCellValue(sheet, cell, []string{"名称", "数量", "单价"}[c-1])
			} else {
				_ = f.SetCellValue(sheet, cell, r*c)
			}
		}
	}
	data, err := f.WriteToBuffer()
	if err != nil {
		t.Fatal(err)
	}
	blocks, err := parseXlsx(data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) == 0 || blocks[0].Type != BlockTable {
		t.Fatalf("expected table block, got %+v", blocks)
	}
	if !strings.Contains(blocks[0].Content, "名称") || !strings.Contains(blocks[0].Content, "数量") {
		t.Fatalf("header missing: %s", blocks[0].Content)
	}
}

// ---------- csv / plain ----------

func TestParseCSV(t *testing.T) {
	csvData := "名称,数量\n苹果,3\n香蕉,5\n"
	blocks, err := parseCSV([]byte(csvData))
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 1 || !strings.Contains(blocks[0].Content, "| 苹果 | 3 |") {
		t.Fatalf("csv parse unexpected: %+v", blocks)
	}
}

func TestParsePlainText(t *testing.T) {
	blocks, err := ParsePlainText("# 标题\n正文")
	if err != nil || len(blocks) != 1 {
		t.Fatalf("unexpected: %+v %v", blocks, err)
	}
}

// ---------- 表格渲染 ----------

func TestRenderMarkdownTable(t *testing.T) {
	md := RenderMarkdownTable([][]string{{"a", "b"}, {"1", "2"}})
	if !strings.Contains(md, "| --- |") || !strings.Contains(md, "| 1 | 2 |") {
		t.Fatalf("unexpected table: %s", md)
	}
}
