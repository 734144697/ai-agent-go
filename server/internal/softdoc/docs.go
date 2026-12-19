package softdoc

import (
	"fmt"
	"regexp"
	"strings"

	"ai-agent-go/server/internal/docxgen"
)

/*
 * docs.go：软著三件套组装。
 *
 *   申请表   ——表格式（基本信息/开发环境）+ 功能与技术特点正文；
 *   源程序   ——版权保护中心格式：每页 50 行、页眉软件名+版本号、
 *              超过 3000 行取前 1500 + 后 1500 行（前30页+后30页规则）；
 *   用户手册 ——LLM markdown + 截图嵌入（docxgen 渲染）。
 */

// 源程序文档规则常量
const (
	srcLinesPerPage = 50   // 每页 50 行
	srcMaxLines     = 3000 // 全量上限（前30页+后30页）
	srcHalfLines    = 1500
)

var placeholderScanRe = regexp.MustCompile(`【[^】]*】`)

// BuildForm 申请表 docx
func BuildForm(info *CopyrightInfo) []byte {
	b := docxgen.NewDocxBuilder()
	b.AddHeading("计算机软件著作权登记申请表", 1)

	or := func(s, ph string) string {
		if strings.TrimSpace(s) != "" {
			return s
		}
		return "【待补充：" + ph + "】"
	}
	publish := "未发表"
	if strings.TrimSpace(info.PublishDate) != "" {
		publish = info.PublishDate
	}
	b.AddHeading("一、软件基本信息", 2)
	b.AddTable([][]string{
		{"项目", "内容"},
		{"软件全称", or(info.SoftwareName, "软件全称（建议以“软件/系统/平台”结尾）")},
		{"软件简称", or(info.ShortName, "无")},
		{"版本号", or(info.Version, "版本号（如 V1.0）")},
		{"著作权人", or(info.Holder, "著作权人全称（与营业执照一致）")},
		{"开发完成日期", or(info.CompletionDate, "开发完成日期")},
		{"首次发表日期", publish},
		{"开发方式", or(info.DevMode, "开发方式（独立/合作/委托/下达任务）")},
		{"软件分类", or(info.Category, "软件分类")},
	})

	b.AddHeading("二、开发环境", 2)
	b.AddTable([][]string{
		{"项目", "内容"},
		{"开发的硬件环境", or(info.HardwareEnv, "硬件环境")},
		{"开发的软件环境", or(info.SoftwareEnv, "操作系统/开发工具/数据库")},
		{"编程语言", or(info.Language, "编程语言")},
		{"源程序量", fmt.Sprintf("%d 行", info.SourceLines)},
	})

	b.AddHeading("三、软件功能和技术特点说明", 2)
	features := strings.TrimSpace(info.Functions)
	if features == "" {
		features = "【待补充：软件功能和技术特点说明】"
	}
	for _, para := range strings.Split(features, "\n") {
		if strings.TrimSpace(para) != "" {
			b.AddParagraph(para)
		}
	}

	b.AddParagraph("声明：本申请表所填内容真实有效，如有不实，由申请人承担相应法律责任。")
	return b.Build()
}

// BuildSourceDoc 源程序文档 docx。
// 返回 docx 字节与（页数、收录行数）。files 为全部扫描文件（按 scan.Files 顺序取内容）。
func BuildSourceDoc(files []ScannedFile, scan *CodeScan, name, version string) ([]byte, int, int) {
	byPath := map[string][]byte{}
	for _, f := range files {
		byPath[f.Path] = f.Data
	}

	// 按 scan.Files 顺序（入口优先）拼接代码行
	var lines []string
	for _, cf := range scan.Files {
		data, ok := byPath[cf.Path]
		if !ok {
			continue
		}
		text := strings.TrimRight(decodeText(data), "\n\r")
		for _, ln := range strings.Split(text, "\n") {
			lines = append(lines, strings.TrimRight(ln, "\r"))
		}
	}
	if len(lines) == 0 {
		return nil, 0, 0
	}

	// 前30页+后30页规则
	included := lines
	omitted := 0
	if len(lines) > srcMaxLines {
		included = append(append([]string{}, lines[:srcHalfLines]...), lines[len(lines)-srcHalfLines:]...)
		omitted = len(lines) - srcMaxLines
	}

	b := docxgen.NewDocxBuilder()
	b.SetHeader(strings.TrimSpace(name) + "　" + strings.TrimSpace(version))
	count := 0
	for i, ln := range included {
		if omitted > 0 && i == srcHalfLines {
			// 前后 30 页拼接处的省略说明（不占行数）
			b.AddParagraph(fmt.Sprintf("……（中间 %d 行省略，仅提交前 30 页与后 30 页源程序）……", omitted))
		}
		b.AddCodeParagraph(ln)
		count++
		if count%srcLinesPerPage == 0 && i < len(included)-1 {
			b.AddPageBreak()
		}
	}
	pages := (count + srcLinesPerPage - 1) / srcLinesPerPage
	return b.Build(), pages, count
}

