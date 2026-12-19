package biddoc

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

/*
 * extract.go：招标文件 → 结构化要求 → 标书大纲（analyze 阶段的核心）。
 *
 * 长文档策略：全文切成 ~24k 字符分段（段边界对齐段落，标签带页码范围），
 * 逐段 LLM 抽取原始要求项（并发3路），再机械去重合并、统一编号，
 * 最后一次 LLM 调用生成"评分项全覆盖"的标书大纲。
 * 评分标准逐项抽取（含分值原文）是硬要求——漏一个评分项就是丢分。
 */

// DocInput 一份待解析文档的文本（service 由 docparse 块组装，含【第N页】标记）
type DocInput struct {
	FileName string
	Text     string
}

const (
	segMaxChars    = 24000 // 单段抽取上限（字符）
	segHardCap     = 24    // 分段总数上限（超出取前12+后12段）
	segHeadKeep    = 12
	extractWorkers = 3   // 分段抽取并发
	maxSections    = 40  // 大纲章节上限
	maxItemRunes   = 400 // 单条要求截断
)

// segment 一段抽取输入
type segment struct {
	Label string // "招标文件.pdf（第3-15页）"
	Text  string
}

// segItem 分段抽取的原始要求项
type segItem struct {
	Category string `json:"category"` // qualification/technical/commercial/scoring/format/disqualifier/info
	Text     string `json:"text"`
	Detail   string `json:"detail,omitempty"` // 评分细则（scoring）
	Score    string `json:"score,omitempty"`  // 分值原文（scoring）
	Page     string `json:"page,omitempty"`
}

// segInfo 分段抽出的项目信息
type segInfo struct {
	ProjectName string `json:"projectName"`
	TenderNo    string `json:"tenderNo"`
	Purchaser   string `json:"purchaser"`
	Budget      string `json:"budget"`
	Deadline    string `json:"deadline"`
	DeliverDays string `json:"deliverDays"`
	Overview    string `json:"overview"`
}

// segOut 分段抽取结果
type segOut struct {
	IsTender bool      `json:"isTender"`
	Info     segInfo   `json:"info"`
	Items    []segItem `json:"items"`
}

// outlineGenOut 大纲生成结果
type outlineGenOut struct {
	Outline []OutlineSection `json:"outline"`
	Missing []string         `json:"missing"`
}

