package legal

import (
	"fmt"
	"strings"
	"time"

	"ai-agent-go/server/internal/docxgen"
)

/*
 * render.go：合同审查报告（docxgen 组装）+ 给 AI 的聊天摘要。
 *
 * 报告结构：封面 → 基本信息 → 整体评估（结论/谈判优先级）→ 风险清单总表（等级着色）→
 * 逐条详情（原文→分析→修改建议）→ 缺失条款 → 签约前检查清单 → 免责声明。
 */

// riskColors 风险等级 → 文字颜色（表格着色）
var riskColors = map[string]string{
	"高": "C00000",
	"中": "D8722D",
	"低": "2E7D32",
}

// RenderReport 渲染审查报告 docx
func RenderReport(r *ReviewResult, outputPath string) []byte {
	b := docxgen.NewDocxBuilder()

	contractLabel := r.Info.ContractName
	if contractLabel == "" && len(r.Files) > 0 {
		contractLabel = r.Files[0]
	}
	b.Cover("合同审查报告", clipStr(strings.TrimSpace(contractLabel), 40),
		"审查立场："+PositionCn(r.Position), time.Now().Format("2006 年 01 月 02 日"))

	// 一、基本信息与审查范围
	b.AddHeading("一、基本信息", 1)
	rows := [][]string{{"项目", "内容"}}
	addRow := func(k, v string) {
		if strings.TrimSpace(v) == "" {
			v = "（未注明）"
		}
		rows = append(rows, []string{k, v})
	}
	addRow("合同名称", r.Info.ContractName)
	addRow("合同类型", r.Info.ContractType)
	addRow("甲方", r.Info.PartyA)
	addRow("乙方", r.Info.PartyB)
	addRow("合同金额", r.Info.Amount)
	addRow("合同期限", r.Info.Term)
	addRow("签署日期", r.Info.SignDate)
	addRow("审查立场", PositionCn(r.Position))
	if len(r.Files) > 0 {
		addRow("审查文件", strings.Join(r.Files, "、"))
	}
	b.AddTable(rows)

	// 二、整体评估
	b.AddHeading("二、整体评估", 1)
	if r.Assessment != nil {
		overall := RiskCn("")
		overall = r.Assessment.OverallRisk
		b.AddParagraph("**整体风险等级：" + overall + "**　" +
			fmt.Sprintf("（高风险 %d 条｜中风险 %d 条｜低风险 %d 条｜缺失条款 %d 项）",
				r.HighCount(), r.MediumCount(), len(r.Findings)-r.HighCount()-r.MediumCount(), len(r.Missing)))
		for _, para := range strings.Split(strings.TrimSpace(r.Assessment.Conclusion), "\n") {
			if strings.TrimSpace(para) != "" {
				b.AddParagraph(para)
			}
		}
		if len(r.Assessment.Priorities) > 0 {
			b.AddHeading("谈判优先事项", 2)
			for i, p := range r.Assessment.Priorities {
				b.AddListParagraph(fmt.Sprintf("%d. ", i+1), p)
			}
		}
	}

	// 三、风险条款清单（等级着色）
	if len(r.Findings) > 0 {
		b.AddHeading("三、风险条款清单", 1)
		list := [][]string{{"等级", "条款", "分类", "问题摘要", "页码"}}
		for _, f := range r.Findings {
			page := f.Page
			if page == "" {
				page = "—"
			}
			list = append(list, []string{RiskCn(f.Risk), clipStr(f.Clause, 30), f.Category, clipStr(f.Issue, 80), page})
		}
		b.AddTableEx(list, riskColors)
	}

	// 四、逐条风险详情
	if len(r.Findings) > 0 {
		b.AddHeading("四、逐条风险详情与修改建议", 1)
		for i, f := range r.Findings {
			head := fmt.Sprintf("【%s风险】%s", RiskCn(f.Risk), clipStr(f.Clause, 50))
			if f.Page != "" {
				head += fmt.Sprintf("（第%s页）", f.Page)
			}
			b.AddHeading(fmt.Sprintf("%d. %s", i+1, head), 2)
			if f.Quote != "" {
				b.AddQuoteParagraph("条款原文：" + clipStr(f.Quote, 120))
			}
			b.AddParagraph("**风险分析：**" + f.Issue)
			if f.Suggestion != "" {
				b.AddParagraph("**修改建议：**" + f.Suggestion)
			}
		}
	}

	// 五、缺失条款
	if len(r.Missing) > 0 {
		b.AddHeading("五、缺失条款与补充建议", 1)
		b.AddParagraph("以下保护性条款在本合同中未见约定，建议按立场补充：")
		for _, m := range r.Missing {
			b.AddListParagraph("• ", m)
		}
	}

	// 六、签约前检查清单
	b.AddHeading("六、签约前检查清单", 1)
	for _, item := range PreSignChecklist {
		b.AddListParagraph("□ ", item)
	}

	// 免责声明
	b.AddParagraph("——")
	b.AddParagraph("免责声明：本报告由 AI 辅助生成，基于所提供合同文本进行审查，不构成正式法律意见。" +
		"重大交易请交由执业律师复核后再行签署。")
	return b.Build()
}

