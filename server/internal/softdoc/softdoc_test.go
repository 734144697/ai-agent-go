package softdoc

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"

	"ai-agent-go/server/internal/docxgen"
)

/*
 * softdoc 单测：zip 解压与路径清洗（ZipSlip）、代码扫描过滤与排序、
 * 源程序文档 50 行/页与前后 30 页规则、LLM 画像/手册流水线（fake Llm）。
 */

func fakeLlmAnalyze() Llm {
	return fakeLlm{
		chatJSON: func(system, user string, out any) error {
			if p, ok := out.(*SoftwareProfile); ok {
				p.NameCandidates = []string{"智慧园区管理系统"}
				p.Category = "行业应用软件"
				p.Functions = []string{"用户管理", "设备监控", "数据报表"}
				p.TechFeatures = "本软件采用前后端分离架构……\n后端提供 RESTful 接口……"
				p.HardwareEnv = "Intel 酷睿 i5 及以上、8GB 内存"
				p.SoftwareEnv = "Ubuntu 22.04 / Go 1.22 / PostgreSQL 16"
				p.Language = "Go、JavaScript"
				p.Summary = "面向园区运营的一体化管理平台"
				return nil
			}
			return fmt.Errorf("未预期类型 %T", out)
		},
		chat: func(system, user string) string {
			return "## 一、软件概述\n\n本软件是……\n\n## 四、功能操作说明\n\n### 4.1 用户管理\n\n点击左侧导航……\n\n【请补充：用户管理界面截图】"
		},
	}
}

type fakeLlm struct {
	chatJSON func(system, user string, out any) error
	chat     func(system, user string) string
}

func (f fakeLlm) Chat(_ context.Context, system, user string, _ float64) (string, error) {
	return f.chat(system, user), nil
}

func (f fakeLlm) ChatJSON(_ context.Context, system, user string, out any) error {
	return f.chatJSON(system, user, out)
}

// buildTestZip 构造测试 zip（含路径清洗攻击条目）
func buildTestZip(t *testing.T) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	zw := zip.NewWriter(buf)
	files := map[string]string{
		"main.go":                   "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n",
		"internal/user/user.go":     "package user\n\nfunc Get() int { return 1 }\n",
		"node_modules/lib/index.js": "should be skipped\n",
		"app.min.js":                "var a=1;var b=2;\n",
		"README.md":                 "# 智慧园区管理系统\n\n园区一体化管理平台。\n",
		"go.mod":                    "module github.com/demo/park\n\ngo 1.22\n",
		"assets/logo.png":           "\x89PNG fake",
		"../../evil.txt":            "zip slip",
		"/abs/path.txt":             "abs path",
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractArchiveAndScan(t *testing.T) {
	files, err := ExtractArchive("code.zip", buildTestZip(t))
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]bool{}
	for _, f := range files {
		byPath[f.Path] = true
		if strings.HasPrefix(f.Path, "../") || strings.HasPrefix(f.Path, "/") {
			t.Errorf("ZipSlip 路径未清洗: %s", f.Path)
		}
	}
	if byPath["node_modules/lib/index.js"] {
		t.Error("目录黑名单未生效")
	}
	if !byPath["main.go"] || !byPath["README.md"] {
		t.Errorf("正常文件缺失: %v", byPath)
	}

	scan := ScanFiles("code", files)
	if scan.TotalLines == 0 || len(scan.Files) == 0 {
		t.Fatalf("扫描结果为空: %+v", scan)
	}
	// minified 被剔除、node_modules 被剔除 → 只有 2 个 go 文件
	if len(scan.Files) != 2 {
		t.Errorf("代码文件应为 2（过滤后），得到 %d: %v", len(scan.Files), scan.Files)
	}
	// 入口 main.go 排最前
	if scan.Files[0].Path != "main.go" {
		t.Errorf("入口文件应排最前，得到 %s", scan.Files[0].Path)
	}
	if len(scan.MainFiles) != 1 || scan.MainFiles[0] != "main.go" {
		t.Errorf("入口识别错误: %v", scan.MainFiles)
	}
	// manifest 收集
	found := false
	for _, m := range scan.Manifests {
		if m.Path == "README.md" || m.Path == "go.mod" {
			found = true
		}
	}
	if !found {
		t.Errorf("manifest 未收集: %+v", scan.Manifests)
	}
	// png 不算代码
	if _, ok := scan.Languages[".png"]; ok {
		t.Error("png 不应计入语言分布")
	}

	// 不支持的格式
	if _, err := ExtractArchive("x.rar", []byte("xx")); err == nil {
		t.Error("rar 应报错")
	}
}

func TestBuildSourceDocRules(t *testing.T) {
	// 构造 4000 行代码（40 个文件 × 100 行）
	var files []ScannedFile
	for i := 0; i < 40; i++ {
		var b strings.Builder
		for j := 0; j < 100; j++ {
			fmt.Fprintf(&b, "// file %d line %d some code here with 中文注释\n", i, j)
		}
		files = append(files, ScannedFile{Path: fmt.Sprintf("src/mod%02d/file.go", i), Data: []byte(b.String())})
	}
	files = append(files, ScannedFile{Path: "main.go", Data: []byte("package main\n\nfunc main() {}\n")})
	scan := ScanFiles("root", files)
	if scan.TotalLines < 4000 {
		t.Fatalf("行数统计错误: %d", scan.TotalLines)
	}

	docx, pages, lines := BuildSourceDoc(files, scan, "测试软件", "V1.0")
	if lines != srcMaxLines {
		t.Errorf("超过 3000 行应取前1500+后1500，得到 %d", lines)
	}
	wantPages := (srcMaxLines + srcLinesPerPage - 1) / srcLinesPerPage
	if pages != wantPages {
		t.Errorf("页数应为 %d，得到 %d", wantPages, pages)
	}
	if len(docx) == 0 {
		t.Fatal("docx 为空")
	}

	// 小代码库：全量收录，无省略
	small := []ScannedFile{{Path: "main.go", Data: []byte("package main\n\nfunc main() {\n\tprintln(1)\n}\n")}}
	scan2 := ScanFiles("root", small)
	_, pages2, lines2 := BuildSourceDoc(small, scan2, "测试软件", "V1.0")
	if lines2 != 5 || pages2 != 1 {
		t.Errorf("小库应全量收录: lines=%d pages=%d", lines2, pages2)
	}
}

