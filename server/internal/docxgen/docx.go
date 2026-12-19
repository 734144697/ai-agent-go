package docxgen

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"regexp"
	"strings"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

/*
 * docxgen：纯 Go 的 Word（OOXML）生成器——平台文档类工具的公共落地面
 * （标书 / 软著材料 / 合同审查报告共用）。
 *
 * 能力：封面、TOC 域（打开自动更新）、标题层级（黑体）、正文段落（宋体小四
 * 1.5 倍行距首行缩进）、**加粗**、【占位】红字、GFM 表格（可按文本着色）、
 * 内嵌图片（内容寻址去重 + 图注编号）、页眉页脚页码、等宽代码段落（软著源程序用）、
 * 换页符。输入是受限 markdown 子集（AddMarkdown）或直接 API 调用。
 *
 * OOXML 细节（踩坑记录）：
 *   - TOC 用复杂域 + settings.xml 里 updateFields，Word/WPS 打开自动生成目录；
 *   - 正文样式带 firstLineChars=200（首行缩进2字符），单元格/图片/标题段必须显式清零；
 *   - sectPr 不放 docGrid，避免行网格吸附把 1.5 倍行距撑成 2 倍；
 *   - pPr/rPr/tblPr/tcPr 子元素有严格顺序要求，按 CT_PPrBase 等序列排放；
 *   - 表格后必须跟段落（紧接 sectPr 会损坏文档）；
 *   - headerReference/footerReference 是 sectPr 的最前置元素，且互不依赖顺序。
 */

// ImageResolver 由图片 ID 解析字节（调用方实现：知识库文件 / 沙箱附件）。
// 返回 ok=false 时渲染成红字占位段落，不中断整个文档。
type ImageResolver func(id string) (data []byte, ext string, ok bool)

// 版面常量（A4 + 1.25" 左右边距，同 Word 默认）
const (
	pageWidthTw  = 11906
	pageHeightTw = 16838
	marginLR     = 1800
	marginTB     = 1440
	contentWTw   = pageWidthTw - marginLR*2 // ≈8306 twips ≈14.65cm
	emuPerCm     = 360000
	imgMaxWEMU   = int(14.5 * emuPerCm)
	imgMaxHEMU   = int(20.0 * emuPerCm)
)

// DocxBuilder 增量组装一个 docx 文档
type DocxBuilder struct {
	body     strings.Builder
	images   []docxImage
	imgRelBy map[string]string // sha256 → rId（同图复用关系）
	nextRel  int               // 图片关系号（从 10 起，1-4 固定给样式/设置/页脚/页眉）
	docPrSeq int
	figSeq   int
	header   string // 页眉文本（空=无页眉）
}

type docxImage struct {
	relID string
	ext   string
	data  []byte
}

// NewDocxBuilder 构造
func NewDocxBuilder() *DocxBuilder {
	return &DocxBuilder{imgRelBy: map[string]string{}, nextRel: 10}
}

// ---------- 顶层版式元素 ----------

// SetHeader 设置页眉（软著源程序文档要求每页页眉软件名+版本号；须在 Build 前调用）
func (d *DocxBuilder) SetHeader(text string) {
	d.header = strings.TrimSpace(text)
}

// Cover 封面页：项目名 + 大标题 + 副标行 + 日期，末尾换页。
// 大标题（如"投标文件"）、副标行（如"投标人：xxx"）由调用方给。
func (d *DocxBuilder) Cover(title, subtitle, meta, date string) {
	if strings.TrimSpace(title) == "" {
		title = "【待补充：文档标题】"
	}
	if strings.TrimSpace(date) == "" {
		date = "　　年　　月　　日"
	}
	d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="3600" w:after="240" w:line="240" w:lineRule="auto"/><w:ind w:firstLine="0" w:firstLineChars="0"/><w:jc w:val="center"/></w:pPr>` +
		runXML(title, runOpts{sz: 44, eastAsia: "黑体", bold: true}) + `</w:p>`)
	if strings.TrimSpace(subtitle) != "" {
		d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="120" w:after="120" w:line="240" w:lineRule="auto"/><w:ind w:firstLine="0" w:firstLineChars="0"/><w:jc w:val="center"/></w:pPr>` +
			runXML(subtitle, runOpts{sz: 52, eastAsia: "黑体", bold: true}) + `</w:p>`)
	}
	if strings.TrimSpace(meta) != "" {
		d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="2400" w:after="0" w:line="360" w:lineRule="auto"/><w:ind w:firstLine="0" w:firstLineChars="0"/><w:jc w:val="center"/></w:pPr>` +
			runXML(meta, runOpts{sz: 28}) + `</w:p>`)
	}
	d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="120" w:after="0" w:line="360" w:lineRule="auto"/><w:ind w:firstLine="0" w:firstLineChars="0"/><w:jc w:val="center"/></w:pPr>` +
		runXML(date, runOpts{sz: 28}) + `</w:p>`)
	d.AddPageBreak()
}

