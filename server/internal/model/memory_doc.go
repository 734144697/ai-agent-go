package model

import "time"

/*
 * MemoryDoc 个人记忆文档：每用户一份 markdown 长期记忆（AI 自动沉淀 + 用户手动编辑）。
 *
 * 与结构化的 memories 表分工：memories 面向未来的结构化记忆检索（本功能不用）；
 * memory_docs 是"文档形态"——整个 markdown 就是记忆事实源，
 * 保存时按条目切片入向量库 collection "memories"（metadata {orgId, userId} 强制个人隔离）。
 * 删除策略：不删——记忆是长期资产，清空=用户把内容编辑为空。
 */
type MemoryDoc struct {
	Base
	OrgID     ID        `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	UserID    ID        `gorm:"uniqueIndex;not null;comment:记忆主人用户ID（每用户一份，无外键）" json:"userId,string"`
	Enabled   bool      `gorm:"not null;default:true;comment:自动记忆开关（开启后对话结束时AI自动沉淀新记忆）" json:"enabled"`
	Content   string    `gorm:"type:text;comment:记忆内容（markdown，条目=## 段落或 - 列表项）" json:"content"`
	CreatedAt time.Time `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt time.Time `gorm:"comment:更新时间" json:"updatedAt"`
}

func (MemoryDoc) TableName() string { return "memory_docs" }
