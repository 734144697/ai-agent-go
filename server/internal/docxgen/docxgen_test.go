package docxgen

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"
	"testing"
)

/*
 * docxgen 单测：产物结构（zip 部件/XML 关键元素/图片字节一致性）、markdown 子集解析、
 * 页眉/代码段落/着色表格等扩展能力。
 */

// tinyPNG 生成一个纯色小 PNG
func tinyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{R: 200, G: 100, B: 50, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// unzipParts 解压 docx 全部部件
func unzipParts(t *testing.T, docx []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(docx), int64(len(docx)))
	if err != nil {
		t.Fatalf("docx 不是合法 zip: %v", err)
	}
	parts := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(rc)
		_ = rc.Close()
		parts[f.Name] = buf.Bytes()
	}
	return parts
}

func TestDocxBuildStructure(t *testing.T) {
	png1 := tinyPNG(t, 100, 40)

	d := NewDocxBuilder()
	d.Cover("测试项目", "投　标　文　件", "投标人：【待填写】", "")
	d.TOC()
	d.AddMarkdown(strings.Join([]string{
		"# 第一章 投标函",
		"",
		"我方郑重承诺：**完全满足**招标文件全部要求。报价：【待补充：投标总价】。",
		"",
		"<!--pagebreak-->",
		"",
		"## 1.1 报价表",
		"",
		"| 序号 | 项目 | 金额 |",
		"| --- | --- | --- |",
		"| 1 | 设备 | 100万 |",
		"| 2 | 服务 | 50万 |",
		"",
		"- 第一条要点",
		"1. 第一项",
		"1.5倍率不算列表",
		"",
		"[[img:a1|12|营业执照]]",
		"",
		"[[img:a1|8|同图复用]]",
		"[[img:missing|10|找不到的图]]",
	}, "\n"), func(id string) ([]byte, string, bool) {
		if id == "a1" {
			return png1, "png", true
		}
		return nil, "", false
	})

	parts := unzipParts(t, d.Build())
	for _, name := range []string{
		"[Content_Types].xml", "_rels/.rels", "word/document.xml",
		"word/_rels/document.xml.rels", "word/styles.xml", "word/settings.xml", "word/footer1.xml",
	} {
		if _, ok := parts[name]; !ok {
			t.Errorf("缺少部件 %s", name)
		}
	}
	if _, ok := parts["word/header1.xml"]; ok {
		t.Error("未设置页眉时不应有 header 部件")
	}

	doc := string(parts["word/document.xml"])
	if !strings.Contains(string(parts["word/settings.xml"]), "updateFields") {
		t.Error("settings.xml 缺 updateFields")
	}
	if !strings.Contains(doc, `TOC \o "1-3"`) {
		t.Error("document.xml 缺 TOC 域")
	}
	for i := 1; i <= 2; i++ {
		if !strings.Contains(doc, `w:val="Heading`+strconv.Itoa(i)+`"`) {
			t.Errorf("缺 Heading%d 样式引用", i)
		}
	}
	if !strings.Contains(doc, "<w:b/>") || !strings.Contains(doc, `w:val="FF0000"`) {
		t.Error("缺加粗/红色占位 run")
	}
	if !strings.Contains(doc, "<w:tbl>") || !strings.Contains(doc, "设备") {
		t.Error("缺表格")
	}
	mediaCount := 0
	for name := range parts {
		if strings.HasPrefix(name, "word/media/") {
			mediaCount++
		}
	}
	if mediaCount != 1 {
		t.Errorf("media 部件应为 1（同图去重），实际 %d", mediaCount)
	}
	if !bytes.Equal(png1, parts["word/media/rId10.png"]) {
		t.Error("图片字节不一致")
	}
	if !strings.Contains(doc, "未找到，请手动插入") {
		t.Error("缺图片缺失占位")
	}
	if !strings.Contains(doc, "图 1") || !strings.Contains(doc, "图 2") {
		t.Error("缺图注编号")
	}
	if !strings.Contains(doc, `w:type="page"`) {
		t.Error("缺换页符")
	}
	if !strings.Contains(string(parts["word/footer1.xml"]), "PAGE") {
		t.Error("页脚缺 PAGE 域")
	}
	if !strings.Contains(doc, "• ") {
		t.Error("缺列表前缀")
	}
	if !strings.Contains(doc, "1.5倍率不算列表") {
		t.Error("数字文本误判为列表")
	}
}