// Extract 分析入口：解析后的文档文本 → 结构化 Analysis（不含图片资产，由 service 补充）。
// progress 可为 nil。
func Extract(ctx context.Context, llm Llm, docs []DocInput, notes string, progress func(string)) (*Analysis, error) {
	if llm == nil {
		return nil, fmt.Errorf("biddoc: LLM 未装配")
	}
	segs := buildSegments(docs, segMaxChars)
	if len(segs) == 0 {
		return nil, fmt.Errorf("biddoc: 解析文本为空")
	}
	report(progress, fmt.Sprintf("招标文件解析：共 %d 段，逐段抽取要求中…", len(segs)))

	// ① 并发分段抽取
	results := make([]segOut, len(segs))
	errs := make([]error, len(segs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, extractWorkers)
	for i, seg := range segs {
		wg.Add(1)
		go func(i int, seg segment) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var out segOut
			if err := chatJSONRetry(ctx, llm, extractSystemPrompt, seg.Label+"\n\n"+seg.Text, &out); err != nil {
				errs[i] = err
				return
			}
			results[i] = out
		}(i, seg)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("第 %d 段（%s）抽取失败: %w", i+1, segs[i].Label, err)
		}
	}

	// ② 合并 + 编号
	a := &Analysis{Notes: notes}
	for _, doc := range docs {
		a.SourceFiles = append(a.SourceFiles, doc.FileName)
	}
	info := segInfo{}
	var raw []segItem
	for _, r := range results {
		if r.IsTender {
			a.IsTender = true
		}
		mergeSegInfo(&info, r.Info)
		raw = append(raw, r.Items...)
	}
	raw = dedupeItems(raw)

	// ③ 非招标文件容错：整体要点总结后返回
	if !a.IsTender && len(raw) == 0 {
		report(progress, "未检出招标文件特征，转为素材文档总结…")
		a.Overview = summarizeDocs(ctx, llm, docs)
		return a, nil
	}

	a.ProjectName = info.ProjectName
	a.TenderNo = info.TenderNo
	a.Purchaser = info.Purchaser
	a.Budget = info.Budget
	a.Deadline = info.Deadline
	a.DeliverDays = info.DeliverDays
	a.Overview = info.Overview

	// 分类编号：q*=资格 t*=技术 c*=商务 sc*=评分
	qn, tn, cn, sn := 0, 0, 0, 0
	for _, it := range raw {
		switch it.Category {
		case "qualification":
			qn++
			a.Qualifications = append(a.Qualifications, Requirement{
				ID: fmt.Sprintf("q%d", qn), Text: clipRunes(it.Text, maxItemRunes), Page: it.Page})
		case "technical":
			tn++
			a.TechnicalReqs = append(a.TechnicalReqs, Requirement{
				ID: fmt.Sprintf("t%d", tn), Text: clipRunes(it.Text, maxItemRunes), Page: it.Page, Remark: it.Detail})
		case "commercial":
			cn++
			a.CommercialReqs = append(a.CommercialReqs, Requirement{
				ID: fmt.Sprintf("c%d", cn), Text: clipRunes(it.Text, maxItemRunes), Page: it.Page})
		case "scoring":
			sn++
			a.Scoring = append(a.Scoring, ScoringItem{
				ID: fmt.Sprintf("sc%d", sn), Item: clipRunes(it.Text, 200),
				Score: it.Score, Criteria: clipRunes(it.Detail, 600), Page: it.Page})
		case "format":
			a.FormatReqs = append(a.FormatReqs, clipRunes(it.Text, maxItemRunes))
		case "disqualifier":
			a.Disqualifiers = append(a.Disqualifiers, clipRunes(it.Text, maxItemRunes))
		}
	}
	report(progress, fmt.Sprintf("抽取完成：资格 %d 条、技术 %d 条、商务 %d 条、评分项 %d 条，生成标书大纲中…",
		len(a.Qualifications), len(a.TechnicalReqs), len(a.CommercialReqs), len(a.Scoring)))

	// ④ 大纲生成（失败/为空时回退标准骨架）
	a.Outline, a.Missing = genOutline(ctx, llm, a)
	if len(a.Outline) == 0 {
		a.Outline = DefaultOutline()
	}
	if len(a.Missing) == 0 {
		a.Missing = defaultMissing
	}
	report(progress, fmt.Sprintf("大纲生成完成：共 %d 个章节。", len(a.Outline)))
	return a, nil
}

