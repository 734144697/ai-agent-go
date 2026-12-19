package legal

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

/*
 * review.go：合同审查流水线——分段 → 并发逐段审查 → 合并去重 → 综合评估。
 * 长合同友好：段边界对齐段落，标签带页码范围；分段上限内取头尾。
 */

const (
	segMaxChars   = 20000 // 单段审查上限（字符）
	segHardCap    = 20    // 分段总数上限
	segHeadKeep   = 10
	reviewWorkers = 3
	maxQuoteRunes = 80
	maxFindingCap = 200 // findings 合并上限
)

// segOut 分段审查结果
type segOut struct {
	Info     ReviewInfo `json:"info"`
	Findings []Finding  `json:"findings"`
	Missing  []string   `json:"missing"`
}

// Review 审查入口。position 为审查立场（如"甲方（采购方）"），空=中立。
// focus 为用户特别关注点；background 为交易背景。progress 可为 nil。
func Review(ctx context.Context, llm Llm, docs []DocInput, position, focus, background string, progress func(string)) (*ReviewResult, error) {
	if llm == nil {
		return nil, fmt.Errorf("legal: LLM 未装配")
	}
	segs := buildSegments(docs, segMaxChars)
	if len(segs) == 0 {
		return nil, fmt.Errorf("legal: 合同文本为空")
	}
	report(progress, fmt.Sprintf("合同审查：共 %d 段，逐段审查中…", len(segs)))

	pos := positionCnForPrompt(position)
	system := strings.ReplaceAll(reviewSystemPrompt, "{POSITION}", pos)

	// ① 并发逐段审查
	results := make([]segOut, len(segs))
	errs := make([]error, len(segs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, reviewWorkers)
	for i, seg := range segs {
		wg.Add(1)
		go func(i int, seg segment) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var out segOut
			user := seg.Label + "\n"
			if strings.TrimSpace(focus) != "" {
				user += "\n用户特别关注：" + focus + "\n"
			}
			user += "\n" + seg.Text
			if err := chatJSONRetry(ctx, llm, system, user, &out); err != nil {
				errs[i] = err
				return
			}
			results[i] = out
		}(i, seg)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("第 %d 段（%s）审查失败: %w", i+1, segs[i].Label, err)
		}
	}

	// ② 合并
	res := &ReviewResult{Position: position, Focus: focus}
	for _, doc := range docs {
		res.Files = append(res.Files, doc.FileName)
	}
	info := ReviewInfo{}
	var raw []Finding
	for _, r := range results {
		mergeInfo(&info, r.Info)
		raw = append(raw, cleanFindings(r.Findings)...)
		res.Missing = append(res.Missing, r.Missing...)
	}
	res.Info = info
	res.Findings = dedupeAndSort(raw)
	res.Missing = dedupStrs(res.Missing)
	report(progress, fmt.Sprintf("审查完成：发现风险 %d 条（高 %d / 中 %d / 低 %d），生成综合评估…",
		len(res.Findings), res.HighCount(), res.MediumCount(), len(res.Findings)-res.HighCount()-res.MediumCount()))

	// ③ 综合评估
	res.Assessment = assess(ctx, llm, res, background)
	return res, nil
}

// assess 综合评估（失败降级为机械结论，不阻断报告）
func assess(ctx context.Context, llm Llm, r *ReviewResult, background string) *Assessment {
	var b strings.Builder
	fprintf(&b, "合同：%s（%s）｜甲方：%s｜乙方：%s｜金额：%s｜期限：%s\n",
		orDash(r.Info.ContractName), orDash(r.Info.ContractType), orDash(r.Info.PartyA), orDash(r.Info.PartyB), orDash(r.Info.Amount), orDash(r.Info.Term))
	fprintf(&b, "审查立场：%s\n", PositionCn(r.Position))
	if background != "" {
		fprintf(&b, "交易背景：%s\n", background)
	}
	fprintf(&b, "\n风险发现（按等级排序）：\n")
	for i, f := range r.Findings {
		fprintf(&b, "%d.【%s】%s（%s）： %s｜建议： %s\n",
			i+1, RiskCn(f.Risk), f.Clause, f.Category, clip(f.Issue, 100), clip(f.Suggestion, 100))
	}
	if len(r.Missing) > 0 {
		fprintf(&b, "\n缺失条款：\n%s", listText(r.Missing))
	}

	var a Assessment
	if err := llm.ChatJSON(ctx, assessSystemPrompt, b.String(), &a); err != nil {
		// 降级：机械结论
		a.OverallRisk = overallByCount(r)
		a.Conclusion = fmt.Sprintf("共发现 %d 条风险条款（高风险 %d 条）、%d 条缺失保护条款。%s",
			len(r.Findings), r.HighCount(), len(r.Missing), signAdvice(r))
		if len(r.Findings) > 0 {
			for _, f := range r.Findings {
				if f.Risk == RiskHigh {
					a.Priorities = append(a.Priorities, clip(fmt.Sprintf("优先处理：%s——%s", f.Clause, f.Issue), 120))
				}
			}
			if len(a.Priorities) > 5 {
				a.Priorities = a.Priorities[:5]
			}
		}
	}
	if a.OverallRisk == "" {
		a.OverallRisk = overallByCount(r)
	}
	return &a
}

// ---------- 内部 ----------

// segment 一段审查输入
type segment struct {
	Label string
	Text  string
}

