package softdoc

import (
	"context"
	"strings"
)

/*
 * softdoc：软件著作权申请材料生成的纯逻辑包。
 *
 * 三件套：登记申请表 / 源程序文档（前30页+后30页、每页50行、页眉软件名+版本号）/
 * 用户手册（按功能模块撰写，界面截图嵌入）。
 * 外部依赖（LLM、VLM 描述、沙箱文件）由 service 层注入。
 */

// Llm 嵌套生成模型（service 层用 aiclient.Client 适配）
type Llm interface {
	Chat(ctx context.Context, system, user string, temperature float64) (string, error)
	ChatJSON(ctx context.Context, system, user string, out any) error
}

// CodeFile 参与源程序文档的代码文件
type CodeFile struct {
	Path  string
	Lines int
	Ext   string
	Size  int64
}

// Manifest 清单文件（README/package.json 等，LLM 分析软件用途用）
type Manifest struct {
	Path    string
	Content string
}

// CodeScan 代码扫描结果
type CodeScan struct {
	Root       string
	Files      []CodeFile // 源程序文档候选（入口优先排序）
	TotalLines int
	Languages  map[string]int // 扩展名 → 行数
	Tree       []string       // 目录结构摘要（≤2 层）
	Manifests  []Manifest
	MainFiles  []string // 入口文件路径
}

// ShotAsset 界面截图（用户手册插图）
type ShotAsset struct {
	ID   string // shot1、shot2…
	Path string // 沙箱绝对路径（渲染时取回）
	Name string
	Desc string // VLM 描述
}

// CopyrightInfo 登记申请表信息
type CopyrightInfo struct {
	SoftwareName   string
	ShortName      string
	Version        string
	Holder         string // 著作权人
	CompletionDate string // 开发完成日期
	PublishDate    string // 首次发表日期（空=未发表）
	DevMode        string // 开发方式
	HardwareEnv    string // 开发的硬件环境
	SoftwareEnv    string // 开发的软件环境（OS/工具链/数据库）
	Language       string // 编程语言
	SourceLines    int    // 源程序量（行）
	Category       string // 软件分类
	Functions      string // 功能与技术特点（申请表正文）
}

// CopyrightPlan 两步确认的计划预览
type CopyrightPlan struct {
	NameCandidates []string
	Languages      map[string]int
	TotalLines     int
	FileCount      int
	Shots          int
	Missing        []string
}

// CopyrightResult 生成结果
type CopyrightResult struct {
	FormPath            string
	SourcePath          string
	ManualPath          string
	Info                *CopyrightInfo
	SourcePages         int
	SourceLinesIncluded int
	Placeholders        []string // 手册中待补截图等占位
}

// DevModes 开发方式取值（申请表标准选项）
var DevModes = []string{"独立开发", "合作开发", "委托开发", "下达任务开发"}

// DefaultVersion 默认版本号
const DefaultVersion = "V1.0"

// FormIsComplete 申请表必填项是否齐备
func (i *CopyrightInfo) FormIsComplete() bool {
	return strings.TrimSpace(i.SoftwareName) != "" &&
		strings.TrimSpace(i.Holder) != "" &&
		strings.TrimSpace(i.CompletionDate) != ""
}
