package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"

	"ai-agent-go/server/internal/biddoc"
	"ai-agent-go/server/internal/sandbox"
	"ai-agent-go/server/internal/service"
)

// runTool BaseTool → InvokableTool 调用
func runTool(t *testing.T, tl tool.BaseTool, args string) (string, error) {
	t.Helper()
	it, ok := tl.(tool.InvokableTool)
	if !ok {
		t.Fatalf("工具未实现 InvokableTool: %T", tl)
	}
	return it.InvokableRun(context.Background(), args)
}

/*
 * bidtool 测试：工具构造（jsonschema 嵌套反射）、两步确认流程、Build 注册分支。
 * 沙箱用 browsertool_test.go 的 fakeSandbox。
 */

type fakeBidSvc struct {
	analyzeReq service.BidAnalyzeReq
	planCalled bool
	writeReq   service.BidWriteReq
}

func (f *fakeBidSvc) AnalyzeTender(_ context.Context, req service.BidAnalyzeReq) (*biddoc.Analysis, string, error) {
	f.analyzeReq = req
	return &biddoc.Analysis{ProjectName: "测试项目", IsTender: true, Outline: []biddoc.OutlineSection{
		{ID: "s1", Level: 1, Title: "第一章 投标函", TargetWords: 300},
	}}, "/workspace/.bid/analysis.json", nil
}

func (f *fakeBidSvc) PlanBid(_ context.Context, _ sandbox.Instance, _ string, _ []biddoc.OutlineSection) (*biddoc.WritePlan, error) {
	f.planCalled = true
	return &biddoc.WritePlan{ProjectName: "测试项目", Sections: []biddoc.OutlineSection{
		{ID: "s1", Level: 1, Title: "第一章 投标函", TargetWords: 300},
	}, FileImages: 2, Missing: []string{"投标报价"}}, nil
}

func (f *fakeBidSvc) WriteBid(_ context.Context, req service.BidWriteReq) (*biddoc.WriteResult, error) {
	f.writeReq = req
	return &biddoc.WriteResult{OutputPath: "/workspace/outputs/标书-测试项目.docx", Sections: []string{"第一章 投标函"}, TotalChars: 3000}, nil
}

func TestBidToolsSchemaAndFlow(t *testing.T) {
	svc := &fakeBidSvc{}
	tools := NewBidTools(svc, 1, 2, nil, &fakeSandbox{}, func(string) {})
	if len(tools) != 2 {
		t.Fatalf("应产出 2 个标书工具，得到 %d", len(tools))
	}
	names := map[string]bool{}
	for _, tl := range tools {
		info, err := tl.Info(context.Background())
		if err != nil || info.Name == "" || info.ParamsOneOf == nil {
			t.Fatalf("工具 Info 异常: %v %v", info, err)
		}
		names[info.Name] = true
	}
	if !names["analyze_tender"] || !names["write_bid_document"] {
		t.Errorf("工具名不符: %v", names)
	}

	// analyze：files 空 → 报错引导
	out, err := runTool(t, tools[0], `{"files":[]}`)
	if err == nil {
		t.Errorf("空 files 应报错，得到 %q", out)
	}
	// analyze：正常 → 摘要文本
	out, err = runTool(t, tools[0], `{"files":["/workspace/uploads/m1/招标文件.pdf"],"notes":"重点突出国产化"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "测试项目") || !strings.Contains(out, "第一章 投标函") || !strings.Contains(out, "analysis.json") {
		t.Errorf("analyze 摘要内容异常: %s", out)
	}
	if len(svc.analyzeReq.Files) != 1 || svc.analyzeReq.Notes == "" {
		t.Errorf("analyze 入参透传异常: %+v", svc.analyzeReq)
	}

	// write：不带 confirm → 走 PlanBid（预览）
	out, err = runTool(t, tools[1], `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if !svc.planCalled || svc.writeReq.OutputName != "" {
		t.Errorf("无 confirm 时不应执行写入: planned=%v", svc.planCalled)
	}
	if !strings.Contains(out, "生成计划") || !strings.Contains(out, "未执行") || !strings.Contains(out, "投标报价") {
		t.Errorf("计划预览内容异常: %s", out)
	}

	// write：带 confirm → 执行写入
	out, err = runTool(t, tools[1],
		`{"extra":"公司名：测试科技","must_use_images":["a1"],"output_name":"测试标书","confirm":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if svc.writeReq.Extra != "公司名：测试科技" || len(svc.writeReq.MustImages) != 1 {
		t.Errorf("write 入参透传异常: %+v", svc.writeReq)
	}
	if !strings.Contains(out, "标书生成完成") || !strings.Contains(out, "标书-测试项目.docx") {
		t.Errorf("write 结果文本异常: %s", out)
	}
}

func TestBuiltinBuildBidWriter(t *testing.T) {
	var progressLines []string
	progress := func(line string) { progressLines = append(progressLines, line) }
	b := &BuiltinTools{Bid: &fakeBidSvc{}}
	if got := b.Build([]string{BuiltinToolBidWriter}, 1, 2, nil, &fakeSandbox{}, 42, progress); len(got) != 2 {
		t.Errorf("启用 bid_writer + 依赖齐备应产出 2 个工具，得到 %d", len(got))
	}
	if got := b.Build([]string{BuiltinToolBidWriter}, 1, 2, nil, nil, 42, progress); len(got) != 0 {
		t.Errorf("沙箱为 nil 时应跳过标书工具，得到 %d", len(got))
	}
	if got := b.Build(nil, 1, 2, nil, &fakeSandbox{}, 42, progress); len(got) != 0 {
		t.Errorf("未启用时应跳过，得到 %d", len(got))
	}
	b2 := &BuiltinTools{}
	if got := b2.Build([]string{BuiltinToolBidWriter}, 1, 2, nil, &fakeSandbox{}, 42, progress); len(got) != 0 {
		t.Errorf("Bid 依赖未装配时应跳过，得到 %d", len(got))
	}
}