// buildSegments 文档文本 → 分段（段落边界对齐；超上限取头尾）
func buildSegments(docs []DocInput, maxChars int) []segment {
	var segs []segment
	for _, doc := range docs {
		if strings.TrimSpace(doc.Text) == "" {
			continue
		}
		paras := strings.Split(doc.Text, "\n\n")
		var cur strings.Builder
		flush := func() {
			if cur.Len() == 0 {
				return
			}
			segs = append(segs, segment{Label: doc.FileName, Text: cur.String()})
			cur.Reset()
		}
		for _, p := range paras {
			if cur.Len()+len(p)+2 > maxChars && cur.Len() > 0 {
				flush()
			}
			if cur.Len() > 0 {
				cur.WriteString("\n\n")
			}
			cur.WriteString(p)
			for cur.Len() > maxChars*2 { // 单段超长硬切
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

// cleanFindings 字段清洗 + 风险等级归一
func cleanFindings(in []Finding) []Finding {
	var out []Finding
	for _, f := range in {
		f.Clause = strings.TrimSpace(f.Clause)
		f.Quote = clip(strings.TrimSpace(f.Quote), 120)
		f.Issue = strings.TrimSpace(f.Issue)
		f.Suggestion = strings.TrimSpace(f.Suggestion)
		if f.Clause == "" && f.Quote == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(f.Risk)) {
		case RiskHigh, "高":
			f.Risk = RiskHigh
		case RiskMedium, "中":
			f.Risk = RiskMedium
		default:
			f.Risk = RiskLow
		}
		if f.Category == "" {
			f.Category = "其他"
		}
		out = append(out, f)
	}
	return out
}

// dedupeAndSort 归一化去重（clause+quote 包含关系）+ 风险等级排序 + 上限
func dedupeAndSort(in []Finding) []Finding {
	type box struct {
		f    Finding
		key  string
		keep bool
	}
	boxes := make([]*box, 0, len(in))
	for _, f := range in {
		key := normalizeKey(f.Clause + "|" + f.Quote)
		boxes = append(boxes, &box{f: f, key: key, keep: true})
	}
	seen := map[string]bool{}
	for _, b := range boxes {
		if seen[b.key] {
			b.keep = false
			continue
		}
		seen[b.key] = true
	}
	// 同条款近似引文：包含关系去短（高风险优先保留）
	for i, bi := range boxes {
		if !bi.keep {
			continue
		}
		for j, bj := range boxes {
			if i == j || !bj.keep {
				continue
			}
			sameClause := normalizeKey(bi.f.Clause) == normalizeKey(bj.f.Clause)
			if sameClause && len(bi.key) > len(bj.key) && strings.Contains(bi.key, bj.key) {
				bj.keep = false
			}
		}
	}
	var out []Finding
	for _, b := range boxes {
		if b.keep {
			out = append(out, b.f)
		}
	}
	rank := map[string]int{RiskHigh: 0, RiskMedium: 1, RiskLow: 2}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Risk] < rank[out[j].Risk] })
	if len(out) > maxFindingCap {
		out = out[:maxFindingCap]
	}
	return out
}

func normalizeKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if strings.ContainsRune(" \t\n\r　:：，,。.\"“”‘’；;（）()【】[]", r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func mergeInfo(dst *ReviewInfo, src ReviewInfo) {
	setIf := func(cur *string, v string) {
		if strings.TrimSpace(v) != "" && strings.TrimSpace(*cur) == "" {
			*cur = v
		}
	}
	setIf(&dst.ContractName, src.ContractName)
	setIf(&dst.ContractType, src.ContractType)
	setIf(&dst.PartyA, src.PartyA)
	setIf(&dst.PartyB, src.PartyB)
	setIf(&dst.Amount, src.Amount)
	setIf(&dst.Term, src.Term)
	setIf(&dst.SignDate, src.SignDate)
}

func overallByCount(r *ReviewResult) string {
	switch {
	case r.HighCount() >= 3 || (r.HighCount() >= 1 && len(r.Missing) >= 5):
		return "高"
	case r.HighCount() >= 1 || r.MediumCount() >= 4 || len(r.Missing) >= 3:
		return "中"
	default:
		return "低"
	}
}

func signAdvice(r *ReviewResult) string {
	switch overallByCount(r) {
	case "高":
		return "整体风险较高，不建议按现稿签署，请先完成高风险条款修改。"
	case "中":
		return "修改中高风险条款并补充缺失保护条款后可以签署。"
	default:
		return "整体风险可控，按建议微调后可以签署。"
	}
}

func positionCnForPrompt(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "委托方（立场未指定，请按双方各自视角审阅并注明利于哪方）"
	}
	return p
}

func chatJSONRetry(ctx context.Context, llm Llm, system, user string, out any) error {
	if err := llm.ChatJSON(ctx, system, user, out); err == nil {
		return nil
	}
	return llm.ChatJSON(ctx, system+"\n（注意：严格输出合法 JSON，不要输出任何多余文字）", user, out)
}

func report(progress func(string), msg string) {
	if progress != nil {
		progress(msg)
	}
}

func fprintf(b *strings.Builder, format string, args ...any) {
	_, _ = fmt.Fprintf(b, format, args...)
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "（未注明）"
	}
	return strings.TrimSpace(s)
}

func listText(items []string) string {
	var b strings.Builder
	for _, s := range items {
		fprintf(&b, "- %s\n", s)
	}
	return b.String()
}

func dedupStrs(in []string) []string {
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
	if len(out) > 30 {
		out = out[:30]
	}
	return out
}
