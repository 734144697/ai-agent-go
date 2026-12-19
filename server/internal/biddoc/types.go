package biddoc

import (
	"context"
	"fmt"
	"strings"
)

/*
 * biddoc：标书撰写工具的纯逻辑包（无 service/repository 依赖，可完整单测）。
 *
 * 流水线：extract（招标文件要求抽取+大纲）→ draft（逐章并行起草）→
 * render（汇总+合规附录）→ docx（纯 Go OOXML 渲染）。
 * 外部依赖（LLM、知识检索、文件字节）全部以接口注入，由 service.BidService 装配。
 */

// Llm 嵌套生成模型（service 层用 aiclient.Client 适配）
type Llm interface {
	// Chat 按系统提示+用户输入生成文本（temperature 0-1）
	Chat(ctx context.Context, system, user string, temperature float64) (string, error)
	// ChatJSON 生成并解析 JSON（内部固定低温度）
	ChatJSON(ctx context.Context, system, user string, out any) error
}

// KbSource 标书素材检索（service 层闭包组织/用户/agent 身份后实现）
type KbSource interface {
	// Retrieve 检索知识库素材（query 为空时实现方应返回 nil）
	Retrieve(ctx context.Context, query string, topK int) ([]Hit, error)
}

// Hit 一条知识检索命中（图片切片的 Content 为入库时 VLM 生成的描述，
// ImageFileID 指向 files 表图片原件——渲染时取回嵌入标书）
type Hit struct {
	DocName     string
	Content     string
	ChunkType   string // text / table / image
	ImageFileID string // 图片切片的文件 ID（十进制字符串；空=非图片）
	ImageName   string
	Score       float64
}

// Requirement 一条招标要求（资格/技术/商务）
type Requirement struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Page   string `json:"page,omitempty"`
	Remark string `json:"remark,omitempty"` // 抽取时的补充说明（响应难点等）
}

// ScoringItem 一条评分标准
type ScoringItem struct {
	ID       string `json:"id"`
	Item     string `json:"item"`               // 评分项名称
	Score    string `json:"score"`              // 分值（保留原文，如 "10" / "10-15分"）
	Criteria string `json:"criteria,omitempty"` // 评分细则
	Page     string `json:"page,omitempty"`
}

// OutlineSection 标书大纲的一章
type OutlineSection struct {
	ID          string   `json:"id"`    // s1, s2...
	Level       int      `json:"level"` // 1=章 2=节 3=小节
	Title       string   `json:"title"`
	TargetWords int      `json:"targetWords"`          // 目标字数（0=默认 800）
	Notes       string   `json:"notes,omitempty"`      // 撰写要点
	ScoringIDs  []string `json:"scoringIds,omitempty"` // 覆盖的评分项 ID
	ReqIDs      []string `json:"reqIds,omitempty"`     // 覆盖的技术/商务/资格要求 ID
}

// ImageAsset 可嵌入标书的图片资产
type ImageAsset struct {
	ID     string `json:"id"`               // 引用标记用（a1, a2...；知识库图片为 kb:<fileID>）
	Source string `json:"source"`           // file=沙箱路径 / kb=知识库文件
	Path   string `json:"path,omitempty"`   // source=file 时的沙箱绝对路径
	FileID string `json:"fileId,omitempty"` // source=kb 时的 files 表 ID
	Name   string `json:"name"`             // 文件名（图注素材）
	Desc   string `json:"desc,omitempty"`   // VLM 生成的图片描述
}

// Analysis 招标文件分析结果（analyze 阶段产出，JSON 持久化到沙箱跨轮复用）
type Analysis struct {
	ProjectName    string           `json:"projectName"`
	TenderNo       string           `json:"tenderNo,omitempty"`
	Purchaser      string           `json:"purchaser,omitempty"`
	Budget         string           `json:"budget,omitempty"`
	Deadline       string           `json:"deadline,omitempty"`
	DeliverDays    string           `json:"deliverDays,omitempty"`
	Overview       string           `json:"overview,omitempty"`
	Qualifications []Requirement    `json:"qualifications,omitempty"`
	TechnicalReqs  []Requirement    `json:"technicalReqs,omitempty"`
	CommercialReqs []Requirement    `json:"commercialReqs,omitempty"`
	Scoring        []ScoringItem    `json:"scoring,omitempty"`
	FormatReqs     []string         `json:"formatReqs,omitempty"`
	Disqualifiers  []string         `json:"disqualifiers,omitempty"`
	Outline        []OutlineSection `json:"outline,omitempty"`
	Missing        []string         `json:"missing,omitempty"`
	Assets         []ImageAsset     `json:"assets,omitempty"` // 附件图片资产目录
	SourceFiles    []string         `json:"sourceFiles,omitempty"`
	IsTender       bool             `json:"isTender"`        // 是否检出招标文件特征
	Notes          string           `json:"notes,omitempty"` // 用户提供的补充说明
}

// WritePlan write 阶段两步确认的预览
type WritePlan struct {
	ProjectName  string
	Sections     []OutlineSection
	FileImages   int // 附件图片资产数（知识库图片随章节检索自动命中）
	Missing      []string
	AnalysisFile string
}

// WriteResult 标书生成结果
type WriteResult struct {
	OutputPath   string   // 沙箱内 docx 绝对路径
	Markdown     string   // 汇总 markdown（调试/再渲染用）
	Sections     []string // 章节标题（实际写入的）
	TotalChars   int
	ImagesUsed   []string // 实际嵌入的图片（ID:名称）
	Placeholders []string // 扫描到的【待补充…】占位
	Uncovered    []string // 未被大纲覆盖的评分项
}

// ReqsText 要求清单 → 编号文本（提示词素材用）
func ReqsText(reqs []Requirement) string {
	var b strings.Builder
	for _, r := range reqs {
		if r.Page != "" {
			fprintf(&b, "- [%s]（第%s页）%s\n", r.ID, r.Page, r.Text)
		} else {
			fprintf(&b, "- [%s] %s\n", r.ID, r.Text)
		}
	}
	return b.String()
}

// ScoringText 评分标准 → 编号文本
func ScoringText(items []ScoringItem) string {
	var b strings.Builder
	for _, s := range items {
		if s.Criteria != "" {
			fprintf(&b, "- [%s] %s（%s分）： %s\n", s.ID, s.Item, s.Score, s.Criteria)
		} else {
			fprintf(&b, "- [%s] %s（%s分）\n", s.ID, s.Item, s.Score)
		}
	}
	return b.String()
}

// StrListText 字符串清单 → 列表文本
func StrListText(items []string) string {
	var b strings.Builder
	for _, s := range items {
		fprintf(&b, "- %s\n", s)
	}
	return b.String()
}

// fprintf strings.Builder 的 fmt.Fprintf 简写（包内提示词拼装高频用）
func fprintf(b *strings.Builder, format string, args ...any) {
	_, _ = fmt.Fprintf(b, format, args...)
}
