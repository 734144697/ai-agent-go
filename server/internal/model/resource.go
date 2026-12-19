package model

import "time"

/*
 * 资源授权域：kb / mcp / skill / agent 四类资源的统一协作授权。
 *
 * 权限模型（v4，纯授权表，单一事实来源）：
 *   资源表只带 org_id + owner_user_id（创建者=owner，全权，不落授权行）；
 *   "谁能看、谁能维护"完全由 resource_grants 一张表表达：
 *     grantee_type=org  → 授权全企业（grantee_id=org_id）
 *     grantee_type=dept → 授权某部门及其子部门成员
 *     grantee_type=user → 授权指定用户
 *   角色判定取最高：owner > editor > viewer；org admin 视为 editor。
 *   列表查询：owner=me ∨ EXISTS(grants 命中)，见 docs/identity-design.md 的判定 SQL。
 *
 * 删除策略：本表硬删除——撤权必须立即生效，软删的授权=安全隐患；授权可随时重建。
 */

// 资源类型（resource_grants.resource_type，各资源表对应）
const (
	ResourceKb    = "kb"
	ResourceMcp   = "mcp"
	ResourceSkill = "skill"
	ResourceAgent = "agent"
)

// 授权对象类型（resource_grants.grantee_type）
const (
	GranteeOrg  = "org"
	GranteeDept = "dept"
	GranteeUser = "user"
)

// 资源角色（resource_grants.role）
const (
	RoleViewer = "viewer" // 浏览/检索/挂载到自己组装的 agent；agent=用它聊天
	// RoleEditor 一切维护：内容（KB 传删文档/Skill 改内容/Agent 改 prompt 与挂载）、
	// 配置（KB 检索参数/MCP 连接与凭证）、增删授权；agent=编辑后发布
	RoleEditor = "editor"
)

// RoleRank 角色权重（越大越高），判定时取命中授权的最高角色；
// owner 不落授权行，判定逻辑里 owner_user_id=me 直接优先。
var RoleRank = map[string]int{RoleViewer: 1, RoleEditor: 2}

// ResourceGrant 资源协作授权表
type ResourceGrant struct {
	Base
	OrgID        ID        `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	ResourceType string    `gorm:"size:16;not null;comment:资源类型 kb/mcp/skill/agent" json:"resourceType"`
	ResourceID   ID        `gorm:"index;not null;comment:资源ID（对应各资源表主键，无外键）" json:"resourceId,string"`
	GranteeType  string    `gorm:"size:8;not null;comment:授权对象类型 org/dept/user" json:"granteeType"`
	GranteeID    ID        `gorm:"index;not null;comment:授权对象ID（org授权填org_id；dept授权覆盖该部门及其子部门成员）" json:"granteeId,string"`
	Role         string    `gorm:"size:16;not null;comment:角色 viewer/editor" json:"role"`
	GrantedBy    ID        `gorm:"not null;comment:授权操作人用户ID（无外键）" json:"grantedBy,string"`
	CreatedAt    time.Time `gorm:"comment:授权时间" json:"createdAt"`
}

func (ResourceGrant) TableName() string { return "resource_grants" }