// BuildManualDoc 用户手册 docx（markdown + 截图）
func BuildManualDoc(md string, resolver docxgen.ImageResolver, name, version string) []byte {
	b := docxgen.NewDocxBuilder()
	b.Cover(name+"　"+version, "用 户 手 册", "", "")
	b.TOC()
	b.AddMarkdown(md, resolver)
	return b.Build()
}

// ScanPlaceholders 扫描手册中的占位（待补截图等）
func ScanPlaceholders(md string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range placeholderScanRe.FindAllString(md, -1) {
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}

// FormatPlan 两步确认的计划文本（给 AI 复述给用户）
func FormatPlan(p *CopyrightPlan) string {
	var b strings.Builder
	b.WriteString("【软著材料生成计划（未执行）】\n")
	fprintf(&b, "代码规模：%d 个代码文件、%d 行\n", p.FileCount, p.TotalLines)
	if len(p.Languages) > 0 {
		b.WriteString("语言分布：")
		first := true
		for ext, lines := range p.Languages {
			if !first {
				b.WriteString("、")
			}
			first = false
			fprintf(&b, "%s %d 行", codeExts[ext], lines)
		}
		b.WriteString("\n")
	}
	if len(p.NameCandidates) > 0 && p.NameCandidates[0] != "" {
		fprintf(&b, "软件名称候选：%s\n", strings.Join(p.NameCandidates, " / "))
	}
	fprintf(&b, "界面截图：%d 张\n", p.Shots)
	b.WriteString("将生成三件材料：①登记申请表 ②源程序文档（每页50行、页眉软件名+版本号" +
		"（超3000行按前30页+后30页提交））③用户手册（含截图嵌入）\n")
	if len(p.Missing) > 0 {
		b.WriteString("\n开始前请向用户确认以下信息（也可直接生成，表中红字占位）：\n")
		for i, m := range p.Missing {
			fprintf(&b, "%d. %s\n", i+1, m)
		}
	}
	b.WriteString("\n把计划复述给用户确认后，带 confirm=true 重新调用开始生成。\n")
	return b.String()
}

// FormatResult 生成完成的结果文本
func FormatResult(r *CopyrightResult) string {
	var b strings.Builder
	b.WriteString("【软著材料生成完成】\n")
	fprintf(&b, "① 登记申请表：%s\n", r.FormPath)
	fprintf(&b, "② 源程序文档：%s（%d 页，收录 %d 行源代码，每页50行、页眉含软件名与版本号）\n",
		r.SourcePath, r.SourcePages, r.SourceLinesIncluded)
	fprintf(&b, "③ 用户手册：%s\n", r.ManualPath)
	fprintf(&b, "以上文件已作为文件卡片提供给用户下载。\n")
	if len(r.Placeholders) > 0 {
		fprintf(&b, "\n需补充 %d 处（文档中红字标出）：\n", len(r.Placeholders))
		for i, p := range r.Placeholders {
			if i >= 8 {
				fprintf(&b, "…共 %d 处\n", len(r.Placeholders))
				break
			}
			fprintf(&b, "- %s\n", p)
		}
		b.WriteString("（截图补充后重新生成手册即可）\n")
	}
	b.WriteString("\n提醒用户：著作权人/日期等红字段填齐后，连同营业执照副本、身份证明按版权保护中心或代理机构要求提交；")
	b.WriteString("首次申请建议同步核对该类软件的官方最新材料清单。\n")
	return b.String()
}
