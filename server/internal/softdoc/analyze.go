package softdoc

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

/*
 * analyze.go：代码扫描 → LLM 软件画像（名称候选/功能模块/技术特点/开发环境）。
 */

// SoftwareProfile LLM 分析出的软件画像
type SoftwareProfile struct {
	NameCandidates []string `json:"nameCandidates"`
	ShortName      string   `json:"shortName"`
	Category       string   `json:"category"`
	Functions      []string `json:"functions"`
	TechFeatures   string   `json:"techFeatures"` // 申请表「功能与技术特点」正文
	HardwareEnv    string   `json:"hardwareEnv"`
	SoftwareEnv    string   `json:"softwareEnv"`
	Language       string   `json:"language"`
	Summary        string   `json:"summary"`
}

// AnalyzeSoftware 代码画像分析（nameHint 为用户指定的软件名，可空）
func AnalyzeSoftware(ctx context.Context, llm Llm, scan *CodeScan, nameHint string) (*SoftwareProfile, error) {
	if llm == nil {
		return nil, fmt.Errorf("softdoc: LLM 未装配")
	}
	if scan == nil || scan.TotalLines == 0 {
		return nil, fmt.Errorf("softdoc: 无有效源代码")
	}

	var b strings.Builder
	fprintf(&b, "软件名（用户指定）：%s\n", orDash(nameHint))
	fprintf(&b, "源代码规模：共 %d 个代码文件、%d 行\n", len(scan.Files), scan.TotalLines)
	// 语言分布（降序）
	type kv struct {
		k string
		v int
	}
	var langs []kv
	for ext, lines := range scan.Languages {
		langs = append(langs, kv{codeExts[ext] + "（" + ext + "）", lines})
	}
	sort.Slice(langs, func(i, j int) bool { return langs[i].v > langs[j].v })
	b.WriteString("语言分布：\n")
	for i, l := range langs {
		if i >= 8 {
			break
		}
		fprintf(&b, "- %s：%d 行\n", l.k, l.v)
	}
	if len(scan.MainFiles) > 0 {
		fprintf(&b, "\n入口文件：%s\n", strings.Join(clipStrList(scan.MainFiles, 6), "、"))
	}
	if len(scan.Tree) > 0 {
		b.WriteString("\n目录结构：\n")
		b.WriteString(strings.Join(clipStrList(scan.Tree, 60), "\n"))
		b.WriteString("\n")
	}
	if len(scan.Manifests) > 0 {
		b.WriteString("\n项目清单文件：\n")
		for _, m := range scan.Manifests {
			fprintf(&b, "\n【%s】\n%s\n", m.Path, m.Content)
		}
	}

	var profile SoftwareProfile
	if err := llm.ChatJSON(ctx, analyzeSystemPrompt, b.String(), &profile); err != nil {
		return nil, fmt.Errorf("软件画像分析失败: %w", err)
	}
	if strings.TrimSpace(nameHint) != "" {
		// 用户指定名优先：去重后置顶
		profile.NameCandidates = append([]string{nameHint}, profile.NameCandidates...)
	}
	if len(profile.Functions) == 0 {
		profile.Functions = []string{"系统登录与权限", "基础数据管理", "业务处理", "统计报表"}
	}
	if len(profile.NameCandidates) == 0 {
		profile.NameCandidates = []string{""}
	}
	return &profile, nil
}

// GenerateManualMarkdown 用户手册 markdown（截图目录注入，LLM 插 [[img:shotN|…]]）
func GenerateManualMarkdown(ctx context.Context, llm Llm, profile *SoftwareProfile, info *CopyrightInfo, shots []ShotAsset) (string, error) {
	var b strings.Builder
	fprintf(&b, "软件名称：%s %s\n", info.SoftwareName, info.Version)
	fprintf(&b, "软件定位：%s\n\n", orDash(profile.Summary))
	b.WriteString("功能模块清单（手册核心章节，逐一成节）：\n")
	for i, f := range profile.Functions {
		fprintf(&b, "%d. %s\n", i+1, f)
	}
	fprintf(&b, "\n运行环境参考（手册第二章用）：\n- 硬件：%s\n- 软件：%s\n- 编程语言：%s\n",
		orDash(profile.HardwareEnv), orDash(profile.SoftwareEnv), orDash(profile.Language))

	if len(shots) > 0 {
		b.WriteString("\n可用界面截图（在对应功能节单独一行写 [[img:截图ID|13|图注]] 嵌入）：\n")
		for _, s := range shots {
			desc := s.Desc
			if desc == "" {
				desc = "（无描述，按文件名判断）"
			}
			fprintf(&b, "- %s｜%s｜%s\n", s.ID, s.Name, desc)
		}
	} else {
		b.WriteString("\n可用界面截图：无——每个功能操作节末尾写【请补充：xx功能界面截图】占位。\n")
	}
	b.WriteString("\n现在输出用户手册全文 markdown：\n")

	md, err := llm.Chat(ctx, manualSystemPrompt, b.String(), 0.4)
	if err != nil {
		return "", fmt.Errorf("用户手册生成失败: %w", err)
	}
	return strings.TrimSpace(md), nil
}

// ---------- 共用小工具 ----------

func fprintf(b *strings.Builder, format string, args ...any) {
	_, _ = fmt.Fprintf(b, format, args...)
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "（未提供）"
	}
	return strings.TrimSpace(s)
}

func clipStrList(in []string, n int) []string {
	if len(in) <= n {
		return in
	}
	out := append([]string{}, in[:n]...)
	return append(out, "…")
}
