package softdoc

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"

	"ai-agent-go/server/internal/docxgen"
)

// TestEndToEndDocs 贴近真实代码库的三件套端到端回归：扫描/规则/渲染全链路
func TestGenerateSampleDocs(t *testing.T) {
	// 构造 3500 行的代码库 zip
	buf := &bytes.Buffer{}
	zw := zip.NewWriter(buf)
	w1, _ := zw.Create("main.go")
	w1.Write([]byte("package main\n\nimport \"fmt\"\n\n// 智慧园区管理系统入口\nfunc main() {\n\tfmt.Println(\"park system\")\n}\n"))
	w2, _ := zw.Create("README.md")
	w2.Write([]byte("# 智慧园区综合管理系统\n\n面向园区运营的一体化管理平台，含设备监控、能耗分析、访客管理。\n"))
	for i := 0; i < 18; i++ {
		w, _ := zw.Create(fmt.Sprintf("internal/mod%02d/service.go", i))
		var b strings.Builder
		b.WriteString("package mod\n\n")
		for j := 0; j < 200; j++ {
			fmt.Fprintf(&b, "func F%d() int { return %d } // 业务逻辑 %d\n", j, j, j)
		}
		w.Write([]byte(b.String()))
	}
	zw.Close()

	files, err := ExtractArchive("code.zip", buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	scan := ScanFiles("code", files)
	if scan.TotalLines < 3000 {
		t.Fatalf("行数异常: %d", scan.TotalLines)
	}

	// 三件套
	info := &CopyrightInfo{
		SoftwareName: "智慧园区综合管理系统", ShortName: "园区系统", Version: "V1.0",
		Holder: "某科技有限公司", CompletionDate: "2026-06-30",
		DevMode: "独立开发", Category: "行业应用软件",
		HardwareEnv: "Intel 酷睿 i5 及以上 / 8GB 内存", SoftwareEnv: "Ubuntu 22.04 / Go 1.22 / PostgreSQL 16",
		Language: "Go", SourceLines: scan.TotalLines,
		Functions: "本软件是面向园区运营的一体化管理平台，采用前后端分离架构。\n主要功能包括设备物联监控、能耗统计分析、访客与门禁管理、工单派发。\n技术上采用 Go 微服务后端与 RESTful 接口，支持国产化环境部署。",
	}
	form := BuildForm(info)
	src, pages, lines := BuildSourceDoc(files, scan, info.SoftwareName, info.Version)
	if lines != srcMaxLines || pages != 60 {
		t.Fatalf("源程序规则错误: lines=%d pages=%d", lines, pages)
	}
	manualMd := "## 一、软件概述\n\n本软件面向园区运营方……\n\n## 四、功能操作说明\n\n### 4.1 设备监控\n\n点击左侧导航【设备监控】……\n\n【请补充：设备监控界面截图】"
	manual := BuildManualDoc(manualMd, nil, info.SoftwareName+"　V1.0", "用户手册")

	if len(form) == 0 || len(src) == 0 || len(manual) == 0 {
		t.Fatal("三件套任一为空")
	}
	// 申请表关键内容
	if got := string(unzipDocx(t, form)["word/document.xml"]); !strings.Contains(got, "智慧园区综合管理系统") {
		t.Error("申请表缺软件名")
	}
	// 源程序：页眉 + 等宽 + 3000 行
	srcParts := unzipDocx(t, src)
	if !strings.Contains(string(srcParts["word/header1.xml"]), "智慧园区综合管理系统") {
		t.Error("源程序页眉缺软件名")
	}
	if n := strings.Count(string(srcParts["word/document.xml"]), `<w:p><w:pPr><w:spacing w:before="0" w:after="0"`); n != srcMaxLines {
		t.Errorf("代码行应为 %d，得到 %d", srcMaxLines, n)
	}
	_ = docxgen.ImageResolver(nil)
}