func TestHeaderAndCodeAndColorTable(t *testing.T) {
	d := NewDocxBuilder()
	d.SetHeader("智慧园区管理系统 V1.0")
	d.AddHeading("源程序", 1)
	for i := 0; i < 55; i++ {
		d.AddCodeParagraph("func main() { println(" + strconv.Itoa(i) + ") }")
	}
	d.AddCodeParagraph("")
	d.AddTableEx([][]string{
		{"风险等级", "条款"},
		{"高", "第八条 违约责任"},
		{"中", "第五条 付款"},
		{"低", "第十二条 通知"},
	}, map[string]string{"高": "C00000", "中": "D8722D", "低": "2E7D32"})

	parts := unzipParts(t, d.Build())
	hdr := string(parts["word/header1.xml"])
	if !strings.Contains(hdr, "智慧园区管理系统 V1.0") {
		t.Error("页眉文本缺失")
	}
	if !strings.Contains(string(parts["word/document.xml"]), `<w:headerReference w:type="default" r:id="rId4"/>`) {
		t.Error("缺 headerReference")
	}
	if !strings.Contains(string(parts["[Content_Types].xml"]), "header1.xml") {
		t.Error("缺 header Content_Types")
	}
	doc := string(parts["word/document.xml"])
	if !strings.Contains(doc, "Courier New") {
		t.Error("代码段缺等宽字体")
	}
	if !strings.Contains(doc, `w:val="C00000"`) || !strings.Contains(doc, `w:val="2E7D32"`) {
		t.Error("表格着色缺失")
	}
}

func TestParseHeadingLine(t *testing.T) {
	cases := []struct {
		in    string
		level int
		text  string
	}{
		{"# 一级", 1, "一级"},
		{"###三级", 3, "三级"},
		{"#### 四级 ####", 4, "四级 ####"},
	}
	for _, c := range cases {
		l, txt := parseHeadingLine(c.in)
		if l != c.level || txt != c.text {
			t.Errorf("parseHeadingLine(%q) = %d,%q want %d,%q", c.in, l, txt, c.level, c.text)
		}
	}
}

func TestParseListLine(t *testing.T) {
	cases := []struct {
		in     string
		prefix string
		isList bool
	}{
		{"- 要点", "• ", true},
		{"* 星号", "• ", true},
		{"1. 第一", "1. ", true},
		{"3、顿号", "3、 ", true},
		{"2）括号", "2） ", true},
		{"1.5倍率", "", false},
		{"正常段落", "", false},
	}
	for _, c := range cases {
		p, _, ok := parseListLine(c.in)
		if ok != c.isList || (ok && p != c.prefix) {
			t.Errorf("parseListLine(%q) = %q,%v want %q,%v", c.in, p, ok, c.prefix, c.isList)
		}
	}
}

func TestParseTableRow(t *testing.T) {
	cells := parseTableRow("| a \\| b | c |")
	if len(cells) != 2 || cells[0] != "a | b" || cells[1] != "c" {
		t.Errorf("parseTableRow 转义/切分错误: %v", cells)
	}
	if !isTableSepLine("| --- | :---: |") {
		t.Error("分隔行识别失败")
	}
	if isTableSepLine("| --- | x |") {
		t.Error("非分隔行误判")
	}
}

func TestImageEMU(t *testing.T) {
	cx, cy := imageEMU(1000, 500, true, 0)
	if cx != imgMaxWEMU || cy != imgMaxWEMU/2 {
		t.Errorf("宽高比计算错误: %d,%d", cx, cy)
	}
	cx, cy = imageEMU(100, 1000, true, 0)
	if cy != imgMaxHEMU || cx > imgMaxHEMU/10+1 {
		t.Errorf("高度截断错误: %d,%d", cx, cy)
	}
	cx, cy = imageEMU(0, 0, false, 12)
	if cx != int(12*emuPerCm) || cy != cx*3/4 {
		t.Errorf("默认比例错误: %d,%d", cx, cy)
	}
}

func TestXMLEscape(t *testing.T) {
	d := NewDocxBuilder()
	d.AddMarkdown("转义测试 <b> & \"引号\"", nil)
	parts := unzipParts(t, d.Build())
	if !strings.Contains(string(parts["word/document.xml"]), "&lt;b&gt; &amp; &quot;引号&quot;") {
		t.Error("XML 转义失败")
	}
}
