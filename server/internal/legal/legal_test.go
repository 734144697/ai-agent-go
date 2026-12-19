package legal

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
)

/*
 * legal 单测：分段、findings 清洗/去重/排序、审查流水线（fake Llm）、报告渲染与着色。
 */

type fakeLlm struct {
	chatJSON func(system, user string, out any) error
}

func (f fakeLlm) Chat(_ context.Context, _, _ string, _ float64) (string, error) {
	return "", nil
}

func (f fakeLlm) ChatJSON(_ context.Context, system, user string, out any) error {
	return f.chatJSON(system, user, out)
}

func sampleContract() string {
	var b strings.Builder
	b.WriteString("软件开发合同\n\n甲方：某某科技有限公司\n\n乙方：某某软件有限公司\n\n")
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&b, "【第%d页】\n\n第%d条 条款内容。甲方应在收到发票后 60 日内付款，乙方逾期交付每日按合同总价的 5%% 支付违约金。\n\n", i, i)
	}
	return b.String()
}

func TestBuildSegments(t *testing.T) {
	docs := []DocInput{{FileName: "合同.pdf", Text: sampleContract()}}
	segs := buildSegments(docs, 400)
	if len(segs) < 5 {
		t.Fatalf("分段数异常: %d", len(segs))
	}
	for _, s := range segs {
		if len(s.Text) > 2000*2+100 {
			t.Errorf("段超长: %d", len(s.Text))
		}
	}
	// 上限截断
	huge := make([]DocInput, 30)
	for i := range huge {
		huge[i] = DocInput{FileName: fmt.Sprintf("f%d.pdf", i), Text: strings.Repeat("条款。\n\n", 500)}
	}
	if got := buildSegments(huge, 1000); len(got) > segHardCap {
		t.Errorf("分段超上限: %d", len(got))
	}
}

func TestCleanAndDedupeFindings(t *testing.T) {
	in := []Finding{
		{Clause: "第八条 违约责任", Quote: "每日按合同总价的5%支付违约金", Risk: "HIGH", Category: ""},
		{Clause: "第八条 违约责任", Quote: "每日按合同总价的5%支付违约金", Risk: "high"},              // 完全重复
		{Clause: "第八条 违约责任", Quote: "每日按合同总价的5%支付违约金，上限为合同总价的100%", Risk: "high"}, // 包含前者 → 短的被去
		{Clause: "第五条 付款", Quote: "收到发票后60日内付款", Risk: "中", Category: "价款支付"},
		{Clause: "", Quote: "", Risk: "low"}, // 空 → 丢
		{Clause: "第十二条 通知", Quote: "书面通知", Risk: "low", Category: "其他"},
	}
	out := dedupeAndSort(cleanFindings(in))
	if len(out) != 3 {
		t.Fatalf("去重结果 %d 条，期望 3: %+v", len(out), out)
	}
	// 排序：high 在前
	if out[0].Risk != RiskHigh || out[1].Risk != RiskHigh && out[1].Risk != RiskMedium {
		// 高在前即可（两条 high 剩一条 + medium + low）
	}
	risks := []string{out[0].Risk, out[len(out)-1].Risk}
	if risks[0] == RiskLow {
		t.Error("高风险应排最前")
	}
	if risks[1] == RiskHigh {
		t.Error("排序错误")
	}
	// 风险归一
	for _, f := range out {
		if f.Risk != RiskHigh && f.Risk != RiskMedium && f.Risk != RiskLow {
			t.Errorf("风险等级未归一: %s", f.Risk)
		}
		if f.Category == "" {
			t.Error("分类未兜底")
		}
	}
}

