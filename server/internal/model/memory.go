package model

import "time"

/*
 * 记忆域：个人记忆——从对话中提取的长期事实/偏好，检索后注入上下文。
 * 向量数据入向量库（collection "memories"，metadata 带 orgId/userId/scopeId 做检索 ACL），
 * 本表是元数据事实源。
 * 删除策略：硬删（隐私数据，删了就是删了，同步删向量；删除动作走审计）。
 */

// 记忆归属范围（memories.scope_type）：记忆挂在哪个上下文上生效
const (
	MemScopeUser    = "user"    // 全局个人记忆（所有对话可用）
	MemScopeAgent   = "agent"   // 仅与某 agent 的对话可用（scope_id=agent_id）
	MemScopeProject = "project" // 仅该项目内的会话可用（scope_id=project_id）
)

// 记忆类型（memories.mem_type）
const (
	MemTypeFact       = "fact"       // 事实（如：负责 XX 系统）
	MemTypePreference = "preference" // 偏好（如：回答用中文、习惯简洁）
	MemTypeEvent      = "event"      // 事件（如：下周上线 X 项目）
)

// 记忆来源（memories.source）
const (
	MemSourceManual = "manual" // 用户手动添加
	MemSourceAuto   = "auto"   // 对话后自动提取（可被用户删除/修正）
)

// 记忆状态（memories.status）
const (
	MemStatusActive   = "active"   // 生效（参与检索）
	MemStatusArchived = "archived" // 归档（不删除但不再注入上下文）
)

// Memory 个人记忆表
type Memory struct {
	Base
	OrgID      ID         `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	UserID     ID         `gorm:"index;not null;comment:记忆主人用户ID（无外键）" json:"userId,string"`
	ScopeType  string     `gorm:"size:16;not null;default:user;comment:归属范围 user全局/agent指定agent/project指定项目" json:"scopeType"`
	ScopeID    *ID        `gorm:"index;comment:范围对象ID（scope_type=agent/project 时必填，无外键）" json:"scopeId,string,omitempty"`
	MemType    string     `gorm:"size:16;not null;default:fact;comment:类型 fact事实/preference偏好/event事件" json:"memType"`
	Content    string     `gorm:"type:text;not null;comment:记忆内容" json:"content"`
	Importance int        `gorm:"not null;default:3;comment:重要度 1~5（检索排序权重）" json:"importance"`
	Source     string     `gorm:"size:16;not null;default:manual;comment:来源 manual手动/auto对话提取" json:"source"`
	Status     string     `gorm:"size:16;not null;default:active;comment:状态 active生效/archived归档" json:"status"`
	LastUsedAt *time.Time `gorm:"comment:最近命中时间（冷记忆淘汰依据）" json:"lastUsedAt"`
	CreatedAt  time.Time  `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt  time.Time  `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Memory) TableName() string { return "memories" }