// FormatReviewResult 聊天摘要（给 AI 复述给用户）
func FormatReviewResult(r *ReviewResult, reportPath string) string {
	var b strings.Builder
	b.WriteString("【合同审查完成】\n")
	fprintf(&b, "合同：%s（%s）\n", orDash(r.Info.ContractName), orDash(r.Info.ContractType))
	fprintf(&b, "甲方：%s｜乙方：%s\n", orDash(r.Info.PartyA), orDash(r.Info.PartyB))
	if r.Info.Amount != "" {
		fprintf(&b, "金额：%s｜期限：%s\n", r.Info.Amount, orDash(r.Info.Term))
	}
	fprintf(&b, "审查立场：%s\n", PositionCn(r.Position))
	if r.Assessment != nil {
		fprintf(&b, "整体风险等级：%s\n", r.Assessment.OverallRisk)
		fprintf(&b, "结论：%s\n", clipStr(r.Assessment.Conclusion, 300))
	}
	fprintf(&b, "风险条款 %d 条（高 %d / 中 %d / 低 %d）｜缺失条款 %d 项\n",
		len(r.Findings), r.HighCount(), r.MediumCount(),
		len(r.Findings)-r.HighCount()-r.MediumCount(), len(r.Missing))

	if len(r.Findings) > 0 {
		b.WriteString("\n主要风险条款：\n")
		for i, f := range r.Findings {
			if i >= 5 {
				fprintf(&b, "…其余 %d 条详见报告\n", len(r.Findings)-5)
				break
			}
			fprintf(&b, "%d.【%s】%s：%s\n", i+1, RiskCn(f.Risk), clipStr(f.Clause, 40), clipStr(f.Issue, 90))
		}
	}
	if len(r.Missing) > 0 {
		b.WriteString("\n缺失保护条款：\n")
		for i, m := range r.Missing {
			if i >= 5 {
				break
			}
			fprintf(&b, "- %s\n", clipStr(m, 80))
		}
	}
	if r.Assessment != nil && len(r.Assessment.Priorities) > 0 {
		b.WriteString("\n谈判优先事项：\n")
		for i, p := range r.Assessment.Priorities {
			fprintf(&b, "%d. %s\n", i+1, clipStr(p, 110))
		}
	}
	fprintf(&b, "\n完整报告（含逐条原文引用与可替换的修改建议文本）：%s\n（已作为文件卡片提供给用户下载）\n", reportPath)
	b.WriteString("请提醒用户：AI 审查不替代律师意见，重大交易签署前请律师复核。\n")
	return b.String()
}

func clipStr(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}
