package agent

import (
	"context"
	"strings"
	"testing"

	"ai-agent-go/server/internal/legal"
	"ai-agent-go/server/internal/sandbox"
	"ai-agent-go/server/internal/service"
	"ai-agent-go/server/internal/softdoc"
)

/*
 * softtool/contracttool 测试：两步确认流程、入参透传、Build 注册分支。
 */

type fakeSoftDocSvc struct {
	planCalled bool
	genReq     service.SoftDocGenReq
}

func (f *fakeSoftDocSvc) CopyrightPlan(_ context.Context, _ sandbox.Instance, _ string, _ []string) (*softdoc.CopyrightPlan, error) {
	f.planCalled = true
	return &softdoc.CopyrightPlan{
		NameCandidates: []string{"智慧园区管理系统", "园区综合管理平台"},
		Languages:      map[string]int{".go": 12000, ".vue": 8000},
		TotalLines:     20000,
		FileCount:      156,
		Shots:          2,
		Missing:        []string{"软件全称", "著作权人全称", "开发完成日期"},
	}, nil
}

func (f *fakeSoftDocSvc) GenerateCopyright(_ context.Context, req service.SoftDocGenReq) (*softdoc.CopyrightResult, error) {
	f.genReq = req
	return &softdoc.CopyrightResult{
		FormPath:            "/workspace/outputs/测试系统-软件著作权登记申请表.docx",
		SourcePath:          "/workspace/outputs/测试系统-源程序.docx",
		ManualPath:          "/workspace/outputs/测试系统-用户手册.docx",
		SourcePages:         60,
		SourceLinesIncluded: 3000,
		Placeholders:        []string{"【请补充：用户管理界面截图】"},
		Info:                &softdoc.CopyrightInfo{SoftwareName: "测试系统", Version: "V1.0"},
	}, nil
}

type fakeContractSvc struct {
	req service.ContractReviewReq
}

func (f *fakeContractSvc) ReviewContract(_ context.Context, req service.ContractReviewReq) (*legal.ReviewResult, string, error) {
	f.req = req
	return &legal.ReviewResult{
		Info: legal.ReviewInfo{ContractName: "软件开发合同", ContractType: "软件开发合同",
			PartyA: "甲公司", PartyB: "乙公司", Amount: "100万元"},
		Position: req.Position,
		Findings: []legal.Finding{
			{Clause: "第八条 违约责任", Issue: "违约金过高", Risk: legal.RiskHigh, Suggestion: "建议修改为：每日万分之五", Category: "违约责任"},
		},
		Missing:    []string{"知识产权归属未约定"},
		Assessment: &legal.Assessment{OverallRisk: "中", Conclusion: "修改后可签。", Priorities: []string{"压低违约金"}},
	}, "/workspace/outputs/合同审查报告-软件开发合同-20261116.docx", nil
}

func TestSoftDocToolFlow(t *testing.T) {
	svc := &fakeSoftDocSvc{}
	tl := NewSoftDocTool(svc, 1, &fakeSandbox{}, func(string) {})
	if tl == nil {
		t.Fatal("工具未构造")
	}
	run := func(args string) (string, error) {
		return runTool(t, tl, args)
	}

	// source_path 缺失
	if _, err := run(`{}`); err == nil {
		t.Error("缺 source_path 应报错")
	}
	// 第一步：计划（不生成）
	out, err := run(`{"source_path":"/workspace/uploads/m1/code.zip","screenshots":["/workspace/uploads/m1/登录页.png"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !svc.planCalled || svc.genReq.SoftwareName != "" {
		t.Error("无 confirm 时不应生成")
	}
	for _, want := range []string{"生成计划", "未执行", "智慧园区管理系统", "著作权人", "confirm=true"} {
		if !strings.Contains(out, want) {
			t.Errorf("计划缺 %q: %s", want, out)
		}
	}
	// 第二步：生成
	out, err = run(`{"source_path":"/workspace/uploads/m1/code.zip","software_name":"测试系统","holder":"某科技公司","completion_date":"2026-06-30","screenshots":["/workspace/uploads/m1/登录页.png"],"confirm":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if svc.genReq.Holder != "某科技公司" || svc.genReq.CompletionDate != "2026-06-30" || len(svc.genReq.Screenshots) != 1 {
		t.Errorf("入参透传异常: %+v", svc.genReq)
	}
	for _, want := range []string{"软著材料生成完成", "登记申请表", "源程序文档", "60 页", "用户手册", "需补充"} {
		if !strings.Contains(out, want) {
			t.Errorf("结果缺 %q: %s", want, out)
		}
	}
}

func TestContractToolFlow(t *testing.T) {
	svc := &fakeContractSvc{}
	tl := NewContractReviewTool(svc, 1, &fakeSandbox{}, nil)
	if tl == nil {
		t.Fatal("工具未构造")
	}
	run := func(args string) (string, error) {
		return runTool(t, tl, args)
	}
	if _, err := run(`{}`); err == nil {
		t.Error("缺 files 应报错")
	}
	out, err := run(`{"files":["/workspace/uploads/m1/合同.pdf","/workspace/uploads/m1/补充协议.docx"],"position":"甲方（采购方）","focus":"付款条件"}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(svc.req.Files) != 2 || svc.req.Position != "甲方（采购方）" || svc.req.Focus != "付款条件" {
		t.Errorf("入参透传异常: %+v", svc.req)
	}
	for _, want := range []string{"合同审查完成", "整体风险等级：中", "违约责任", "不替代律师意见", "合同审查报告"} {
		if !strings.Contains(out, want) {
			t.Errorf("结果缺 %q: %s", want, out)
		}
	}
}

func TestBuiltinBuildSoftAndContract(t *testing.T) {
	b := &BuiltinTools{SoftDoc: &fakeSoftDocSvc{}, Contract: &fakeContractSvc{}}
	if got := b.Build([]string{BuiltinToolCopyrightDocs, BuiltinToolContractReview}, 1, 2, nil, &fakeSandbox{}, 42, nil); len(got) != 2 {
		t.Errorf("两个工具都应产出，得到 %d", len(got))
	}
	// 沙箱为 nil → 全部跳过
	if got := b.Build([]string{BuiltinToolCopyrightDocs, BuiltinToolContractReview}, 1, 2, nil, nil, 42, nil); len(got) != 0 {
		t.Errorf("沙箱为 nil 应跳过，得到 %d", len(got))
	}
	// 依赖未装配
	b2 := &BuiltinTools{}
	if got := b2.Build(BuiltinToolNames, 1, 2, nil, &fakeSandbox{}, 42, nil); len(got) != 0 {
		t.Errorf("依赖未装配应全部跳过，得到 %d", len(got))
	}
}
