package legal

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// zipOpen 打开 docx zip 返回文件名列表
func zipOpen(docx []byte) ([]string, error) {
	zr, err := zip.NewReader(bytes.NewReader(docx), int64(len(docx)))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return names, nil
}

// TestEndToEndReport 贴近真实合同的审查报告端到端回归（含渲染与摘要全链路）
func TestGenerateSampleReport(t *testing.T) {
	r := &ReviewResult{
		Info: ReviewInfo{ContractName: "软件开发合同", ContractType: "软件开发合同（定制开发）",
			PartyA: "某某科技有限公司", PartyB: "某某软件有限公司", Amount: "人民币壹佰万元整", Term: "合同签订后 180 日内交付"},
		Position: "甲方（委托方）",
		Focus:    "付款条件与知识产权归属",
		Files:    []string{"软件开发合同.pdf"},
		Findings: []Finding{
			{Clause: "第八条 违约责任", Page: "12", Quote: "乙方逾期交付的，每日按合同总价的 5% 向甲方支付违约金",
				Issue: "我方（甲方）逾期付款同样适用 5%/日且未设上限，年化远超司法保护上限，存在重大赔付风险",
				Risk:  RiskHigh, Suggestion: "建议修改为：任何一方逾期的，每日按合同总价的 0.05% 支付违约金，累计不超过合同总价的 5%", Category: "违约责任"},
			{Clause: "第五条 价款与支付", Page: "8", Quote: "甲方应于合同签订后 10 日内预付合同总价的 60%",
				Issue: "预付比例过高，交付风险前置到甲方；且付款条件未与里程碑验收挂钩",
				Risk:  RiskHigh, Suggestion: "建议修改为：预付 30%，原型确认后付 30%，验收合格后付 30%，质保期满付 10%", Category: "价款支付"},
			{Clause: "第十五条 争议解决", Page: "20", Quote: "因本合同发生的争议，由乙方所在地有管辖权的人民法院管辖",
				Issue: "管辖法院固定在乙方所在地，增加我方维权成本", Risk: RiskMedium,
				Suggestion: "建议修改为：由被告所在地有管辖权的人民法院管辖", Category: "争议解决"},
			{Clause: "第十条 知识产权", Page: "15", Quote: "开发成果的知识产权归乙方所有，甲方享有使用权",
				Issue: "定制开发的成果知识产权未归甲方，二次开发与供应商锁定风险", Risk: RiskMedium,
				Suggestion: "建议修改为：本合同开发成果（含源代码、文档）的知识产权归甲方所有，乙方保留对其既有通用组件的权利", Category: "知识产权"},
		},
		Missing: []string{"未约定验收标准与验收期限", "未约定源代码交付与 escrow 安排", "未约定保密期限与竞业限制"},
		Assessment: &Assessment{OverallRisk: "高",
			Conclusion: "本合同整体权责明显偏向乙方：付款条件前置、违约金不对称且无上限、成果知识产权未归属甲方。不建议按现稿签署，需完成高风险条款修改后再行签署。",
			Priorities: []string{"压低预付比例并挂钩里程碑付款", "违约金改为对称的 0.05%/日并设 5% 上限", "开发成果知识产权归属甲方"}},
	}
	docx := RenderReport(r, "/workspace/outputs/合同审查报告-软件开发合同-20261116.docx")
	zr, err := zipOpen(docx)
	if err != nil {
		t.Fatalf("docx 损坏: %v", err)
	}
	if len(zr) < 7 {
		t.Errorf("部件过少: %d", len(zr))
	}
	summary := FormatReviewResult(r, "/workspace/outputs/合同审查报告-软件开发合同-20261116.docx")
	if !strings.Contains(summary, "整体风险等级：高") || !strings.Contains(summary, "谈判优先事项") {
		t.Errorf("摘要异常: %s", summary)
	}
}
