package model

import (
	"time"

	"gorm.io/gorm"
)

// Kb 知识库（容器；文档在 kb_docs，向量入向量库 collection "kbs"）。
// 删除策略：软删（回收站）；协作授权见 resource_grants。
type Kb struct {
	Base
	OrgID       ID     `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	OwnerUserID ID     `gorm:"index;not null;comment:创建者用户ID=owner（全权，无外键）" json:"ownerUserId,string"`
	Name        string `gorm:"size:128;not null;comment:知识库名称" json:"name"`
	Description string `gorm:"size:512;comment:描述" json:"description"`
	// Personal 是否个人知识库（每用户至多一个，部分唯一索引保证；agent 检索自动带上）
	Personal  bool           `gorm:"not null;default:false;comment:个人知识库（每用户一个，agent自动检索）" json:"personal"`
	Config    JSONB          `gorm:"type:jsonb;comment:知识库配置（分块策略/embedding模型/检索参数，jsonb）" json:"config,omitempty"`
	Status    string         `gorm:"size:16;not null;default:active;comment:状态 active正常/archived归档" json:"status"`
	DeletedAt gorm.DeletedAt `gorm:"index;comment:软删除时间（回收站；NULL=未删）" json:"-"`
	CreatedAt time.Time      `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt time.Time      `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Kb) TableName() string { return "kbs" }

// 文档来源（kb_docs.source）
const (
	DocSourceUpload = "upload" // 上传文件（file_id 指向 files）
	DocSourceText   = "text"   // 直接粘贴的文本知识（content 存原文）
	DocSourceURL    = "url"    // 网页抓取（content 存抓取结果）
)

// 文档解析状态机（kb_docs.status）
const (
	DocPending    = "pending"    // 待处理（解析任务未开始）
	DocProcessing = "processing" // 解析/切片/向量化中
	DocReady      = "ready"      // 已就绪（可被检索）
	DocFailed     = "failed"     // 失败（error 记原因，可重试）
)

// KbDoc 知识库文档表。
// "加文档" = upload 来源（源文件走 files 表）；"加知识" = text 来源（直接存原文）。
// 向量数据只入向量库（metadata 带 orgId/kbId/docId 做 ACL 过滤），本表是元数据事实源。
// 删除策略：软删——软删时同步删向量，恢复后重建索引。
type KbDoc struct {
	Base
	OrgID      ID     `gorm:"index;not null;comment:所属企业ID（冗余，行级过滤用）" json:"orgId,string"`
	KbID       ID     `gorm:"index;not null;comment:所属知识库ID（无外键）" json:"kbId,string"`
	Name       string `gorm:"size:255;not null;comment:文档名称" json:"name"`
	Source     string `gorm:"size:16;not null;default:upload;comment:来源 upload文件/text文本知识/url网页" json:"source"`
	FileID     *ID    `gorm:"index;comment:源文件ID（files表；source=upload时必填，无外键）" json:"fileId,string,omitempty"`
	Content    string `gorm:"type:text;comment:文本内容（source=text/url 时的原文）" json:"-"`
	Sha256     string `gorm:"column:sha256;size:64;index;comment:内容哈希（去重/完整性校验，source=upload时）" json:"-"`
	FileSize   int64  `gorm:"comment:文件大小（字节，source=upload时）" json:"fileSize"`
	TokenCount int    `gorm:"comment:解析后 token 总数" json:"tokenCount"`
	ChunkCount int    `gorm:"comment:切片数量" json:"chunkCount"`
	Status     string `gorm:"size:16;not null;default:pending;comment:状态 pending待处理/processing解析中/ready已就绪/failed失败" json:"status"`
	Error      string `gorm:"size:512;comment:解析失败原因" json:"error,omitempty"`
	// ParseMeta 解析元信息（jsonb）：AI 确定的切片规则、解析统计（页数/块数/图片数）、
	// 使用的模型 ID 等，重解析与排障用。由 worker 解析任务写入。
	ParseMeta JSONB          `gorm:"type:jsonb;comment:解析元信息（jsonb：AI切片规则/统计/模型ID）" json:"parseMeta,omitempty"`
	CreatedBy ID             `gorm:"not null;comment:添加人用户ID（多维护者追溯，无外键）" json:"createdBy,string"`
	DeletedAt gorm.DeletedAt `gorm:"index;comment:软删除时间（同步删向量，恢复后重建索引）" json:"-"`
	CreatedAt time.Time      `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt time.Time      `gorm:"comment:更新时间" json:"updatedAt"`
}

func (KbDoc) TableName() string { return "kb_docs" }
