package biddoc

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

/*
 * draft.go：write 阶段的逐章起草。
 *
 * 每章独立走"知识检索 → 素材/图片目录组装 → 嵌套 LLM 起草"，
 * 章间并发（默认 3 路）。图片以 [[img:ID|宽cm|图注]] 标记内联，
 * 渲染阶段由 ImageResolver 取回原件嵌入 docx。
 * 单章失败重试一次，仍失败则落占位章节（不中断整本标书）。
 */

// SectionDraft 一章的起草产物
type SectionDraft struct {
	Section  OutlineSection
	Markdown string
	Failed   bool
}

// WriteOpts write 阶段选项
type WriteOpts struct {
	Outline    []OutlineSection // 覆盖后的大纲（nil/空=用 Analysis 原大纲）
	Extra      string           // 用户特别要求（透传每章）
	MustImages []string         // 必须使用的图片 ID
	Progress   func(string)
	Workers    int // 并发（默认 3）
}

const (
	draftWorkers   = 3
	draftQueryTopK = 6
	draftMaxAssets = 24 // 单章注入的图片目录上限
)

// DraftAll 逐章起草。返回按大纲顺序的草稿列表。
func DraftAll(ctx context.Context, llm Llm, kb KbSource, a *Analysis, opts WriteOpts) ([]SectionDraft, error) {
	if llm == nil {
		return nil, fmt.Errorf("biddoc: LLM 未装配")
	}
	outline := opts.Outline
	if len(outline) == 0 {
		outline = a.Outline
	}
	if len(outline) == 0 {
		return nil, fmt.Errorf("biddoc: 大纲为空，无法起草")
	}
	workers := opts.Workers
	if workers <= 0 {
		workers = draftWorkers
	}
	must := map[string]bool{}
	for _, id := range opts.MustImages {
		must[strings.TrimSpace(id)] = true
	}

	out := make([]SectionDraft, len(outline))
	errs := make([]error, len(outline))
	var wg sync.WaitGroup
	sem := make(chan struct{}, workers)
	for i, sec := range outline {
		wg.Add(1)
		go func(i int, sec OutlineSection) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			report(opts.Progress, fmt.Sprintf("正在撰写：%s（目标 %d 字）…", sec.Title, sec.TargetWords))
			md, err := draftOne(ctx, llm, kb, a, sec, opts.Extra, must)
			if err != nil {
				md, err = draftOne(ctx, llm, kb, a, sec, opts.Extra, must) // 重试一次
			}
			if err != nil {
				md = fmt.Sprintf("【本章（%s）自动生成失败，请手动撰写或重试】", sec.Title)
				errs[i] = err
			}
			out[i] = SectionDraft{Section: sec, Markdown: md, Failed: err != nil}
		}(i, sec)
	}
	wg.Wait()
	// 单章失败已降级为占位，不返回 error（结果里标记）
	return out, nil
}