// TOC 目录页：标题 + TOC 域（打开文档时自动更新页码）
func (d *DocxBuilder) TOC() {
	d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="240" w:after="240" w:line="360" w:lineRule="auto"/><w:ind w:firstLine="0" w:firstLineChars="0"/><w:jc w:val="center"/></w:pPr>` +
		runXML("目　　录", runOpts{sz: 32, eastAsia: "黑体", bold: true}) + `</w:p>`)
	d.body.WriteString(`<w:p><w:pPr><w:ind w:firstLine="0" w:firstLineChars="0"/></w:pPr>` +
		`<w:r><w:fldChar w:fldCharType="begin" w:dirty="true"/></w:r>` +
		`<w:r><w:instrText xml:space="preserve"> TOC \o "1-3" \h \z \u </w:instrText></w:r>` +
		`<w:r><w:fldChar w:fldCharType="separate"/></w:r>` +
		runXML("（目录将在文档打开时自动生成；若未显示，请按 Ctrl+A 后 F9 更新域）", runOpts{color: "808080"}) +
		`<w:r><w:fldChar w:fldCharType="end"/></w:r></w:p>`)
}

// AddHeading 追加标题（1-4 级）
func (d *DocxBuilder) AddHeading(text string, level int) {
	if level < 1 {
		level = 1
	}
	if level > 4 {
		level = 4
	}
	d.body.WriteString(fmt.Sprintf(`<w:p><w:pPr><w:pStyle w:val="Heading%d"/></w:pPr>%s</w:p>`,
		level, runXML(stripInline(text), runOpts{})))
}

// AddParagraph 追加正文段（支持 **加粗** 与 【占位】 红字）
func (d *DocxBuilder) AddParagraph(text string) {
	d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="0" w:after="60" w:line="360" w:lineRule="auto"/></w:pPr>` +
		inlineRunsXML(text) + `</w:p>`)
}

// AddListParagraph 列表行（前缀已归一化为 "• " / "1. "）
func (d *DocxBuilder) AddListParagraph(prefix, text string) {
	d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="0" w:after="60" w:line="360" w:lineRule="auto"/>` +
		`<w:ind w:firstLineChars="0" w:left="480" w:hanging="360"/></w:pPr>` +
		runXML(prefix, runOpts{}) + inlineRunsXML(text) + `</w:p>`)
}

// AddQuoteParagraph 引用行（斜体 + 左缩进，原文摘录用）
func (d *DocxBuilder) AddQuoteParagraph(text string) {
	d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="0" w:after="60" w:line="360" w:lineRule="auto"/>` +
		`<w:ind w:firstLineChars="0" w:left="480"/></w:pPr>` +
		runXML(text, runOpts{italic: true}) + `</w:p>`)
}

// AddCodeParagraph 追加一行源代码（等宽字体、无缩进、紧凑行距；软著源程序文档用）。
// 空行输出空段落以保持行数。
func (d *DocxBuilder) AddCodeParagraph(line string) {
	if line == "" {
		d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="0" w:after="0" w:line="240" w:lineRule="auto"/><w:ind w:firstLineChars="0" w:firstLine="0"/></w:pPr></w:p>`)
		return
	}
	d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="0" w:after="0" w:line="240" w:lineRule="auto"/><w:ind w:firstLineChars="0" w:firstLine="0"/></w:pPr>` +
		runXML(line, runOpts{mono: true, sz: 18}) + `</w:p>`)
}

