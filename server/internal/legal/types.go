package legal

import (
	"context"
	"strings"
)

/*
 * legal：合同审查的纯逻辑包。
 *
 * 流水线：合同全文分段 → 并发 LLM 逐段审查（立场注入，产出结构化 findings）→
 * 合并去重排序 → 综合评估 → docx 审查报告（风险着色）+ 聊天摘要。
 * 外部依赖（LLM、文件解析）由 service 层注入。
 */

// Llm 嵌套生成模型（service 层用 aiclient.Client 适配）
type Llm interface {
	Chat(ctx context.Context, system, user string, temperature float64) (string, error)
	ChatJSON(ctx context.Context, system, user string, out any) error
}

// DocInput 一份合同文本（service 由 docparse 组装，含【第N页】标记）
type DocInput struct {
	FileName string
	Text     string
}

// Finding 一条审查发现
type Finding struct {
	Clause     string `json:"clause"`     // 条款位置（如"第八条 违约责任"）
	Page       string `json:"page"`       // 来源页
	Quote      string `json:"quote"`      // 条款原文摘录（≤80字）
	Issue      string `json:"issue"`      // 风险分析
	Risk       string `json:"risk"`       // high / medium / low
	Suggestion string `json:"suggestion"` // 具体修改建议（可直接替换的条款文本）
	Category   string `json:"category"`   // 分类（见 categories）
}

// 风险等级
const (
	RiskHigh   = "high"
	RiskMedium = "medium"
	RiskLow    = "low"
)

// RiskCn 风险等级中文
func RiskCn(r string) string {
	switch r {
	case RiskHigh:
		return "高"
	case RiskMedium:
		return "中"
	case RiskLow:
		return "低"
	}
	return "低"
}

// categories 审查分类体系
var categories = []string{
	"主体资格", "价款支付", "交付验收", "质保售后", "违约责任",
	"知识产权", "保密条款", "争议解决", "解除终止", "其他",
}

// ReviewInfo 合同基本信息
type ReviewInfo struct {
	ContractName string `json:"contractName"`
	ContractType string `json:"contractType"`
	PartyA       string `json:"partyA"`
	PartyB       string `json:"partyB"`
	Amount       string `json:"amount"`
	Term         string `json:"term"`
	SignDate     string `json:"signDate"`
}

// Assessment 综合评估
type Assessment struct {
	OverallRisk string   `json:"overallRisk"` // 高/中/低
	Conclusion  string   `json:"conclusion"`  // 综合结论（120-300字）
	Priorities  []string `json:"priorities"`  // 谈判优先级（按重要性排序的建议）
}

// ReviewResult 审查结果
type ReviewResult struct {
	Info       ReviewInfo
	Findings   []Finding // 已按风险等级排序
	Missing    []string  // 缺失的保护性条款
	Assessment *Assessment
	Position   string // 审查立场
	Focus      string // 用户特别关注
	Files      []string
}

// HighCount 高风险条数
func (r *ReviewResult) HighCount() int { return countRisk(r, RiskHigh) }

// MediumCount 中风险条数
func (r *ReviewResult) MediumCount() int { return countRisk(r, RiskMedium) }

func countRisk(r *ReviewResult, risk string) int {
	n := 0
	for _, f := range r.Findings {
		if f.Risk == risk {
			n++
		}
	}
	return n
}

// PositionCn 立场显示
func PositionCn(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "中立（未指定立场）"
	}
	return p
}
