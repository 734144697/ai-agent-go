package biddoc

import (
	"archive/zip"
	"bytes"
	"testing"
)

// TestGenerateSampleDocx 贴近真实标书的端到端渲染回归：封面/目录/标题/表格/图片/占位/附录全链路
func TestGenerateSampleDocx(t *testing.T) {
	a := &Analysis{
		ProjectName: "智慧园区综合管理平台采购项目",
		TenderNo:    "ZB-2026-1108",
		Purchaser:   "某市高新技术产业开发区管理委员会",
		Budget:      "480万元",
		Deadline:    "2026年11月30日 09:30",
		DeliverDays: "合同签订后90日内",
		Scoring: []ScoringItem{
			{ID: "sc1", Item: "技术方案先进性与完整性", Score: "30", Criteria: "方案覆盖全部技术需求，架构先进、措施具体"},
			{ID: "sc2", Item: "类似项目业绩", Score: "20", Criteria: "近三年同类项目合同金额与验收证明"},
		},
		TechnicalReqs: []Requirement{
			{ID: "t1", Text: "平台支持国产化软硬件适配（麒麟OS/达梦数据库）"},
			{ID: "t2", Text: "系统可用率不低于99.9%，故障响应时间≤30分钟"},
		},
		CommercialReqs: []Requirement{{ID: "c1", Text: "验收合格后支付合同总价的95%，质保期满支付5%"}},
		FormatReqs:     []string{"正本一份副本四份，胶装，逐页编码"},
		Disqualifiers:  []string{"未按要求提供法定代表人授权委托书的，投标无效"},
		Outline: []OutlineSection{
			{ID: "s1", Level: 1, Title: "第一章 投标函", TargetWords: 400, Notes: "按格式要求起草", ReqIDs: []string{"c1"}},
			{ID: "s2", Level: 1, Title: "第二章 技术方案", TargetWords: 2500, ScoringIDs: []string{"sc1"}, ReqIDs: []string{"t1", "t2"}},
			{ID: "s3", Level: 2, Title: "2.1 总体架构设计", TargetWords: 800, ScoringIDs: []string{"sc1"}},
			{ID: "s4", Level: 1, Title: "第三章 类似业绩案例", TargetWords: 800, ScoringIDs: []string{"sc2"}},
		},
		Missing: []string{"投标报价（金额大小写）", "法定代表人签字与公章"},
		Assets: []ImageAsset{
			{ID: "a1", Source: "file", Path: "/workspace/.bid/assets/a1.png", Name: "营业执照.png", Desc: "某公司营业执照扫描件"},
		},
	}
	drafts := []SectionDraft{
		{Section: a.Outline[0], Markdown: "致：（招标人名称）\n\n我方经认真研究贵方招标文件后，郑重承诺：**完全响应**招标文件的全部条款。报价：【待补充：投标总价（大写）】。\n\n投标有效期：自开标之日起90天。"},
		{Section: a.Outline[1], Markdown: "本章针对招标技术需求逐项响应，总体思路是……\n\n## 2.1.1 国产化适配\n\n平台全面适配麒麟操作系统与达梦数据库，见下表：\n\n| 适配项 | 招标要求 | 我方响应 |\n| --- | --- | --- |\n| 操作系统 | 麒麟OS | 完全适配（版本兼容列表见附录） |\n| 数据库 | 达梦 | 原生支持 |\n\n系统部署架构如下图：\n\n[[img:kb:9001|13|智慧园区平台部署架构图]]\n\n### 可用率保障\n\n我方承诺系统可用率不低于99.9%，故障响应时间不超过30分钟，并提供7×24小时运维支持。"},
		{Section: a.Outline[2], Markdown: "总体架构采用微服务化设计，分层解耦……\n\n[[img:a1|10|营业执照扫描件]]"},
		{Section: a.Outline[3], Markdown: "近三年我方承接的同类项目如下，合同与验收证明扫描件见附录：\n\n- 某市政务云管理平台（合同额1200万元，2024年验收）\n- 某高新区智慧园区项目（合同额860万元，2023年验收）\n\n[[img:kb:9002|12|智慧园区项目现场照片]]"},
	}
	resolver := func(id string) ([]byte, string, bool) {
		switch id {
		case "kb:9001":
			return tinyPNG(t, 640, 400), "png", true
		case "a1":
			return tinyPNG(t, 300, 220), "png", true
		case "kb:9002":
			return tinyPNG(t, 500, 330), "jpeg", true
		}
		return nil, "", false
	}
	res, docx := RenderDoc(a, drafts, resolver, "/workspace/outputs/标书-智慧园区-20261116.docx")
	if len(docx) == 0 || len(res.ImagesUsed) != 3 {
		t.Fatalf("渲染异常: docx=%d images=%v", len(docx), res.ImagesUsed)
	}
	if len(res.Placeholders) < 3 || len(res.Sections) != 4 || len(res.Uncovered) != 0 {
		t.Fatalf("结果统计异常: %+v", res)
	}
	// 产物可再解析（zip 完整性）
	if _, err := zip.NewReader(bytes.NewReader(docx), int64(len(docx))); err != nil {
		t.Fatalf("docx 损坏: %v", err)
	}
}
