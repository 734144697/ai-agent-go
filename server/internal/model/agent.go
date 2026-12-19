package model

import (
	"encoding/json"
	"time"

	"gorm.io/gorm"
)

// agent 状态
const (
	AgentDraft     = "draft"     // 草稿：仅 owner/admin 可见
	AgentPublished = "published" // 已发布：授权链生效，可见者可用其聊天
)

// Agent agent 表（组装者：prompt + 模型 + 挂载知识库/skill/MCP）。
// 挂载约束（权限链闭合点）：只能挂"自己角色 ≥ viewer"的资源；
// 运行时 agent 按自己的配置调底层资源，使用者无需对底层资源有权限。
// 撤权/删资源时由 service 层同步清理失效挂载。
// 删除策略：软删（回收站）；协作授权见 resource_grants。
type Agent struct {
	Base
	OrgID        ID     `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	OwnerUserID  ID     `gorm:"index;not null;comment:创建者用户ID=owner（全权，无外键）" json:"ownerUserId,string"`
	Name         string `gorm:"size:128;not null;comment:agent名称" json:"name"`
	Description  string `gorm:"size:512;comment:描述" json:"description"`
	SystemPrompt string `gorm:"type:text;comment:人设与系统指令" json:"systemPrompt"`
	ModelConfig  JSONB  `gorm:"type:jsonb;comment:模型与参数配置（jsonb：模型名/温度等）" json:"modelConfig,omitempty"`
	Status       string `gorm:"size:16;not null;default:draft;comment:状态 draft草稿/published已发布" json:"status"`
	// Personal 是否用户专属助理（每用户一个，部分唯一索引保证；懒建，绑定继承 org 默认）。
	// 不出现在数字员工管理列表与聊天选择器（ListAccessible/ListPublished 过滤 personal=false）
	Personal bool `gorm:"not null;default:false;comment:用户专属助理（不进数字员工列表）" json:"personal"`
	// BuiltinTools 启用的内置工具名列表（jsonb 字符串数组，如 ["schedule_task"]）。
	// 内置工具=平台内置能力（注册表见 internal/agent/builtin.go），与 MCP 外部工具并列，
	// agent 级挂载与 skills/MCP 同模式；助理懒建时默认启用全部。
	BuiltinTools JSONB          `gorm:"type:jsonb;comment:启用的内置工具（jsonb字符串数组）" json:"builtinTools,omitempty"`
	DeletedAt    gorm.DeletedAt `gorm:"index;comment:软删除时间（回收站；NULL=未删）" json:"-"`
	CreatedAt    time.Time      `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt    time.Time      `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Agent) TableName() string { return "agents" }

// BuiltinToolList 解析内置工具启用清单（jsonb 字符串数组；空/解析失败返回 nil）
func (a *Agent) BuiltinToolList() []string {
	if a.BuiltinTools == "" {
		return nil
	}
	var list []string
	if err := json.Unmarshal([]byte(a.BuiltinTools), &list); err != nil {
		return nil
	}
	return list
}

// AgentKb agent-知识库挂载关系（多对多，无外键，代码层维护）。
// 删除策略：硬删——纯关系，挂上/摘掉即时生效。
type AgentKb struct {
	AgentID ID `gorm:"primaryKey;comment:agentID（无外键）" json:"agentId,string"`
	KbID    ID `gorm:"primaryKey;comment:知识库ID（无外键）" json:"kbId,string"`
}

func (AgentKb) TableName() string { return "agent_kbs" }

// AgentSkill agent-技能挂载关系。删除策略：硬删。
type AgentSkill struct {
	AgentID ID `gorm:"primaryKey;comment:agentID（无外键）" json:"agentId,string"`
	SkillID ID `gorm:"primaryKey;comment:技能ID（无外键）" json:"skillId,string"`
}

func (AgentSkill) TableName() string { return "agent_skills" }

// AgentMcp agent-MCP 挂载关系（敏感 MCP 受 mcps.admin_only 约束）。
// Config：挂载级配置（工具白名单/超时等，jsonb，可空）。
// 删除策略：硬删。
type AgentMcp struct {
	AgentID   ID        `gorm:"primaryKey;comment:agentID（无外键）" json:"agentId,string"`
	McpID     ID        `gorm:"primaryKey;comment:MCP连接ID（无外键）" json:"mcpId,string"`
	Config    JSONB     `gorm:"type:jsonb;comment:挂载级配置（启用的工具白名单/参数，jsonb）" json:"config,omitempty"`
	CreatedAt time.Time `gorm:"comment:挂载时间" json:"createdAt"`
}

func (AgentMcp) TableName() string { return "agent_mcps" }
