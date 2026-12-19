package model

import (
	"time"

	"gorm.io/gorm"
)

// Project 项目表：会话的工作台分组——一个项目下挂多个会话（conversations.project_id）。
// v1 为个人工作台（仅 owner 可见），将来要团队共享时直接给 resource_grants 加
// resource_type=project 的行即可，复用同一套授权机制，表结构零改动。
// 删除策略：软删（回收站）。
type Project struct {
	Base
	OrgID        ID             `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	OwnerUserID  ID             `gorm:"index;not null;comment:创建者用户ID（无外键）" json:"ownerUserId,string"`
	Name         string         `gorm:"size:128;not null;comment:项目名称" json:"name"`
	Description  string         `gorm:"size:512;comment:描述" json:"description"`
	SortOrder    int            `gorm:"comment:排序号，小的在前" json:"sortOrder"`
	LastActiveAt *time.Time     `gorm:"comment:最近活跃时间（项目内最近一次会话活动，列表排序用）" json:"lastActiveAt"`
	ArchivedAt   *time.Time     `gorm:"comment:归档时间（NULL=未归档；归档=不出现在默认列表）" json:"archivedAt"`
	DeletedAt    gorm.DeletedAt `gorm:"index;comment:软删除时间（回收站；NULL=未删）" json:"-"`
	CreatedAt    time.Time      `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt    time.Time      `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Project) TableName() string { return "projects" }
