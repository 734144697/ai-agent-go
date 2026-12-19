package model

import (
	"time"

	"gorm.io/gorm"
)

// Skill 技能表（指令+工具说明的组合包，可挂载到 agent）。
// 来源两种：zip 上传（SKILL.md 格式，附辅助文件）或手写 markdown。
// zip 上传的技能解压到本地目录（SKILL_DIR/{id}/{entry}/），未来 agent 沙箱按目录挂载使用。
// 删除策略：软删（被 agent 挂载引用）；协作授权见 resource_grants。
// 版本化（agent 固定引用某版本）列入后续迭代，当前 agent 始终用最新内容。
type Skill struct {
	Base
	OrgID       ID     `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	OwnerUserID ID     `gorm:"index;not null;comment:创建者用户ID=owner（全权，无外键）" json:"ownerUserId,string"`
	Name        string `gorm:"size:128;not null;comment:技能名称" json:"name"`
	Description string `gorm:"size:512;comment:描述" json:"description"`
	Content     string `gorm:"type:text;comment:技能定义（指令/工具说明，markdown；zip来源=SKILL.md原文）" json:"content"`
	// FileID zip 源文件（files 表）；手写技能为空
	FileID *ID `gorm:"index;comment:zip源文件ID（files表；zip上传技能时，无外键）" json:"fileId,string,omitempty"`
	// EntryDir zip 包内的根目录名（SKILL.md 所在目录，解压后 SKILL_DIR/{id}/{entry}/）
	EntryDir  string         `gorm:"size:255;comment:zip内根目录名（SKILL.md所在目录；空=根目录）" json:"entryDir"`
	FileCount int            `gorm:"comment:包内文件数（zip来源）" json:"fileCount"`
	Status    string         `gorm:"size:16;not null;default:active;comment:状态 active正常/archived归档" json:"status"`
	DeletedAt gorm.DeletedAt `gorm:"index;comment:软删除时间（回收站；NULL=未删）" json:"-"`
	CreatedAt time.Time      `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt time.Time      `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Skill) TableName() string { return "skills" }
