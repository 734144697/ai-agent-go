package biddoc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

/*
 * biddoc 单测：docx 产物结构、markdown 解析、分段/去重/标题重定级、渲染汇总。
 * LLM 相关用 fakeLlm 注入固定 JSON，验证流水线契约。
 */

// fakeLlm 固定回复的假模型
type fakeLlm struct {
	chatJSONFn func(system, user string, out any) error
	chatFn     func(system, user string) string
}

func (f *fakeLlm) Chat(_ context.Context, system, user string, _ float64) (string, error) {
	if f.chatFn != nil {
		return f.chatFn(system, user), nil
	}
	return "fake-reply", nil
}

func (f *fakeLlm) ChatJSON(_ context.Context, system, user string, out any) error {
	if f.chatJSONFn != nil {
		return f.chatJSONFn(system, user, out)
	}
	return nil
}

// tinyPNG 生成一个纯色小 PNG
func tinyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{R: 200, G: 100, B: 50, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// ---------- extract ----------

func TestBuildSegments(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&b, "【第%d页】\n\n这是第 %d 页的内容，包含一些招标要求的文字，长度适中。\n\n", i+1, i+1)
	}
	segs := buildSegments([]DocInput{{FileName: "a.pdf", Text: b.String()}}, 400)
	if len(segs) < 10 {
		t.Fatalf("分段数异常: %d", len(segs))
	}
	if !strings.Contains(segs[0].Label, "a.pdf（第") {
		t.Errorf("段标签缺页码范围: %s", segs[0].Label)
	}
	for _, s := range segs {
		if len(s.Text) > 400*2+100 {
			t.Errorf("段超长: %d", len(s.Text))
		}
	}
	// 空输入
	if got := buildSegments(nil, 400); len(got) != 0 {
		t.Error("空输入应无分段")
	}
	// 超上限截断（前12+后12）
	many := make([]DocInput, 30)
	for i := range many {
		many[i] = DocInput{FileName: fmt.Sprintf("f%d.pdf", i), Text: strings.Repeat("内容段落。\n\n", 100)}
	}
	if got := buildSegments(many, 1000); len(got) > segHardCap {
		t.Errorf("分段总数超上限: %d", len(got))
	}
}

func TestDedupeItems(t *testing.T) {
	items := []segItem{
		{Category: "technical", Text: "系统响应时间不超过 3 秒"},
		{Category: "technical", Text: "系统响应时间不超过 3 秒。"}, // 与前者是包含关系 → 保留更长的
		{Category: "technical", Text: "系统响应时间不超过 3 秒"},  // 完全重复 → 丢弃
		{Category: "qualification", Text: "投标人须具备 ISO9001 质量管理体系认证证书，且在有效期内"},
		{Category: "qualification", Text: "投标人须具备 ISO9001 质量管理体系认证证书"}, // 被包含 → 丢弃
	}
	out := dedupeItems(items)
	if len(out) != 2 {
		t.Errorf("去重结果 %d 条，期望 2: %+v", len(out), out)
	}
	keptTech, keptQual := false, false
	for _, it := range out {
		if it.Category == "technical" && strings.HasSuffix(it.Text, "。") {
			keptTech = true
		}
		if it.Category == "qualification" && strings.Contains(it.Text, "有效期内") {
			keptQual = true
		}
	}
	if !keptTech || !keptQual {
		t.Error("包含关系去重应保留更完整的条目")
	}
}