func TestBuildSourceDocContent(t *testing.T) {
	files := []ScannedFile{{Path: "main.go", Data: []byte("package main\nfunc main() {}\n")}}
	scan := ScanFiles("r", files)
	docx := mustDocx(t, files, scan)
	parts := unzipDocx(t, docx)
	doc := string(parts["word/document.xml"])
	if !strings.Contains(doc, "package main") {
		t.Error("代码内容缺失")
	}
	if !strings.Contains(doc, "func main() {}") {
		t.Error("代码行缺失（XML 转义可能破坏内容）")
	}
	if !strings.Contains(string(parts["word/header1.xml"]), "测试软件") {
		t.Error("页眉缺软件名")
	}
	if !strings.Contains(doc, "Courier New") {
		t.Error("代码段缺等宽字体")
	}
	// 51 行 → 2 页（有换页符）
	var b strings.Builder
	for i := 0; i < 51; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	files2 := []ScannedFile{{Path: "a.go", Data: []byte(b.String())}}
	scan2 := ScanFiles("r", files2)
	docx2 := mustDocx(t, files2, scan2)
	if got := strings.Count(string(unzipDocx(t, docx2)["word/document.xml"]), `w:type="page"`); got != 1 {
		t.Errorf("51 行应有 1 个换页符，得到 %d", got)
	}
}

func TestAnalyzeAndManual(t *testing.T) {
	files, _ := ExtractArchive("code.zip", buildTestZip(t))
	scan := ScanFiles("code", files)

	profile, err := AnalyzeSoftware(context.Background(), fakeLlmAnalyze(), scan, "")
	if err != nil {
		t.Fatal(err)
	}
	if profile.NameCandidates[0] != "智慧园区管理系统" || len(profile.Functions) != 3 {
		t.Errorf("画像解析错误: %+v", profile)
	}

	// 用户指定名优先
	profile2, err := AnalyzeSoftware(context.Background(), fakeLlmAnalyze(), scan, "我的定制系统")
	if err != nil {
		t.Fatal(err)
	}
	if profile2.NameCandidates[0] != "我的定制系统" {
		t.Errorf("用户名称应置顶: %v", profile2.NameCandidates)
	}

	// 手册生成 + 占位扫描
	info := &CopyrightInfo{SoftwareName: "测试系统", Version: "V1.0"}
	md, err := GenerateManualMarkdown(context.Background(), fakeLlmAnalyze(), profile, info, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(md, "### 4.1 用户管理") {
		t.Errorf("手册内容异常: %s", md)
	}
	ph := ScanPlaceholders(md)
	if len(ph) == 0 || !strings.Contains(ph[0], "截图") {
		t.Errorf("无截图时应有待补占位: %v", ph)
	}

	// 手册渲染（无截图 → 红字占位段落）
	docx := BuildManualDoc(md, nil, "测试系统", "V1.0")
	parts := unzipDocx(t, docx)
	doc := string(parts["word/document.xml"])
	if !strings.Contains(doc, "FF0000") {
		t.Error("手册应含红字占位")
	}
	if !strings.Contains(doc, `TOC \o "1-3"`) {
		t.Error("手册缺目录域")
	}
}

func TestBuildForm(t *testing.T) {
	info := &CopyrightInfo{
		SoftwareName: "测试系统", Version: "V1.0", Holder: "某科技有限公司",
		CompletionDate: "2026-01-15", SourceLines: 12345,
		Language: "Go", DevMode: "独立开发", Category: "行业应用软件",
		HardwareEnv: "i5/8GB", SoftwareEnv: "Ubuntu/Go/PG",
		Functions: "本软件面向……\n主要功能包括……",
	}
	docx := BuildForm(info)
	doc := string(unzipDocx(t, docx)["word/document.xml"])
	for _, want := range []string{"计算机软件著作权登记申请表", "某科技有限公司", "12345 行", "独立开发", "本软件面向"} {
		if !strings.Contains(doc, want) {
			t.Errorf("申请表缺 %q", want)
		}
	}
	// 缺字段 → 红字占位
	empty := &CopyrightInfo{Version: "V1.0", SourceLines: 100}
	doc2 := string(unzipDocx(t, BuildForm(empty))["word/document.xml"])
	if !strings.Contains(doc2, "待补充") || !strings.Contains(doc2, "FF0000") {
		t.Error("缺字段应红字占位")
	}
}

// ---------- 测试辅助 ----------

func mustDocx(t *testing.T, files []ScannedFile, scan *CodeScan) []byte {
	t.Helper()
	docx, _, _ := BuildSourceDoc(files, scan, "测试软件", "V1.0")
	if len(docx) == 0 {
		t.Fatal("docx 为空")
	}
	return docx
}

func unzipDocx(t *testing.T, docx []byte) map[string][]byte {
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

var _ = docxgen.ImageResolver(nil) // 保持 docxgen 引用（BuildManualDoc 签名）
