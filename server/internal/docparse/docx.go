package docparse

import (
	"encoding/xml"
	"fmt"
	"strings"
)

/*
 * docx 解析：word/document.xml（流式 token 遍历，保留段落/表格/图片顺序）。
 *   - 段落 → 文本块（Heading 样式转 "# " 前缀，保留结构供 heading 切片）
 *   - 表格 → 表格块（markdown）
 *   - 内嵌图（w:drawing/a:blip r:embed）→ 图片块（经 .rels 定位 word/media/*）
 *   - 表格单元格：多段落拼成一个单元格文本；单元格内图片跳过（少见）
 */

const relNS = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"

func parseDocx(data []byte) ([]Block, error) {
	z, err := openZip(data)
	if err != nil {
		return nil, fmt.Errorf("docx 不是合法的 zip: %w", err)
	}
	docXML := z.read("word/document.xml")
	if docXML == nil {
		return nil, fmt.Errorf("docx 缺少 word/document.xml")
	}
	rels := parseRels(z.read("word/_rels/document.xml.rels"))

	dec := xml.NewDecoder(strings.NewReader(string(docXML)))
	var blocks []Block

	// 段落状态（表格外）
	var paraText strings.Builder
	paraHeading := 0
	var paraImages []string
	// 表格状态
	var tableRows [][]string
	var cellParts []string
	var cellBuf strings.Builder
	inCell := false

	stack := make([]string, 0, 32)

	inT := func() bool { // 当前是否处于 w:t 内
		return len(stack) > 0 && stack[len(stack)-1] == "t"
	}

	flushPara := func() {
		text := strings.TrimSpace(paraText.String())
		if text != "" {
			if paraHeading > 0 {
				text = strings.Repeat("#", minInt(paraHeading, 6)) + " " + text
			}
			blocks = append(blocks, Block{Type: BlockText, Content: text})
		}
		for _, rid := range paraImages {
			p := resolveRel(rels, "word", rid)
			if p == "" {
				continue
			}
			if img := z.read(p); img != nil {
				ext := "." + pathExt(p)
				blocks = append(blocks, Block{Type: BlockImage, Image: img, ImageMime: imageMimeByExt(ext), ImageExt: ext})
			}
		}
		paraText.Reset()
		paraHeading = 0
		paraImages = nil
	}

	for {
		tok, err := dec.Token()
		if err != nil {
			break // EOF / 容错：返回已解析内容
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			switch name {
			case "tbl":
				tableRows, cellParts = nil, nil
			case "tr":
				cellParts = nil
			case "tc":
				inCell = true
				cellBuf.Reset()
			case "p":
				if !inCell {
					paraText.Reset()
					paraHeading = 0
					paraImages = nil
				}
			case "pStyle":
				if !inCell {
					for _, a := range t.Attr {
						if a.Name.Local == "val" {
							paraHeading = headingLevelFromStyle(a.Value)
						}
					}
				}
			case "blip":
				if !inCell {
					for _, a := range t.Attr {
						if a.Name.Space == relNS && a.Name.Local == "embed" {
							paraImages = append(paraImages, a.Value)
						}
					}
				}
			case "br", "tab":
				if !inCell && inT() {
					paraText.WriteString("\n")
				}
			}
			stack = append(stack, name)

		case xml.CharData:
			if inT() && !inCell {
				paraText.Write(t)
			} else if inT() && inCell {
				cellBuf.Write(t)
			}

		case xml.EndElement:
			name := t.Name.Local
			if len(stack) > 0 && stack[len(stack)-1] == name {
				stack = stack[:len(stack)-1]
			}
			switch name {
			case "p":
				if !inCell {
					flushPara()
				} else {
					// 单元格内段落：拼接进单元格文本
					if s := strings.TrimSpace(cellBuf.String()); s != "" {
						if cellBuf.Len() > 0 && !strings.HasSuffix(cellBuf.String(), " ") {
							cellBuf.WriteString(" ")
						}
					}
				}
			case "tc":
				cellParts = append(cellParts, strings.TrimSpace(cellBuf.String()))
				cellBuf.Reset()
				inCell = false
			case "tr":
				if len(cellParts) > 0 {
					tableRows = append(tableRows, cellParts)
					cellParts = nil
				}
			case "tbl":
				if len(tableRows) > 0 {
					blocks = append(blocks, Block{Type: BlockTable, Content: RenderMarkdownTable(tableRows)})
					tableRows = nil
				}
			}
		}
	}

	hasContent := false
	for _, b := range blocks {
		if b.Type == BlockImage || strings.TrimSpace(b.Content) != "" {
			hasContent = true
			break
		}
	}
	if !hasContent {
		return nil, fmt.Errorf("docx 未解析出内容（可能是空的或加密文档）")
	}
	return blocks, nil
}

// headingLevelFromStyle Word 内置样式名 → 标题级别（Heading1~9，兼容"标题 1"）
func headingLevelFromStyle(style string) int {
	s := strings.ToLower(strings.TrimSpace(style))
	s = strings.ReplaceAll(s, " ", "")
	for lvl := 1; lvl <= 6; lvl++ {
		if s == fmt.Sprintf("heading%d", lvl) {
			return lvl
		}
	}
	return 0
}

// pathExt 路径末段扩展名（不含点）
func pathExt(p string) string {
	seg := p
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		seg = p[i+1:]
	}
	if i := strings.LastIndexByte(seg, '.'); i >= 0 {
		return seg[i+1:]
	}
	return ""
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