// draftOne 单章：检索素材 → 组装提示词 → 起草
func draftOne(ctx context.Context, llm Llm, kb KbSource, a *Analysis, sec OutlineSection, extra string, must map[string]bool) (string, error) {
	hits := retrieveForSection(ctx, kb, sec, a)

	var b strings.Builder
	fprintf(&b, "【章节】%s（目标约 %d 字）\n", sec.Title, sec.TargetWords)
	if sec.Notes != "" {
		fprintf(&b, "【撰写要点】%s\n", sec.Notes)
	}
	fprintf(&b, "\n【项目信息】项目：%s｜编号：%s｜招标人：%s｜预算/限价：%s｜投标截止：%s｜交付/服务期：%s\n",
		orEmpty(a.ProjectName), orEmpty(a.TenderNo), orEmpty(a.Purchaser),
		orEmpty(a.Budget), orEmpty(a.Deadline), orEmpty(a.DeliverDays))

	// 本章相关要求（按大纲映射）
	if reqs := pickReqs(sec, a); reqs != "" {
		fprintf(&b, "\n【本章必须响应的招标要求】\n%s", reqs)
	}
	if scoring := pickScoring(sec, a); scoring != "" {
		fprintf(&b, "\n【本章对应的评分标准（必须逐项拿分）】\n%s", scoring)
	}
	if len(a.Disqualifiers) > 0 {
		fprintf(&b, "\n【废标红线（绝不可触碰）】\n%s", clipRunes(StrListText(a.Disqualifiers), 1500))
	}
	if len(a.FormatReqs) > 0 {
		fprintf(&b, "\n【格式要求】\n%s", clipRunes(StrListText(a.FormatReqs), 1000))
	}

	// 知识库素材（含图片切片描述）
	if len(hits) > 0 {
		b.WriteString("\n【知识库素材】（真实信息，优先使用；引用事实时以素材为准）\n")
		for i, h := range hits {
			src := h.DocName
			if src == "" {
				src = "知识库"
			}
			fprintf(&b, "素材%d（来源：%s）：\n%s\n\n", i+1, src, clipRunes(h.Content, 1200))
		}
	}

	// 可用图片目录：附件资产 + KB 图片命中 + 指定必用
	catalog := buildImageCatalog(a.Assets, hits, must, draftMaxAssets)
	if len(catalog) > 0 {
		b.WriteString("\n【可用图片】（在正文合适位置单独一行写 [[img:图片ID|宽度cm|图注]] 嵌入；图注写具体）\n")
		for _, img := range catalog {
			mark := ""
			if must[img.ID] {
				mark = "（用户要求必须使用）"
			}
			desc := img.Desc
			if desc == "" {
				desc = "（无描述，按文件名判断用途）"
			}
			fprintf(&b, "- %s｜%s｜%s%s\n", img.ID, img.Name, clipRunes(desc, 200), mark)
		}
	} else if len(must) > 0 {
		b.WriteString("\n【可用图片】无（用户要求的图片未找到，请用【待补充：图片】占位）\n")
	}

	if strings.TrimSpace(extra) != "" {
		fprintf(&b, "\n%s\n%s\n", extraInstructionsLabel, strings.TrimSpace(extra))
	}
	b.WriteString("\n现在输出本章正文（markdown，不要重复本章标题作为一级标题）：\n")

	md, err := llm.Chat(ctx, draftSystemPrompt, b.String(), 0.4)
	if err != nil {
		return "", err
	}
	md = strings.TrimSpace(md)
	// 容错：模型可能把章节标题写成一级标题，去掉开头的 # 标题行（渲染层会加）
	md = stripLeadingH1(md)
	if md == "" {
		return "", fmt.Errorf("模型返回空内容")
	}
	return md, nil
}

// retrieveForSection 章节素材检索：标题+要点 / 评分项 两个查询合并去重
func retrieveForSection(ctx context.Context, kb KbSource, sec OutlineSection, a *Analysis) []Hit {
	if kb == nil {
		return nil
	}
	queries := []string{strings.TrimSpace(sec.Title + " " + clipRunes(sec.Notes, 60))}
	for _, sid := range sec.ScoringIDs {
		for _, s := range a.Scoring {
			if s.ID == sid {
				queries = append(queries, clipRunes(s.Item+" "+s.Criteria, 80))
				break
			}
		}
	}
	var merged []Hit
	seen := map[string]bool{}
	for _, q := range queries {
		if strings.TrimSpace(q) == "" {
			continue
		}
		hits, err := kb.Retrieve(ctx, q, draftQueryTopK)
		if err != nil {
			continue // 检索失败不阻断起草
		}
		for _, h := range hits {
			key := h.DocName + "|" + clipRunes(h.Content, 60)
			if h.ImageFileID != "" {
				key = "img|" + h.ImageFileID
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			merged = append(merged, h)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].Score > merged[j].Score })
	if len(merged) > 12 {
		merged = merged[:12]
	}
	return merged
}