// AddPageBreak 换页
func (d *DocxBuilder) AddPageBreak() {
	d.body.WriteString(`<w:p><w:pPr><w:ind w:firstLine="0" w:firstLineChars="0"/></w:pPr><w:r><w:br w:type="page"/></w:r></w:p>`)
}

// AddTable 追加表格（首行为表头：灰底加粗 + 跨页重复表头）
func (d *DocxBuilder) AddTable(rows [][]string) {
	d.AddTableEx(rows, nil)
}

// AddTableEx 表格 + 单元格文本着色：colorize 把单元格文本（trim 后完全匹配）
// 映射到颜色 hex（如 "高"→"C00000"），仅数据行生效。
func (d *DocxBuilder) AddTableEx(rows [][]string, colorize map[string]string) {
	if len(rows) == 0 {
		return
	}
	cols := 0
	for _, r := range rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return
	}
	colW := contentWTw / cols

	var b strings.Builder
	b.WriteString(`<w:tbl><w:tblPr><w:tblW w:w="5000" w:type="pct"/>`)
	b.WriteString(`<w:tblBorders>` + borderXML("top") + borderXML("left") + borderXML("bottom") +
		borderXML("right") + borderXML("insideH") + borderXML("insideV") + `</w:tblBorders>`)
	b.WriteString(`<w:tblLayout w:type="fixed"/></w:tblPr><w:tblGrid>`)
	for i := 0; i < cols; i++ {
		fmt.Fprintf(&b, `<w:gridCol w:w="%d"/>`, colW)
	}
	b.WriteString(`</w:tblGrid>`)
	for ri, r := range rows {
		header := ri == 0
		if header {
			b.WriteString(`<w:tr><w:trPr><w:tblHeader/><w:cantSplit/></w:trPr>`)
		} else {
			b.WriteString(`<w:tr><w:trPr><w:cantSplit/></w:trPr>`)
		}
		for ci := 0; ci < cols; ci++ {
			cell := ""
			if ci < len(r) {
				cell = r[ci]
			}
			fmt.Fprintf(&b, `<w:tc><w:tcPr><w:tcW w:w="%d" w:type="dxa"/>`, colW)
			if header {
				b.WriteString(`<w:shd w:val="clear" w:color="auto" w:fill="D9D9D9"/>`)
			}
			b.WriteString(`<w:vAlign w:val="center"/></w:tcPr>`)
			b.WriteString(`<w:p><w:pPr><w:spacing w:before="40" w:after="40" w:line="240" w:lineRule="auto"/>` +
				`<w:ind w:firstLineChars="0" w:firstLine="0"/>`)
			if header {
				b.WriteString(`<w:jc w:val="center"/>`)
			}
			b.WriteString(`</w:pPr>`)
			color := ""
			if !header && colorize != nil {
				color = colorize[strings.TrimSpace(cell)]
			}
			if header {
				b.WriteString(runXML(stripInline(cell), runOpts{bold: true, sz: 21}))
			} else if color != "" {
				b.WriteString(runXML(stripInline(cell), runOpts{sz: 21, color: color, bold: true}))
			} else {
				b.WriteString(runXML(stripInline(cell), runOpts{sz: 21}))
			}
			b.WriteString(`</w:p></w:tc>`)
		}
		b.WriteString(`</w:tr>`)
	}
	b.WriteString(`</w:tbl>`)
	// 表格后必须跟一个段落（OOXML 约束）
	b.WriteString(`<w:p><w:pPr><w:spacing w:before="0" w:after="0" w:line="120" w:lineRule="auto"/><w:ind w:firstLineChars="0" w:firstLine="0"/></w:pPr></w:p>`)
	d.body.WriteString(b.String())
}

