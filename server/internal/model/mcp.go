package model

import (
	"time"

	"gorm.io/gorm"
)

// Mcp MCP 连接配置表（外部系统的连接：transport/endpoint/凭证）。
// 四类资源中唯一带安全红线的一类：Config 里的凭证由 service 层加密后落库；
// admin_only=true 的敏感连接（支付/内网系统等）仅企业管理员可挂载到 agent。
// 删除策略：软删（被 agent 挂载引用）；协作授权见 resource_grants。
type Mcp struct {
	Base
	OrgID       ID             `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	OwnerUserID ID             `gorm:"index;not null;comment:创建者用户ID=owner（全权，无外键）" json:"ownerUserId,string"`
	Name        string         `gorm:"size:128;not null;comment:MCP名称" json:"name"`
	Description string         `gorm:"size:512;comment:描述" json:"description"`
	Config      JSONB          `gorm:"type:jsonb;comment:连接配置（transport/endpoint/headers/凭证；凭证字段由service层加密后存入）" json:"-"`
	AdminOnly   bool           `gorm:"not null;default:false;comment:敏感连接：仅企业管理员可挂载到 agent" json:"adminOnly"`
	Status      string         `gorm:"size:16;not null;default:active;comment:状态 active正常/disabled停用" json:"status"`
	DeletedAt   gorm.DeletedAt `gorm:"index;comment:软删除时间（回收站；NULL=未删）" json:"-"`
	CreatedAt   time.Time      `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt   time.Time      `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Mcp) TableName() string { return "mcps" }

// McpTool MCP 工具缓存表：连接成功后同步该 MCP 暴露的工具列表，
// agent 组装界面据此选工具、AgentMcp.Config 据此做工具白名单。
// 删除策略：硬删——重同步时整组删了重建，属于可随时再生的缓存数据。
type McpTool struct {
	Base
	OrgID       ID        `gorm:"index;not null;comment:所属企业ID（冗余，行级过滤用）" json:"orgId,string"`
	McpID       ID        `gorm:"index;not null;comment:所属MCP连接ID（无外键）" json:"mcpId,string"`
	Name        string    `gorm:"size:128;not null;comment:工具名" json:"name"`
	Description string    `gorm:"type:text;comment:工具描述" json:"description"`
	InputSchema JSONB     `gorm:"type:jsonb;comment:入参 JSON Schema" json:"inputSchema,omitempty"`
	Enabled     bool      `gorm:"not null;default:true;comment:是否启用（连接级开关）" json:"enabled"`
	SyncedAt    time.Time `gorm:"comment:最近同步时间" json:"syncedAt"`
	CreatedAt   time.Time `gorm:"comment:创建时间" json:"createdAt"`
}

func (McpTool) TableName() string { return "mcp_tools" }