func TestExtractPipeline(t *testing.T) {
	// fake LLM：抽取返回两段要求，大纲返回映射章节
	llm := &fakeLlm{
		chatJSONFn: func(system, user string, out any) error {
			switch o := out.(type) {
			case *segOut:
				o.IsTender = true
				o.Info = segInfo{ProjectName: "测试采购项目", TenderNo: "TEST-2026-001", Budget: "100万元"}
				o.Items = []segItem{
					{Category: "qualification", Text: "具备软件企业认定证书"},
					{Category: "scoring", Text: "技术方案", Score: "30", Detail: "方案完整性先进性"},
					{Category: "scoring", Text: "类似业绩", Score: "20", Detail: "近三年同类项目"},
				}
				return nil
			case *outlineGenOut:
				o.Outline = []OutlineSection{
					{Level: 1, Title: "第一章 投标函", TargetWords: 300},
					{Level: 1, Title: "第二章 技术方案", TargetWords: 2000, ScoringIDs: []string{"sc1"}},
					{Level: 1, Title: "第三章 类似业绩", TargetWords: 800, ScoringIDs: []string{"sc2"}},
				}
				o.Missing = []string{"投标报价"}
				return nil
			}
			return fmt.Errorf("未预期的类型 %T", out)
		},
	}
	a, err := Extract(context.Background(), llm, []DocInput{{FileName: "tender.pdf", Text: "【第1页】\n\n招标内容"}}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !a.IsTender || a.ProjectName != "测试采购项目" {
		t.Errorf("项目信息解析错误: %+v", a)
	}
	if len(a.Scoring) != 2 || a.Scoring[0].ID != "sc1" || a.Scoring[0].Score != "30" {
		t.Errorf("评分项编号/分值错误: %+v", a.Scoring)
	}
	if len(a.Qualifications) != 1 || a.Qualifications[0].ID != "q1" {
		t.Errorf("资格要求编号错误: %+v", a.Qualifications)
	}
	if len(a.Outline) != 3 || a.Outline[0].ID != "s1" {
		t.Errorf("大纲编号错误: %+v", a.Outline)
	}
	if a.Missing[0] != "投标报价" {
		t.Errorf("待补清单错误: %v", a.Missing)
	}
}

// ---------- draft / render ----------

func TestDraftAllAndRender(t *testing.T) {
	a := &Analysis{
		ProjectName:   "渲染测试项目",
		Scoring:       []ScoringItem{{ID: "sc1", Item: "技术方案", Score: "30", Criteria: "完整性"}},
		TechnicalReqs: []Requirement{{ID: "t1", Text: "支持国产化部署"}},
		Outline: []OutlineSection{
			{ID: "s1", Level: 1, Title: "第一章 技术方案", TargetWords: 500, ScoringIDs: []string{"sc1"}, ReqIDs: []string{"t1"}},
			{ID: "s2", Level: 2, Title: "1.1 部署架构", TargetWords: 300},
		},
		Missing: []string{"投标报价"},
	}
	llm := &fakeLlm{chatFn: func(system, user string) string {
		if strings.Contains(user, "部署架构") {
			return "### 架构说明\n\n支持国产化部署，见下图：\n\n[[img:a1|12|部署架构图]]\n\n报价【待补充：总价】。"
		}
		return "## 总体方案\n\n完全满足要求。"
	}}
	kb := fakeKb(func(query string, topK int) []Hit {
		return []Hit{{DocName: "公司介绍.docx", Content: "我司成立于2010年，具备甲级资质。", Score: 0.9}}
	})
	drafts, err := DraftAll(context.Background(), llm, kb, a, WriteOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(drafts) != 2 {
		t.Fatalf("草稿数错误: %d", len(drafts))
	}
	// s2 的 ### 重定级：sectionLevel=2 + inner=3 - 1 = 4
	if !strings.Contains(drafts[1].Markdown, "[[img:a1|12|部署架构图]]") {
		t.Error("图片标记未保留")
	}

	res, docx := RenderDoc(a, drafts, func(id string) ([]byte, string, bool) {
		if id == "a1" {
			return tinyPNG(t, 80, 40), "png", true
		}
		return nil, "", false
	}, "/workspace/outputs/测试.docx")
	if len(docx) == 0 {
		t.Fatal("docx 为空")
	}
	// 标题重定级后渲染为 Heading4
	if !strings.Contains(res.Markdown, "#### 架构说明") {
		t.Errorf("标题重定级失败: %s", res.Markdown)
	}
	if len(res.ImagesUsed) != 1 || res.ImagesUsed[0] != "a1" {
		t.Errorf("图片引用统计错误: %v", res.ImagesUsed)
	}
	if len(res.Placeholders) < 2 {
		t.Errorf("占位扫描应含【待补充：总价】与投标报价: %v", res.Placeholders)
	}
	if len(res.Uncovered) != 0 {
		t.Errorf("sc1 已覆盖，不应有未覆盖项: %v", res.Uncovered)
	}
	// 附录存在
	if !strings.Contains(res.Markdown, "附录一") || !strings.Contains(res.Markdown, "偏离表") {
		t.Error("缺合规附录")
	}
}

type fakeKb func(query string, topK int) []Hit

func (f fakeKb) Retrieve(_ context.Context, query string, topK int) ([]Hit, error) {
	return f(query, topK), nil
}

func TestRebaseHeadings(t *testing.T) {
	out := rebaseHeadings("## 子标题\n正文\n### 孙标题", 2)
	if !strings.HasPrefix(out, "### 子标题") || !strings.Contains(out, "#### 孙标题") {
		t.Errorf("重定级错误: %s", out)
	}
	// 一级章（level1）内 ## → 保持 ##
	out2 := rebaseHeadings("## 子标题", 1)
	if !strings.HasPrefix(out2, "## 子标题") {
		t.Errorf("一级章内子标题应保持二级: %s", out2)
	}
}

func TestUncoveredScoring(t *testing.T) {
	a := &Analysis{Scoring: []ScoringItem{
		{ID: "sc1", Item: "技术"}, {ID: "sc2", Item: "业绩"},
	}}
	drafts := []SectionDraft{{Section: OutlineSection{ScoringIDs: []string{"sc1"}}}}
	if got := uncoveredScoring(a, drafts); len(got) != 1 || !strings.Contains(got[0], "业绩") {
		t.Errorf("未覆盖统计错误: %v", got)
	}
}

func TestStripLeadingH1(t *testing.T) {
	if got := stripLeadingH1("# 标题\n\n正文"); got != "正文" {
		t.Errorf("去头失败: %q", got)
	}
	if got := stripLeadingH1("## 保持\n正文"); got != "## 保持\n正文" {
		t.Errorf("二级标题不应去除: %q", got)
	}
}

// ---------- JSON 契约 ----------

func TestAnalysisJSONRoundTrip(t *testing.T) {
	a := &Analysis{
		ProjectName: "x", IsTender: true,
		Outline: []OutlineSection{{ID: "s1", Level: 1, Title: "章", TargetWords: 500, ScoringIDs: []string{"sc1"}}},
		Scoring: []ScoringItem{{ID: "sc1", Item: "技术", Score: "10"}},
		Assets:  []ImageAsset{{ID: "a1", Source: "file", Path: "/workspace/.bid/assets/a1.png", Name: "执照.png"}},
		Missing: []string{"报价"},
	}
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var back Analysis
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Outline[0].ScoringIDs[0] != "sc1" || back.Assets[0].Path != a.Assets[0].Path {
		t.Error("JSON 往返不一致")
	}
}