// AddImage 追加图片（居中）+ 图注（图 N：caption）
func (d *DocxBuilder) AddImage(data []byte, ext string, widthCm float64, caption string) {
	relID, ok := d.registerImage(data, ext)
	if !ok {
		d.AddParagraph("【图片内容获取失败，请手动插入】")
		return
	}
	sum := sha256.Sum256(data)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	cx, cy := imageEMU(cfg.Width, cfg.Height, err == nil, widthCm)
	d.docPrSeq++
	name := fmt.Sprintf("image-%x.%s", sum[:4], normalizeImageExt(ext))
	d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="120" w:after="40" w:line="240" w:lineRule="auto"/>` +
		`<w:ind w:firstLineChars="0" w:firstLine="0"/><w:jc w:val="center"/></w:pPr>` +
		`<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0">` +
		fmt.Sprintf(`<wp:extent cx="%d" cy="%d"/><wp:effectExtent l="0" t="0" r="0" b="0"/>`, cx, cy) +
		fmt.Sprintf(`<wp:docPr id="%d" name="%s"/>`, d.docPrSeq, xmlEscape(name)) +
		`<wp:cNvGraphicFramePr><a:graphicFrameLocks noChangeAspect="1"/></wp:cNvGraphicFramePr>` +
		`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">` +
		`<pic:pic><pic:nvPicPr><pic:cNvPr id="0" name="` + xmlEscape(name) + `"/><pic:cNvPicPr/></pic:nvPicPr>` +
		`<pic:blipFill><a:blip r:embed="` + relID + `"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>` +
		`<pic:spPr><a:xfrm><a:off x="0" y="0"/>` +
		fmt.Sprintf(`<a:ext cx="%d" cy="%d"/></a:xfrm>`, cx, cy) +
		`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic>` +
		`</a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`)
	if strings.TrimSpace(caption) != "" {
		d.figSeq++
		d.body.WriteString(`<w:p><w:pPr><w:spacing w:before="0" w:after="120" w:line="240" w:lineRule="auto"/>` +
			`<w:ind w:firstLineChars="0" w:firstLine="0"/><w:jc w:val="center"/></w:pPr>` +
			runXML(fmt.Sprintf("图 %d　%s", d.figSeq, strings.TrimSpace(caption)), runOpts{sz: 21, color: "595959"}) + `</w:p>`)
	}
}

// AddMarkdown 解析受限 markdown 子集并写入（resolve 提供图片字节）
func (d *DocxBuilder) AddMarkdown(md string, resolve ImageResolver) {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); {
		line := lines[i]
		t := strings.TrimSpace(line)
		switch {
		case t == "":
			i++
		case t == "<!--pagebreak-->":
			d.AddPageBreak()
			i++
		case strings.HasPrefix(t, "[[img:"):
			d.addImageMarker(t, resolve)
			i++
		case strings.HasPrefix(t, "|") && i+1 < len(lines) && isTableSepLine(strings.TrimSpace(lines[i+1])):
			// 连续 | 行整块吃掉（分隔行跳过）
			j := i
			var rows [][]string
			for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), "|") {
				nt := strings.TrimSpace(lines[j])
				if !isTableSepLine(nt) {
					rows = append(rows, parseTableRow(nt))
				}
				j++
			}
			d.AddTable(rows)
			i = j
		case strings.HasPrefix(t, "#"):
			level, text := parseHeadingLine(t)
			d.AddHeading(text, level)
			i++
		default:
			if prefix, rest, isList := parseListLine(t); isList {
				d.AddListParagraph(prefix, rest)
			} else if strings.HasPrefix(t, ">") {
				d.AddQuoteParagraph(strings.TrimSpace(strings.TrimPrefix(t, ">")))
			} else {
				d.AddParagraph(cleanInline(t))
			}
			i++
		}
	}
}

// addImageMarker 解析 [[img:ID|宽cm|图注]] 并渲染图片
func (d *DocxBuilder) addImageMarker(t string, resolve ImageResolver) {
	inner := strings.TrimSuffix(strings.TrimPrefix(t, "[[img:"), "]]")
	parts := strings.SplitN(inner, "|", 3)
	id := strings.TrimSpace(parts[0])
	widthCm := 0.0
	caption := ""
	if len(parts) > 1 {
		if v := parseCm(strings.TrimSpace(parts[1])); v > 0 {
			widthCm = v
		}
	}
	if len(parts) > 2 {
		caption = strings.TrimSpace(parts[2])
	}
	if resolve == nil {
		d.AddParagraph("【图片 " + id + " 未找到（无图片来源）】")
		return
	}
	data, ext, ok := resolve(id)
	if !ok {
		d.AddParagraph("【图片 " + id + " 未找到，请手动插入】")
		return
	}
	d.AddImage(data, ext, widthCm, caption)
}