func TestReviewPipeline(t *testing.T) {
	llm := fakeLlm{chatJSON: func(system, user string, out any) error {
		switch o := out.(type) {
		case *segOut:
			o.Info = ReviewInfo{ContractName: "软件开发合同", ContractType: "软件开发合同",
				PartyA: "某某科技有限公司", PartyB: "某某软件有限公司", Amount: "100万元"}
			o.Findings = []Finding{
				{Clause: "第八条 违约责任", Quote: "乙方逾期交付每日按合同总价5%支付违约金",
					Issue: "违约金过高且无上限", Risk: "high", Suggestion: "建议修改为：每日万分之五，上限为合同总价的10%", Category: "违约责任"},
				{Clause: "第九条 争议解决", Quote: "由乙方所在地法院管辖",
					Issue: "管辖对甲方不利", Risk: "medium", Suggestion: "建议修改为：被告所在地法院管辖", Category: "争议解决"},
			}
			o.Missing = []string{"未约定知识产权归属", "未约定验收标准"}
			return nil
		case *Assessment:
			o.OverallRisk = "中"
			o.Conclusion = "整体权责失衡，修改后可签。"
			o.Priorities = []string{"压低违约金比例并设上限", "调整管辖约定"}
			return nil
		}
		return fmt.Errorf("未预期类型 %T", out)
	}}
	docs := []DocInput{{FileName: "合同.docx", Text: sampleContract()}}
	r, err := Review(context.Background(), llm, docs, "甲方（委托方）", "付款风险", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Info.ContractName != "软件开发合同" || r.Position != "甲方（委托方）" {
		t.Errorf("信息合并/立场错误: %+v", r.Info)
	}
	if len(r.Findings) == 0 || r.Findings[0].Risk != RiskHigh {
		t.Errorf("findings 排序错误: %+v", r.Findings)
	}
	if len(r.Missing) < 2 || r.Assessment == nil || r.Assessment.OverallRisk != "中" {
		t.Errorf("缺失/评估错误: %+v", r)
	}
	if r.HighCount() != 1 || r.MediumCount() != 1 {
		t.Errorf("风险计数错误: high=%d medium=%d", r.HighCount(), r.MediumCount())
	}

	// 立场缺失时提示词降级
	var systems []string
	llm2 := fakeLlm{chatJSON: func(system, user string, out any) error {
		systems = append(systems, system)
		return nil
	}}
	if _, err := Review(context.Background(), llm2, docs, "", "", "", nil); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, sys := range systems {
		if strings.Contains(sys, "立场未指定") {
			found = true
		}
	}
	if !found {
		t.Error("空立场应注入中立提示")
	}
}

func TestRenderReport(t *testing.T) {
	r := &ReviewResult{
		Info: ReviewInfo{ContractName: "软件开发合同", ContractType: "软件开发合同",
			PartyA: "甲公司", PartyB: "乙公司", Amount: "100万元", Term: "一年"},
		Position: "甲方",
		Files:    []string{"合同.docx"},
		Findings: []Finding{
			{Clause: "第八条 违约责任", Page: "12", Quote: "每日按合同总价5%支付违约金",
				Issue: "违约金过高", Risk: RiskHigh, Suggestion: "建议修改为：每日万分之五", Category: "违约责任"},
			{Clause: "第九条 争议解决", Quote: "乙方所在地法院管辖", Issue: "管辖不利",
				Risk: RiskMedium, Suggestion: "建议修改为：被告所在地", Category: "争议解决"},
		},
		Missing: []string{"知识产权归属未约定"},
		Assessment: &Assessment{OverallRisk: "中", Conclusion: "修改后可签署。",
			Priorities: []string{"压低违约金"}},
	}
	docx := RenderReport(r, "/workspace/outputs/合同审查报告.docx")
	zr, err := zip.NewReader(bytes.NewReader(docx), int64(len(docx)))
	if err != nil {
		t.Fatalf("docx 损坏: %v", err)
	}
	parts := map[string][]byte{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(rc)
		_ = rc.Close()
		parts[f.Name] = buf.Bytes()
	}
	doc := string(parts["word/document.xml"])
	for _, want := range []string{
		"合同审查报告", "整体风险等级：中", "第八条 违约责任", "建议修改为",
		"签约前检查清单", "免责声明", "条款原文：", "知识产权归属未约定",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("报告缺 %q", want)
		}
	}
	// 着色
	if !strings.Contains(doc, `w:val="C00000"`) || !strings.Contains(doc, `w:val="D8722D"`) {
		t.Error("风险等级着色缺失")
	}
	// 摘要
	summary := FormatReviewResult(r, "/workspace/outputs/合同审查报告.docx")
	for _, want := range []string{"整体风险等级：中", "第八条 违约责任", "谈判优先事项", "不替代律师意见"} {
		if !strings.Contains(summary, want) {
			t.Errorf("摘要缺 %q: %s", want, summary)
		}
	}
}