// SummarizeDoc 非招标文档的要点总结（素材收录用）
func SummarizeDoc(ctx context.Context, llm Llm, name, text string) string {
	if llm == nil || strings.TrimSpace(text) == "" {
		return ""
	}
	clip := clipRunes(text, 8000)
	out, err := llm.Chat(ctx,
		"你是投标资料管理员。用 3-6 条要点总结这份文档中与投标相关的关键信息（公司资质/业绩/产品参数/服务承诺等），没有就总结文档主旨。",
		"文档："+name+"\n\n"+clip, 0.2)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// ---------- 内部 ----------

func summarizeDocs(ctx context.Context, llm Llm, docs []DocInput) string {
	var b strings.Builder
	for _, d := range docs {
		fprintf(&b, "【%s】\n%s\n\n", d.FileName, clipRunes(d.Text, 3000))
	}
	out, err := llm.Chat(ctx,
		"你是投标资料管理员。以下文档未检出招标文件特征，请分别用 2-4 条要点总结每份文档的关键内容（作为投标素材收录）。",
		b.String(), 0.2)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// genOutline 大纲生成；失败时返回 nil（调用方回退默认骨架）
func genOutline(ctx context.Context, llm Llm, a *Analysis) ([]OutlineSection, []string) {
	var b strings.Builder
	fprintf(&b, "项目信息：项目名=%s 编号=%s 招标人=%s 预算=%s 截止=%s 交付=%s\n概况：%s\n\n",
		orEmpty(a.ProjectName), orEmpty(a.TenderNo), orEmpty(a.Purchaser),
		orEmpty(a.Budget), orEmpty(a.Deadline), orEmpty(a.DeliverDays), orEmpty(a.Overview))
	fprintf(&b, "用户补充说明：%s\n\n", orEmpty(a.Notes))
	if len(a.Qualifications) > 0 {
		fprintf(&b, "【资格要求】\n%s\n", ReqsText(a.Qualifications))
	}
	if len(a.TechnicalReqs) > 0 {
		fprintf(&b, "\n【技术需求】\n%s\n", ReqsText(a.TechnicalReqs))
	}
	if len(a.CommercialReqs) > 0 {
		fprintf(&b, "\n【商务要求】\n%s\n", ReqsText(a.CommercialReqs))
	}
	if len(a.Scoring) > 0 {
		fprintf(&b, "\n【评分标准】（大纲必须让每个 scN 至少被一个章节覆盖）\n%s\n", ScoringText(a.Scoring))
	}
	if len(a.FormatReqs) > 0 {
		fprintf(&b, "\n【格式要求】\n%s\n", StrListText(a.FormatReqs))
	}
	if len(a.Disqualifiers) > 0 {
		fprintf(&b, "\n【废标条款】（撰写时必须规避）\n%s\n", StrListText(a.Disqualifiers))
	}

	var out outlineGenOut
	if err := chatJSONRetry(ctx, llm, outlineSystemPrompt, b.String(), &out); err != nil {
		return nil, nil
	}
	// 清洗：level/字数/ID
	for i := range out.Outline {
		s := &out.Outline[i]
		if s.Level < 1 {
			s.Level = 1
		}
		if s.Level > 3 {
			s.Level = 3
		}
		s.Title = strings.TrimSpace(s.Title)
		if s.TargetWords <= 0 {
			s.TargetWords = 800
		}
		if s.TargetWords > 4000 {
			s.TargetWords = 4000
		}
		s.ID = fmt.Sprintf("s%d", i+1)
	}
	// 丢弃空标题章节
	cleaned := out.Outline[:0]
	for _, s := range out.Outline {
		if s.Title != "" {
			cleaned = append(cleaned, s)
		}
	}
	// 重新编号
	for i := range cleaned {
		cleaned[i].ID = fmt.Sprintf("s%d", i+1)
	}
	if len(cleaned) > maxSections {
		cleaned = cleaned[:maxSections]
	}
	return cleaned, out.Missing
}

// DefaultOutline 兜底标准骨架（大纲生成失败时用）
func DefaultOutline() []OutlineSection {
	return []OutlineSection{
		{ID: "s1", Level: 1, Title: "第一章 投标函", TargetWords: 400, Notes: "按招标文件格式要求起草投标函；报价留【待补充】占位"},
		{ID: "s2", Level: 1, Title: "第二章 开标一览表", TargetWords: 300, Notes: "报价表，金额留【待补充】占位"},
		{ID: "s3", Level: 1, Title: "第三章 资格证明文件", TargetWords: 800, Notes: "营业执照、资质证书、业绩证明等；有图片素材时逐一嵌入并配图注"},
		{ID: "s4", Level: 1, Title: "第四章 技术方案", TargetWords: 2500, Notes: "按招标技术需求逐项响应展开"},
		{ID: "s5", Level: 1, Title: "第五章 商务响应", TargetWords: 1000, Notes: "交付期、付款方式、验收标准响应"},
		{ID: "s6", Level: 1, Title: "第六章 服务方案与实施计划", TargetWords: 1200, Notes: "售后/培训/实施排期"},
		{ID: "s7", Level: 1, Title: "第七章 项目团队与组织架构", TargetWords: 800, Notes: "团队配置；有组织架构图素材时嵌入"},
		{ID: "s8", Level: 1, Title: "第八章 类似业绩案例", TargetWords: 800, Notes: "同类项目业绩；有案例图片素材时嵌入"},
	}
}

var defaultMissing = []string{
	"具体投标报价（金额大小写）",
	"法定代表人签字与公章（打印后补盖）",
	"按招标文件要求核对的资质证书扫描件",
}

// buildSegments 文档文本 → 分段（段落边界对齐；标签带页码范围）
func buildSegments(docs []DocInput, maxChars int) []segment {
	var segs []segment
	for _, doc := range docs {
		if strings.TrimSpace(doc.Text) == "" {
			continue
		}
		paras := strings.Split(doc.Text, "\n\n")
		var cur strings.Builder
		curPages := []int{}
		flush := func() {
			if cur.Len() == 0 {
				return
			}
			label := doc.FileName
			if len(curPages) > 0 {
				label += fmt.Sprintf("（第%d-%d页）", curPages[0], curPages[len(curPages)-1])
			}
			segs = append(segs, segment{Label: label, Text: cur.String()})
			cur.Reset()
			curPages = nil
		}
		for _, p := range paras {
			// 页码标记更新段内页范围
			for _, pg := range pageMarkers(p) {
				if len(curPages) == 0 || pg > curPages[len(curPages)-1] {
					curPages = append(curPages, pg)
				}
			}
			if cur.Len()+len(p)+2 > maxChars && cur.Len() > 0 {
				flush()
			}
			if cur.Len() > 0 {
				cur.WriteString("\n\n")
			}
			cur.WriteString(p)
			// 单段超长：硬切
			for cur.Len() > maxChars*2 {
				over := cur.String()
				cut := cutAtBoundary(over, maxChars)
				segs = append(segs, segment{Label: doc.FileName, Text: over[:cut]})
				rest := over[cut:]
				cur.Reset()
				cur.WriteString(rest)
			}
		}
		flush()
	}
	if len(segs) > segHardCap {
		head := segs[:segHeadKeep]
		tail := segs[len(segs)-segHeadKeep:]
		segs = append(append([]segment{}, head...), tail...)
	}
	return segs
}

// cutAtBoundary 在 max 附近找换行/句号边界
func cutAtBoundary(s string, max int) int {
	if len(s) <= max {
		return len(s)
	}
	cut := strings.LastIndexAny(s[:max], "\n。；;")
	if cut < max/2 {
		cut = max
	}
	return cut
}

// pageMarkers 提取段落中的【第N页】标记
func pageMarkers(p string) []int {
	var out []int
	for i := 0; i < len(p); i++ {
		if strings.HasPrefix(p[i:], "【第") {
			rest := p[i+len("【第"):]
			j := strings.Index(rest, "页】")
			if j > 0 && j <= 5 {
				n := 0
				for _, r := range rest[:j] {
					if r < '0' || r > '9' {
						n = -1
						break
					}
					n = n*10 + int(r-'0')
				}
				if n > 0 {
					out = append(out, n)
				}
			}
		}
	}
	return out
}

// mergeSegInfo 非空字段覆盖合并
func mergeSegInfo(dst *segInfo, src segInfo) {
	setIf := func(cur *string, v string) {
		if strings.TrimSpace(v) != "" && strings.TrimSpace(*cur) == "" {
			*cur = v
		}
	}
	setIf(&dst.ProjectName, src.ProjectName)
	setIf(&dst.TenderNo, src.TenderNo)
	setIf(&dst.Purchaser, src.Purchaser)
	setIf(&dst.Budget, src.Budget)
	setIf(&dst.Deadline, src.Deadline)
	setIf(&dst.DeliverDays, src.DeliverDays)
	if strings.TrimSpace(dst.Overview) == "" {
		dst.Overview = src.Overview
	}
}

// dedupeItems 归一化去重：完全同文去重 + 包含关系去短
func dedupeItems(items []segItem) []segItem {
	type box struct {
		it   segItem
		key  string
		keep bool
	}
	boxes := make([]*box, 0, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.Text) == "" {
			continue
		}
		if it.Category == "" {
			it.Category = "info"
		}
		boxes = append(boxes, &box{it: it, key: normalizeKey(it.Text), keep: true})
	}
	// 同键保留首条
	seen := map[string]bool{}
	for _, b := range boxes {
		if seen[b.key] {
			b.keep = false
			continue
		}
		seen[b.key] = true
	}
	// 包含关系：同类别内，key 是另一条子串 → 丢弃短的
	for i, bi := range boxes {
		if !bi.keep || len(bi.key) < 16 {
			continue
		}
		for j, bj := range boxes {
			if i == j || !bj.keep || bi.it.Category != bj.it.Category {
				continue
			}
			if len(bi.key) > len(bj.key) && strings.Contains(bi.key, bj.key) {
				bj.keep = false
			}
		}
	}
	out := make([]segItem, 0, len(boxes))
	for _, b := range boxes {
		if b.keep {
			out = append(out, b.it)
		}
	}
	// 稳定排序：资格→技术→商务→评分→格式→废标→其他
	order := map[string]int{"qualification": 0, "technical": 1, "commercial": 2, "scoring": 3, "format": 4, "disqualifier": 5, "info": 6}
	sort.SliceStable(out, func(i, j int) bool { return order[out[i].Category] < order[out[j].Category] })
	return out
}

// normalizeKey 去空白的小写键
func normalizeKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '　' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// chatJSONRetry ChatJSON 失败重试一次（模型偶发输出坏 JSON）
func chatJSONRetry(ctx context.Context, llm Llm, system, user string, out any) error {
	err := llm.ChatJSON(ctx, system, user, out)
	if err == nil {
		return nil
	}
	return llm.ChatJSON(ctx, system+"（注意：严格输出合法 JSON，不要输出任何多余文字）", user, out)
}

func report(progress func(string), msg string) {
	if progress != nil {
		progress(msg)
	}
}

func orEmpty(s string) string { return strings.TrimSpace(s) }

// clipRunes 按字符截断
func clipRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