// registerImage 内容寻址去重注册图片部件
func (d *DocxBuilder) registerImage(data []byte, ext string) (string, bool) {
	if len(data) == 0 {
		return "", false
	}
	sum := sha256.Sum256(data)
	key := hex.EncodeToString(sum[:])
	if rel, ok := d.imgRelBy[key]; ok {
		return rel, true
	}
	rel := fmt.Sprintf("rId%d", d.nextRel)
	d.nextRel++
	d.imgRelBy[key] = rel
	d.images = append(d.images, docxImage{relID: rel, ext: normalizeImageExt(ext), data: data})
	return rel, true
}

// imageEMU 按像素宽高比与目标宽度算 EMU 尺寸（known=false 时用 4:3 默认）
func imageEMU(w, h int, known bool, widthCm float64) (int, int) {
	if widthCm <= 0 || widthCm > 14.5 {
		widthCm = 14.5
	}
	cx := int(widthCm * emuPerCm)
	if cx > imgMaxWEMU {
		cx = imgMaxWEMU
	}
	cy := 0
	if known && w > 0 && h > 0 {
		cy = cx * h / w
	} else {
		cy = cx * 3 / 4
	}
	if cy > imgMaxHEMU {
		cy = imgMaxHEMU
		if known && w > 0 && h > 0 {
			cx = cy * w / h
		}
	}
	return cx, cy
}

// ---------- Build：打包 zip ----------

