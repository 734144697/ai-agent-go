package docparse

import (
	"encoding/xml"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

/*
 * pptx 解析：ppt/slides/slide{N}.xml 按编号排序逐张解析。
 *   - 标题占位符（ph type=title/ctrTitle）→ "# 标题" 行
 *   - 正文文本框 → 段落文本（同形状多段合并）
 *   - a:tbl 表格 → 表格块
 *   - p:pic 图片（a:blip r:embed）→ 图片块（经 slide rels 定位 ppt/media/*）
 * Page = 幻灯片序号。
 */

func parsePptx(data []byte) ([]Block, error) {
	z, err := openZip(data)
	if err != nil {
		return nil, fmt.Errorf("pptx 不是合法的 zip: %w", err)
	}
	slides := sortedSlideNames(z)
	if len(slides) == 0 {
		return nil, fmt.Errorf("pptx 缺少幻灯片内容")
	}
	var blocks []Block
	for i, slidePath := range slides {
		rels := parseRels(z.read(slideRelsPath(slidePath)))
		sb, err := parseSlide(z, slidePath, rels)
		if err != nil {
			continue // 单页损坏跳过，不拖垮整个文档
		}
		if len(sb) == 0 {
			continue
		}
		for j := range sb {
			sb[j].Page = i + 1
		}
		blocks = append(blocks, sb...)
	}
	if len(blocks) == 0 {
		return nil, fmt.Errorf("pptx 未解析出内容")
	}
	return blocks, nil
}

func sortedSlideNames(z *zipFile) []string {
	names := z.list("ppt/slides/")
	var slides []string
	for _, n := range names {
		base := n
		if i := strings.LastIndexByte(base, '/'); i >= 0 {
			base = base[i+1:]
		}
		if !strings.HasPrefix(base, "slide") || !strings.HasSuffix(base, ".xml") {
			continue
		}
		numStr := strings.TrimSuffix(strings.TrimPrefix(base, "slide"), ".xml")
		if _, err := strconv.Atoi(numStr); err != nil {
			continue
		}
		slides = append(slides, n)
	}
	sort.Slice(slides, func(a, b int) bool {
		na, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(lastSeg(slides[a]), "slide"), ".xml"))
		nb, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(lastSeg(slides[b]), "slide"), ".xml"))
		return na < nb
	})
	return slides
}

func slideRelsPath(slidePath string) string {
	return "ppt/slides/_rels/" + lastSeg(slidePath) + ".rels"
}

// slideShapeState 单个形状（文本框/图片/表格）的解析状态
type slideShapeState struct {
	kind       string // text | table | pic
	isTitle    bool
	paras      []string // 文本段落
	curPara    strings.Builder
	imageRID   string
	tableCells [][]string
	cellParts  []string
	cellBuf    strings.Builder
	inCell     bool
}

func parseSlide(z *zipFile, slidePath string, rels map[string]string) ([]Block, error) {
	xmlData := z.read(slidePath)
	if xmlData == nil {
		return nil, fmt.Errorf("缺少 %s", slidePath)
	}
	dec := xml.NewDecoder(strings.NewReader(string(xmlData)))
	var blocks []Block

	stack := make([]string, 0, 32)
	var cur *slideShapeState
	inT := func() bool { return len(stack) > 0 && stack[len(stack)-1] == "t" }

	closeShape := func() {
		if cur == nil {
			return
		}
		defer func() { cur = nil }()
		switch cur.kind {
		case "pic":
			p := resolveRel(rels, "ppt/slides", cur.imageRID)
			if p != "" {
				if img := z.read(p); img != nil {
					ext := "." + pathExt(p)
					blocks = append(blocks, Block{Type: BlockImage, Image: img, ImageMime: imageMimeByExt(ext), ImageExt: ext})
				}
			}
		case "table":
			if len(cur.tableCells) > 0 {
				blocks = append(blocks, Block{Type: BlockTable, Content: RenderMarkdownTable(cur.tableCells)})
			}
		case "text":
			// 段落收敛
			if s := strings.TrimSpace(cur.curPara.String()); s != "" {
				cur.paras = append(cur.paras, s)
			}
			var body []string
			for _, p := range cur.paras {
				if p != "" {
					body = append(body, p)
				}
			}
			if len(body) == 0 {
				return
			}
			text := strings.Join(body, "\n")
			if cur.isTitle {
				text = "# " + strings.Join(body, " ")
			}
			blocks = append(blocks, Block{Type: BlockText, Content: text})
		}
	}

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			switch name {
			case "sp": // shape（文本框）
				closeShape()
				cur = &slideShapeState{kind: "text"}
			case "graphicFrame": // 表格容器
				closeShape()
				cur = &slideShapeState{kind: "table"}
			case "pic": // 图片
				closeShape()
				cur = &slideShapeState{kind: "pic"}
			case "ph": // 占位符（判断标题）
				if cur != nil && cur.kind == "text" {
					for _, a := range t.Attr {
						if a.Name.Local == "type" && (a.Value == "title" || a.Value == "ctrTitle") {
							cur.isTitle = true
						}
					}
				}
			case "p":
				if cur != nil && cur.kind == "text" {
					cur.curPara.Reset() // 新段落
				}
			case "blip":
				if cur != nil && cur.kind == "pic" {
					for _, a := range t.Attr {
						if a.Name.Space == relNS && a.Name.Local == "embed" {
							cur.imageRID = a.Value
						}
					}
				}
			case "tc": // 表格单元格
				if cur != nil && cur.kind == "table" {
					cur.inCell = true
					cur.cellBuf.Reset()
				}
			case "tr":
				if cur != nil && cur.kind == "table" {
					cur.cellParts = nil
				}
			}
			stack = append(stack, name)

		case xml.CharData:
			if inT() && cur != nil {
				switch cur.kind {
				case "text":
					cur.curPara.Write(t)
				case "table":
					if cur.inCell {
						cur.cellBuf.Write(t)
					}
				}
			}

		case xml.EndElement:
			name := t.Name.Local
			if len(stack) > 0 && stack[len(stack)-1] == name {
				stack = stack[:len(stack)-1]
			}
			switch name {
			case "p":
				if cur != nil && cur.kind == "text" {
					if s := strings.TrimSpace(cur.curPara.String()); s != "" {
						cur.paras = append(cur.paras, s)
					}
					cur.curPara.Reset()
				}
			case "tc":
				if cur != nil && cur.kind == "table" {
					cur.cellParts = append(cur.cellParts, strings.TrimSpace(cur.cellBuf.String()))
					cur.cellBuf.Reset()
					cur.inCell = false
				}
			case "tr":
				if cur != nil && cur.kind == "table" && len(cur.cellParts) > 0 {
					cur.tableCells = append(cur.tableCells, cur.cellParts)
					cur.cellParts = nil
				}
			case "sp", "graphicFrame", "pic":
				closeShape()
			}
		}
	}
	return blocks, nil
}

func lastSeg(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}