// pickReqs 大纲映射的要求（reqIds 引用；为空时按标题关键词兜底匹配技术/商务要求）
func pickReqs(sec OutlineSection, a *Analysis) string {
	var picked []Requirement
	for _, id := range sec.ReqIDs {
		for _, r := range a.Qualifications {
			if r.ID == id {
				picked = append(picked, r)
			}
		}
	}
	for _, id := range sec.ReqIDs {
		for _, r := range a.TechnicalReqs {
			if r.ID == id {
				picked = append(picked, r)
			}
		}
	}
	for _, id := range sec.ReqIDs {
		for _, r := range a.CommercialReqs {
			if r.ID == id {
				picked = append(picked, r)
			}
		}
	}
	if len(picked) == 0 && len(sec.ReqIDs) == 0 {
		// 兜底：标题关键词匹配
		kw := sectionKeywords(sec.Title)
		if kw == "" {
			return ""
		}
		for _, r := range a.TechnicalReqs {
			if strings.Contains(r.Text, kw) {
				picked = append(picked, r)
			}
		}
		for _, r := range a.CommercialReqs {
			if strings.Contains(r.Text, kw) {
				picked = append(picked, r)
			}
		}
		if len(picked) > 15 {
			picked = picked[:15]
		}
	}
	return ReqsText(picked)
}

// pickScoring 大纲映射的评分项
func pickScoring(sec OutlineSection, a *Analysis) string {
	var picked []ScoringItem
	for _, id := range sec.ScoringIDs {
		for _, s := range a.Scoring {
			if s.ID == id {
				picked = append(picked, s)
			}
		}
	}
	if len(picked) == 0 && strings.Contains(sec.Title, "偏离") {
		return ScoringText(a.Scoring) // 偏离表章节需要全量要求对照
	}
	return ScoringText(picked)
}

// buildImageCatalog 图片目录：附件资产 + KB 图片命中（去重）+ 必用图片置顶
func buildImageCatalog(assets []ImageAsset, hits []Hit, must map[string]bool, cap int) []ImageAsset {
	var out []ImageAsset
	seen := map[string]bool{}
	add := func(img ImageAsset) {
		if img.ID == "" || seen[img.ID] {
			return
		}
		seen[img.ID] = true
		out = append(out, img)
	}
	// 必用置顶
	for _, img := range assets {
		if must[img.ID] {
			add(img)
		}
	}
	for _, h := range hits {
		if h.ImageFileID == "" {
			continue
		}
		name := h.ImageName
		if name == "" {
			name = h.DocName
		}
		add(ImageAsset{ID: "kb:" + h.ImageFileID, Source: "kb", FileID: h.ImageFileID, Name: name, Desc: h.Content})
	}
	for _, img := range assets {
		add(img)
	}
	if len(out) > cap {
		out = out[:cap]
	}
	return out
}

// stripLeadingH1 去掉草稿开头的一级标题行（本章标题由渲染层统一生成）
func stripLeadingH1(md string) string {
	lines := strings.Split(md, "\n")
	for len(lines) > 0 {
		t := strings.TrimSpace(lines[0])
		if t == "" {
			lines = lines[1:]
			continue
		}
		if strings.HasPrefix(t, "# ") {
			lines = lines[1:]
			continue
		}
		break
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// sectionKeywords 从标题提取匹配关键词（去编号）
func sectionKeywords(title string) string {
	t := strings.TrimSpace(title)
	// 去 "第X章 " / "X.Y " 前缀
	if i := strings.Index(t, "章 "); i >= 0 && i < 12 {
		t = strings.TrimSpace(t[i+len("章 "):])
	} else if i := strings.IndexByte(t, ' '); i > 0 && i < 6 && t[0] >= '0' && t[0] <= '9' {
		t = strings.TrimSpace(t[i+1:])
	}
	if r := []rune(t); len(r) > 6 {
		return string(r[:6])
	}
	return t
}