// Build 输出 docx 字节
func (d *DocxBuilder) Build() []byte {
	buf := &bytes.Buffer{}
	zw := zip.NewWriter(buf)

	// 图片扩展名 → Content Types Default
	extSet := map[string]bool{}
	for _, img := range d.images {
		extSet[img.ext] = true
	}
	var defaults strings.Builder
	for ext := range extSet {
		defaults.WriteString(fmt.Sprintf(`<Default Extension="%s" ContentType="%s"/>`, ext, imageContentType(ext)))
	}
	// 页眉部件按需
	hasHeader := d.header != ""

	writePart(zw, "[Content_Types].xml", []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`+
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`+
		`<Default Extension="xml" ContentType="application/xml"/>`+defaults.String()+
		`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>`+
		`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>`+
		`<Override PartName="/word/settings.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.settings+xml"/>`+
		`<Override PartName="/word/footer1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.footer+xml"/>`+
		headerOverride(hasHeader)+
		`</Types>`))

	writePart(zw, "_rels/.rels", []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>`+
		`</Relationships>`))

	// document.xml 的关系（样式/设置/页脚 + 可选页眉 + 图片）
	var rels strings.Builder
	rels.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/settings" Target="settings.xml"/>` +
		`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footer" Target="footer1.xml"/>`)
	if hasHeader {
		rels.WriteString(`<Relationship Id="rId4" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/header" Target="header1.xml"/>`)
	}
	for _, img := range d.images {
		fmt.Fprintf(&rels, `<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/%s.%s"/>`,
			img.relID, img.relID, img.ext)
	}
	rels.WriteString(`</Relationships>`)
	writePart(zw, "word/_rels/document.xml.rels", []byte(rels.String()))

	writePart(zw, "word/document.xml", []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`+
		` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`+
		` xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing"`+
		` xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"`+
		` xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture">`+
		`<w:body>`+d.body.String()+
		`<w:sectPr>`+headerRefXML(hasHeader)+`<w:footerReference w:type="default" r:id="rId3"/>`+
		fmt.Sprintf(`<w:pgSz w:w="%d" w:h="%d"/>`, pageWidthTw, pageHeightTw)+
		fmt.Sprintf(`<w:pgMar w:top="%d" w:right="%d" w:bottom="%d" w:left="%d" w:header="851" w:footer="992" w:gutter="0"/>`,
			marginTB, marginLR, marginTB, marginLR)+
		`<w:cols w:space="425"/></w:sectPr>`+
		`</w:body></w:document>`))

	writePart(zw, "word/styles.xml", []byte(stylesXML))
	writePart(zw, "word/settings.xml", []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
		`<w:settings xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`+
		`<w:zoom w:percent="100"/><w:updateFields w:val="true"/>`+
		`<w:compat><w:compatSetting w:name="compatibilityMode" w:uri="http://schemas.microsoft.com/office/word" w:val="15"/></w:compat>`+
		`</w:settings>`))
	writePart(zw, "word/footer1.xml", []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
		`<w:ftr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`+
		`<w:p><w:pPr><w:jc w:val="center"/></w:pPr>`+
		`<w:fldSimple w:instr=" PAGE   \* MERGEFORMAT "><w:r><w:rPr><w:sz w:val="18"/></w:rPr><w:t>1</w:t></w:r></w:fldSimple>`+
		`</w:p></w:ftr>`))
	if hasHeader {
		writePart(zw, "word/header1.xml", []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`+
			`<w:hdr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`+
			`<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="4" w:space="1" w:color="999999"/></w:pBdr>`+
			`<w:spacing w:before="0" w:after="0" w:line="240" w:lineRule="auto"/><w:jc w:val="center"/></w:pPr>`+
			runXML(d.header, runOpts{sz: 18})+`</w:p></w:hdr>`))
	}
	for _, img := range d.images {
		writePart(zw, "word/media/"+img.relID+"."+img.ext, img.data)
	}
	_ = zw.Close()
	return buf.Bytes()
}

func headerOverride(has bool) string {
	if !has {
		return ""
	}
	return `<Override PartName="/word/header1.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml"/>`
}

func headerRefXML(has bool) string {
	if !has {
		return ""
	}
	return `<w:headerReference w:type="default" r:id="rId4"/>`
}

func writePart(zw *zip.Writer, name string, content []byte) {
	w, err := zw.Create(name)
	if err != nil {
		return
	}
	_, _ = w.Write(content)
}

// ---------- 样式表 ----------

const stylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">
<w:docDefaults><w:rPrDefault><w:rPr>
<w:rFonts w:ascii="Times New Roman" w:hAnsi="Times New Roman" w:eastAsia="宋体" w:cs="Times New Roman"/>
<w:sz w:val="24"/><w:szCs w:val="24"/>
</w:rPr></w:rPrDefault><w:pPrDefault/></w:docDefaults>
<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/>
<w:pPr><w:spacing w:before="0" w:after="60" w:line="360" w:lineRule="auto"/><w:ind w:firstLineChars="200" w:firstLine="480"/></w:pPr>
<w:rPr><w:rFonts w:ascii="Times New Roman" w:hAnsi="Times New Roman" w:eastAsia="宋体"/><w:sz w:val="24"/><w:szCs w:val="24"/></w:rPr>
</w:style>
<w:style w:type="paragraph" w:styleId="Heading1"><w:name w:val="heading 1"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/>
<w:pPr><w:keepNext/><w:pageBreakBefore/><w:spacing w:before="240" w:after="240" w:line="360" w:lineRule="auto"/><w:ind w:firstLineChars="0" w:firstLine="0"/><w:jc w:val="center"/><w:outlineLvl w:val="0"/></w:pPr>
<w:rPr><w:rFonts w:ascii="黑体" w:hAnsi="黑体" w:eastAsia="黑体"/><w:b/><w:sz w:val="32"/><w:szCs w:val="32"/></w:rPr>
</w:style>
<w:style w:type="paragraph" w:styleId="Heading2"><w:name w:val="heading 2"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/>
<w:pPr><w:keepNext/><w:spacing w:before="240" w:after="120" w:line="360" w:lineRule="auto"/><w:ind w:firstLineChars="0" w:firstLine="0"/><w:outlineLvl w:val="1"/></w:pPr>
<w:rPr><w:rFonts w:ascii="黑体" w:hAnsi="黑体" w:eastAsia="黑体"/><w:b/><w:sz w:val="28"/><w:szCs w:val="28"/></w:rPr>
</w:style>
<w:style w:type="paragraph" w:styleId="Heading3"><w:name w:val="heading 3"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/>
<w:pPr><w:keepNext/><w:spacing w:before="160" w:after="80" w:line="360" w:lineRule="auto"/><w:ind w:firstLineChars="0" w:firstLine="0"/><w:outlineLvl w:val="2"/></w:pPr>
<w:rPr><w:rFonts w:ascii="黑体" w:hAnsi="黑体" w:eastAsia="黑体"/><w:b/><w:sz w:val="24"/><w:szCs w:val="24"/></w:rPr>
</w:style>
<w:style w:type="paragraph" w:styleId="Heading4"><w:name w:val="heading 4"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/>
<w:pPr><w:keepNext/><w:spacing w:before="120" w:after="60" w:line="360" w:lineRule="auto"/><w:ind w:firstLineChars="0" w:firstLine="0"/><w:outlineLvl w:val="3"/></w:pPr>
<w:rPr><w:rFonts w:ascii="黑体" w:hAnsi="黑体" w:eastAsia="黑体"/><w:b/><w:sz w:val="24"/><w:szCs w:val="24"/></w:rPr>
</w:style>
</w:styles>`

// ---------- markdown 子集解析辅助 ----------

var (
	linkRe    = regexp.MustCompile(`\[([^\]]*)\]\(([^)]*)\)`)
	htmlComRe = regexp.MustCompile(`<!--.*?-->`)
)

// parseHeadingLine 解析 "#*" 前缀 → (级别, 标题文本)
func parseHeadingLine(t string) (int, string) {
	level := 0
	for level < len(t) && t[level] == '#' {
		level++
	}
	if level == 0 {
		return 1, strings.TrimSpace(t)
	}
	if level >= len(t) {
		return level, ""
	}
	return level, strings.TrimSpace(t[level:])
}

// isTableSepLine 表格分隔行（| --- | :---: |）
func isTableSepLine(t string) bool {
	if !strings.HasPrefix(t, "|") {
		return false
	}
	cells := parseTableRow(t)
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		c = strings.TrimSpace(c)
		c = strings.TrimPrefix(c, ":")
		c = strings.TrimSuffix(c, ":")
		if c == "" || strings.Trim(c, "-") != "" {
			return false
		}
	}
	return true
}

// parseTableRow 一行 → 单元格（还原 \| 转义）
func parseTableRow(t string) []string {
	t = strings.TrimPrefix(t, "|")
	if strings.HasSuffix(t, "|") && !strings.HasSuffix(t, `\|`) {
		t = t[:len(t)-1]
	}
	var cells []string
	var cur strings.Builder
	inEscape := false
	for _, r := range t {
		switch {
		case inEscape:
			cur.WriteRune(r)
			inEscape = false
		case r == '\\':
			inEscape = true
		case r == '|':
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells
}

// parseListLine 列表行 → (前缀, 正文, 是否列表)。
// 支持 "-/*/+"、"1. "、"1、"、"1）"；"1.5倍" 这类数字开头正文不算列表。
func parseListLine(t string) (string, string, bool) {
	switch {
	case strings.HasPrefix(t, "- "), strings.HasPrefix(t, "* "), strings.HasPrefix(t, "+ "):
		return "• ", strings.TrimSpace(t[2:]), true
	case t == "-" || t == "*" || t == "+":
		return "• ", "", true
	}
	runes := []rune(t)
	i := 0
	for i < len(runes) && isDigit(runes[i]) {
		i++
	}
	if i == 0 || i >= len(runes) || i > 3 {
		return "", t, false
	}
	sep := runes[i]
	if sep != '.' && sep != '、' && sep != '）' && sep != ')' {
		return "", t, false
	}
	rest := string(runes[i+1:])
	if strings.TrimSpace(rest) == "" {
		return "", t, false
	}
	// "1.5" / "3.2万" 等：分隔符后紧跟数字且无空格 → 普通文本
	if sep == '.' && isDigit(runes[i+1]) {
		return "", t, false
	}
	return string(runes[:i+1]) + " ", strings.TrimSpace(rest), true
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }

// parseCm 解析宽度（厘米）
func parseCm(s string) float64 {
	v := 0.0
	if s == "" {
		return 0
	}
	for _, r := range s {
		if !isDigit(r) && r != '.' {
			return 0
		}
	}
	_, _ = fmt.Sscanf(s, "%f", &v)
	return v
}

// cleanInline 清掉不支持的行内修饰（注释/反引号/删除线/链接），保留 ** 与 【】
func cleanInline(s string) string {
	s = htmlComRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "`", "")
	s = strings.ReplaceAll(s, "~~", "")
	s = linkRe.ReplaceAllString(s, "$1（$2）")
	return s
}

// stripInline 标题/表头/单元格用：去掉全部行内修饰
func stripInline(s string) string {
	s = cleanInline(s)
	s = strings.ReplaceAll(s, "**", "")
	return s
}

// ---------- 行内 XML ----------

// runOpts 单个 run 的格式
type runOpts struct {
	bold     bool
	italic   bool
	red      bool
	mono     bool // 等宽字体（源代码用）
	sz       int  // 半磅；0=默认24
	color    string
	eastAsia string // 中文字体；空=默认宋体
}

// runXML 生成一个带格式的 <w:r>
func runXML(text string, o runOpts) string {
	var b strings.Builder
	b.WriteString(`<w:r><w:rPr>`)
	ascii := "Times New Roman"
	east := o.eastAsia
	if o.mono {
		ascii = "Courier New"
		if east == "" {
			east = "宋体"
		}
	}
	if east == "" {
		east = "宋体"
	}
	b.WriteString(`<w:rFonts w:ascii="` + ascii + `" w:hAnsi="` + ascii + `" w:eastAsia="` + east + `"/>`)
	if o.bold {
		b.WriteString(`<w:b/>`)
	}
	if o.italic {
		b.WriteString(`<w:i/>`)
	}
	if o.red {
		b.WriteString(`<w:b/><w:color w:val="FF0000"/>`)
	} else if o.color != "" {
		b.WriteString(`<w:color w:val="` + o.color + `"/>`)
	}
	sz := o.sz
	if sz == 0 {
		sz = 24
	}
	fmt.Fprintf(&b, `<w:sz w:val="%d"/><w:szCs w:val="%d"/></w:rPr>`, sz, sz)
	b.WriteString(`<w:t xml:space="preserve">`)
	b.WriteString(xmlEscape(text))
	b.WriteString(`</w:t></w:r>`)
	return b.String()
}

// inlineRunsXML 段内行内解析：【占位】红字 + **加粗** 分段成 run
func inlineRunsXML(text string) string {
	var b strings.Builder
	pos := 0
	for pos < len(text) {
		i := strings.Index(text[pos:], "【")
		if i < 0 {
			b.WriteString(boldRunsXML(text[pos:], false))
			break
		}
		start := pos + i
		if start > pos {
			b.WriteString(boldRunsXML(text[pos:start], false))
		}
		j := strings.Index(text[start:], "】")
		if j < 0 { // 未闭合：剩余按普通文本
			b.WriteString(boldRunsXML(text[start:], false))
			break
		}
		end := start + j + len("】")
		b.WriteString(runXML(text[start:end], runOpts{red: true}))
		pos = end
	}
	return b.String()
}

// boldRunsXML **加粗** 切分（成对切换）
func boldRunsXML(text string, bold bool) string {
	if text == "" {
		return ""
	}
	i := strings.Index(text, "**")
	if i < 0 {
		return runXML(text, runOpts{bold: bold})
	}
	var b strings.Builder
	b.WriteString(runXML(text[:i], runOpts{bold: bold}))
	rest := text[i+2:]
	if rest == "" {
		return b.String()
	}
	b.WriteString(boldRunsXML(rest, !bold))
	return b.String()
}

// borderXML 表格边框
func borderXML(side string) string {
	return fmt.Sprintf(`<w:%s w:val="single" w:sz="4" w:space="0" w:color="666666"/>`, side)
}

// imageContentType 扩展名 → Content Type
func imageContentType(ext string) string {
	switch ext {
	case "png":
		return "image/png"
	case "jpeg", "jpg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "bmp":
		return "image/bmp"
	case "tiff":
		return "image/tiff"
	case "emf":
		return "image/x-emf"
	case "wmf":
		return "image/x-wmf"
	case "webp":
		return "image/webp"
	}
	return "application/octet-stream"
}

// normalizeImageExt 归一化图片扩展名
func normalizeImageExt(ext string) string {
	ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	switch ext {
	case "jpg":
		return "jpeg"
	case "tif":
		return "tiff"
	case "":
		return "png"
	}
	if len(ext) > 8 {
		return "png"
	}
	for _, r := range ext {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
			return "png"
		}
	}
	return ext
}

// xmlEscape XML 转义
func xmlEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
