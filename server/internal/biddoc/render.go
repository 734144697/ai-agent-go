package biddoc

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"ai-agent-go/server/internal/docxgen"
)

/*
 * render.go：章节草稿 → 全文 markdown → docx 字节，以及给 AI 的结果摘要。
 *
 * 汇总规则：
 *   - 章节按大纲标题层级写入（草稿内部标题降级：inner 相对标题 + sectionLevel - 1）；
 *   - 自动追加附录：评分标准响应对照表（机械生成）、技术要求偏离表；
 *   - 扫描【待补充…】占位与未覆盖评分项，汇总进 WriteResult。
 */

// imgMarkerRe 图片标记（用于统计与校验）
var imgMarkerRe = regexp.MustCompile(`\[\[img:([^|\]]+)(?:\|([0-9.]+))?(?:\|([^\]]*))?\]\]`)

// placeholderRe 【待补充…】占位
var placeholderRe = regexp.MustCompile(`【[^】]*】`)

// RenderDoc 渲染整本标书：返回 docx 字节与 WriteResult。
// resolver 提供图片原件字节；outputName 仅用于 WriteResult 记录。
func RenderDoc(a *Analysis, drafts []SectionDraft, resolver docxgen.ImageResolver, outputPath string) (*WriteResult, []byte) {
	// ① 全文 markdown（含附录）
	md := AssembleMarkdown(a, drafts)

	// ② docx
	b := docxgen.NewDocxBuilder()
	b.Cover(a.ProjectName, "投　标　文　件", "投标人：【待填写：投标人全称（加盖公章）】", "")
	b.TOC()
	b.AddMarkdown(md, resolver)
	docx := b.Build()

	// ③ 结果统计
	res := &WriteResult{
		OutputPath: outputPath,
		Markdown:   md,
	}
	for _, d := range drafts {
		res.Sections = append(res.Sections, d.Section.Title)
		res.TotalChars += len([]rune(d.Markdown))
	}
	res.ImagesUsed = collectImagesUsed(md)
	res.Placeholders = collectPlaceholders(md, a)
	res.Uncovered = uncoveredScoring(a, drafts)
	return res, docx
}

