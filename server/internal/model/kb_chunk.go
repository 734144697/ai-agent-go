package model

import "time"

/*
 * 知识库切片表：切片的主数据（向量库只做 ANN 检索，回显/管理以本表为准）。
 *
 * 设计要点（对应用户需求）：
 *   - chunk_type=image 的切片带 image_file_id 指向 files 表（解析时抽出的图片原件，
 *     内容寻址存对象存储）——检索命中后能直接取回图片原件；
 *   - page_no 记录来源页码（PDF页/幻灯片号/工作表行起始），溯源展示用；
 *   - 每个 KB 一个向量 collection（kb:{kbID}）：不同 KB 可配不同维度的 embedding 模型，
 *     共用一个 collection 会维度冲突；向量点 metadata 带 {orgId,kbId,docId,chunkId}。
 *
 * 删除策略：硬删——派生数据，随文档删除/重解析整组重建，同步删向量。
 */

// 切片类型（kb_chunks.chunk_type）
const (
	ChunkTypeText  = "text"  // 普通文本切片（含 markdown）
	ChunkTypeTable = "table" // 表格切片（markdown 表格；行窗口切分时每片带表头）
	ChunkTypeImage = "image" // 图片切片（content 为 VLM 生成的描述，image_file_id 指向原件）
)

// KbChunk 知识库切片表
type KbChunk struct {
	Base
	OrgID       ID        `gorm:"index;not null;comment:所属企业ID（冗余，行级过滤用）" json:"orgId,string"`
	KbID        ID        `gorm:"index:idx_kb_chunks_doc,priority:1;not null;comment:所属知识库ID（无外键）" json:"kbId,string"`
	DocID       ID        `gorm:"index:idx_kb_chunks_doc,priority:2;not null;comment:所属文档ID（无外键）" json:"docId,string"`
	Seq         int       `gorm:"not null;comment:文档内切片序号（从1开始）" json:"seq"`
	ChunkType   string    `gorm:"size:16;not null;default:text;comment:切片类型 text文本/table表格/image图片" json:"chunkType"`
	Content     string    `gorm:"type:text;not null;comment:切片内容（markdown；图片切片为VLM描述）" json:"content"`
	PageNo      int       `gorm:"comment:来源页码（PDF页/幻灯片号；0=未知）" json:"pageNo"`
	ImageFileID *ID       `gorm:"index;comment:图片原件文件ID（files表，chunk_type=image时，无外键）" json:"imageFileId,string,omitempty"`
	TokenCount  int       `gorm:"comment:估算token数" json:"tokenCount"`
	CreatedAt   time.Time `gorm:"comment:创建时间" json:"createdAt"`
}

func (KbChunk) TableName() string { return "kb_chunks" }