// AssembleMarkdown 汇总全文 markdown（标题层级 + 附录）
func AssembleMarkdown(a *Analysis, drafts []SectionDraft) string {
	var b strings.Builder
	for _, d := range drafts {
		fprintf(&b, "%s %s\n\n", strings.Repeat("#", clamp(d.Section.Level, 1, 4)), d.Section.Title)
		body := rebaseHeadings(d.Markdown, d.Section.Level)
		b.WriteString(strings.TrimSpace(body))
		b.WriteString("\n\n")
	}

	// 附录一：评分标准响应对照表
	if len(a.Scoring) > 0 {
		b.WriteString("# 附录一　评分标准响应对照表\n\n")
		rows := [][]string{{"序号", "评分项", "分值", "响应章节", "响应要点"}}
		covered := scoringCoverage(a, drafts)
		for i, s := range a.Scoring {
			secs, ok := covered[s.ID]
			resp := "见对应章节"
			if ok {
				resp = strings.Join(secs, "、")
			}
			criteria := s.Criteria
			if criteria == "" {
				criteria = s.Item
			}
			rows = append(rows, []string{fmt.Sprint(i + 1), s.Item, s.Score, resp, clipRunes(criteria, 120)})
		}
		b.WriteString(markdownTable(rows))
		b.WriteString("\n\n")
	}

	// 附录二：技术要求偏离表（默认完全响应，投标人复核）
	if len(a.TechnicalReqs) > 0 {
		b.WriteString("# 附录二　技术要求响应/偏离表\n\n")
		rows := [][]string{{"序号", "招标要求", "投标响应", "偏离说明"}}
		for i, r := range a.TechnicalReqs {
			rows = append(rows, []string{
				fmt.Sprint(i + 1), clipRunes(r.Text, 200), "完全响应", "无偏离",
			})
		}
		b.WriteString(markdownTable(rows))
		b.WriteString("\n\n")
	}

	// 附录三：待补充事项汇总（用户交付清单）
	if placeholders := collectPlacemarksFromDrafts(drafts, a); len(placeholders) > 0 {
		b.WriteString("# 附录三　待投标人补充/复核事项\n\n")
		b.WriteString("以下事项需要投标人补充信息或打印后手工处理（正文中以红字标出）：\n\n")
		seen := map[string]bool{}
		for _, p := range placeholders {
			if seen[p] {
				continue
			}
			seen[p] = true
			b.WriteString("- " + p + "\n")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// rebaseHeadings 草稿内部标题重定级：inner（##=第一子级）→ sectionLevel + inner - 1
func rebaseHeadings(md string, sectionLevel int) string {
	lines := strings.Split(md, "\n")
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "#") {
			continue
		}
		inner := 0
		for inner < len(t) && t[inner] == '#' {
			inner++
		}
		if inner >= len(t) || (t[inner] != ' ' && !isCJKHead(t[inner])) {
			continue
		}
		abs := sectionLevel + inner - 1
		if abs < 1 {
			abs = 1
		}
		if abs > 4 {
			abs = 4
		}
		lines[i] = strings.Repeat("#", abs) + " " + strings.TrimLeft(t[inner:], " ")
	}
	return strings.Join(lines, "\n")
}

func isCJKHead(b byte) bool { return b >= 0x80 }

// markdownTable 生成 GFM 表格
func markdownTable(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	writeRow := func(cells []string) {
		b.WriteString("|")
		for _, c := range cells {
			c = strings.ReplaceAll(c, "|", "\\|")
			c = strings.ReplaceAll(c, "\n", " ")
			b.WriteString(" " + strings.TrimSpace(c) + " |")
		}
		b.WriteString("\n")
	}
	writeRow(rows[0])
	b.WriteString("|")
	for range rows[0] {
		b.WriteString(" --- |")
	}
	b.WriteString("\n")
	for _, r := range rows[1:] {
		row := r
		if len(row) < len(rows[0]) {
			row = append(append([]string{}, row...), make([]string, len(rows[0])-len(row))...)
		}
		writeRow(row)
	}
	return b.String()
}

// scoringCoverage 评分项 → 覆盖章节标题
func scoringCoverage(a *Analysis, drafts []SectionDraft) map[string][]string {
	out := map[string][]string{}
	// 大纲映射优先（含被覆盖大纲的章节，drafts 即最终章节集）
	for _, d := range drafts {
		for _, sid := range d.Section.ScoringIDs {
			out[sid] = append(out[sid], d.Section.Title)
		}
	}
	return out
}

// uncoveredScoring 未被任何章节覆盖的评分项（丢分预警）
func uncoveredScoring(a *Analysis, drafts []SectionDraft) []string {
	if len(a.Scoring) == 0 {
		return nil
	}
	covered := scoringCoverage(a, drafts)
	var out []string
	for _, s := range a.Scoring {
		if len(covered[s.ID]) == 0 {
			out = append(out, fmt.Sprintf("%s（%s分）", s.Item, s.Score))
		}
	}
	return out
}

// collectImagesUsed 正文中实际引用的图片
func collectImagesUsed(md string) []string {
	var out []string
	for _, m := range imgMarkerRe.FindAllStringSubmatch(md, -1) {
		out = append(out, strings.TrimSpace(m[1]))
	}
	// 去重保序
	seen := map[string]bool{}
	dedup := out[:0]
	for _, id := range out {
		if !seen[id] {
			seen[id] = true
			dedup = append(dedup, id)
		}
	}
	return dedup
}

// collectPlaceholders 全文占位扫描（含分析阶段的缺失清单）
func collectPlaceholders(md string, a *Analysis) []string {
	var out []string
	for _, m := range placeholderRe.FindAllString(md, -1) {
		out = append(out, m)
	}
	out = append(out, a.Missing...)
	return dedupSorted(out)
}

// collectPlacemarksFromDrafts 附录三素材：草稿占位 + 分析缺失清单
func collectPlacemarksFromDrafts(drafts []SectionDraft, a *Analysis) []string {
	var out []string
	for _, d := range drafts {
		for _, m := range placeholderRe.FindAllString(d.Markdown, -1) {
			out = append(out, m)
		}
	}
	out = append(out, a.Missing...)
	return dedupSorted(out)
}

func dedupSorted(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// FormatAnalyzeResult analyze_tender 给 AI 的结果摘要文本
func FormatAnalyzeResult(a *Analysis, analysisPath string, assetCount int) string {
	var b strings.Builder
	b.WriteString("【招标文件分析完成】\n")
	fprintf(&b, "是否检出招标文件：%s\n", boolCn(a.IsTender))
	if a.ProjectName != "" {
		fprintf(&b, "项目名称：%s\n", a.ProjectName)
	}
	if a.TenderNo != "" {
		fprintf(&b, "招标编号：%s\n", a.TenderNo)
	}
	if a.Purchaser != "" {
		fprintf(&b, "招标人：%s\n", a.Purchaser)
	}
	if a.Budget != "" {
		fprintf(&b, "预算/限价：%s\n", a.Budget)
	}
	if a.Deadline != "" {
		fprintf(&b, "投标截止：%s\n", a.Deadline)
	}
	fprintf(&b, "抽取要求：资格 %d 条｜技术 %d 条｜商务 %d 条｜评分项 %d 条｜格式 %d 条｜废标条款 %d 条\n",
		len(a.Qualifications), len(a.TechnicalReqs), len(a.CommercialReqs),
		len(a.Scoring), len(a.FormatReqs), len(a.Disqualifiers))
	if a.Overview != "" {
		fprintf(&b, "项目概况：%s\n", clipRunes(a.Overview, 300))
	}
	if assetCount > 0 {
		fprintf(&b, "附件图片资产：%d 张（已编目，撰写时自动嵌入）\n", assetCount)
	}
	if len(a.Outline) > 0 {
		b.WriteString("\n拟定标书大纲：\n")
		for _, s := range a.Outline {
			fprintf(&b, "%s%s（约%d字）\n", strings.Repeat("　", s.Level), s.Title, s.TargetWords)
		}
	}
	if len(a.Missing) > 0 {
		b.WriteString("\n需要投标人补充的材料/信息：\n")
		for i, m := range a.Missing {
			fprintf(&b, "%d. %s\n", i+1, m)
		}
	}
	if len(a.Disqualifiers) > 0 {
		b.WriteString("\n废标红线（已规避，提醒用户注意）：\n")
		for _, d := range a.Disqualifiers {
			fprintf(&b, "- %s\n", clipRunes(d, 120))
		}
	}
	fprintf(&b, "\n分析详情已存：%s（后续 write_bid_document 会自动读取）\n", analysisPath)
	if !a.IsTender {
		b.WriteString("\n注意：未检出招标文件特征，以上为素材文档总结；如用户传错了文件请提示重新上传招标文件。\n")
	}
	return b.String()
}

// FormatWritePlan write 两步确认的预览文本
func FormatWritePlan(p *WritePlan) string {
	var b strings.Builder
	b.WriteString("【标书生成计划（未执行）】\n")
	fprintf(&b, "项目：%s\n", orEmpty(p.ProjectName))
	fprintf(&b, "章节数：%d（预计 3-8 分钟，逐章检索知识库素材并撰写）\n", len(p.Sections))
	fprintf(&b, "可用图片：附件 %d 张｜知识库检索随章节自动命中\n", p.FileImages)
	for _, s := range p.Sections {
		fprintf(&b, "%s%s（约%d字）\n", strings.Repeat("　", clamp(s.Level, 1, 3)), s.Title, s.TargetWords)
	}
	if len(p.Missing) > 0 {
		b.WriteString("\n开始前建议先向用户确认待补材料（也可直接生成，占位处会红字标出）：\n")
		for i, m := range p.Missing {
			fprintf(&b, "%d. %s\n", i+1, m)
		}
	}
	b.WriteString("\n把以上计划复述给用户确认后，带 confirm=true 重新调用本工具开始生成。\n")
	return b.String()
}

// FormatWriteResult write 完成后给 AI 的结果文本
func FormatWriteResult(r *WriteResult) string {
	var b strings.Builder
	b.WriteString("【标书生成完成】\n")
	fprintf(&b, "产物：%s（已作为文件卡片提供给用户下载）\n", r.OutputPath)
	fprintf(&b, "章节 %d 个，正文约 %d 字。\n", len(r.Sections), r.TotalChars)
	if len(r.ImagesUsed) > 0 {
		fprintf(&b, "嵌入图片 %d 张。\n", len(r.ImagesUsed))
	}
	if len(r.Uncovered) > 0 {
		b.WriteString("\n⚠ 以下评分项未找到覆盖章节（建议调整大纲重新生成或手动补充）：\n")
		for _, u := range r.Uncovered {
			fprintf(&b, "- %s\n", u)
		}
	}
	if len(r.Placeholders) > 0 {
		fprintf(&b, "\n需要用户补充/复核 %d 处（正文中红字标出，附录三已汇总）：\n", len(r.Placeholders))
		for i, p := range r.Placeholders {
			if i >= 10 {
				fprintf(&b, "…等共 %d 处\n", len(r.Placeholders))
				break
			}
			fprintf(&b, "- %s\n", clipRunes(p, 80))
		}
	}
	b.WriteString("\n请提醒用户：报价等占位需手工填写；打印后签字盖章装订前对照招标文件格式要求复核一遍。\n")
	return b.String()
}

func boolCn(b bool) string {
	if b {
		return "是"
	}
	return "否"
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
