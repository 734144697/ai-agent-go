package model

import "time"

/*
 * 功能角色域（RBAC）：管理"平台管理能力"的功能角色。
 *
 * 与 resource_grants（资源协作授权 viewer/editor）分工明确、互不替代：
 *   - roles/user_roles 回答"你能用平台的哪些管理功能"（组织管理菜单、模型配置等）；
 *   - resource_grants 回答"你能看/维护哪些资源"（kb/mcp/skill/agent）。
 * is_org_admin 仍是超级通行证（等价于拥有全部功能权限）。
 *
 * 删除策略：roles 硬删（需先解除全部用户绑定）；user_roles 纯关系硬删。
 */

// 功能权限码（roles.permissions 的合法取值；组织管理菜单级粒度）
const (
	PermDeptManage  = "dept:manage"  // 部门管理
	PermRoleManage  = "role:manage"  // 角色管理
	PermUserManage  = "user:manage"  // 用户管理
	PermModelManage = "model:manage" // 模型配置管理
)

// AllPermissions 全部合法权限码（角色管理界面勾选项、服务端校验白名单）
var AllPermissions = []string{PermDeptManage, PermRoleManage, PermUserManage, PermModelManage}

// 角色状态
const (
	RoleActive   = "active"
	RoleDisabled = "disabled" // 停用：不再授予新绑定，已有绑定的权限判定跳过
)

// Role 功能角色表（org 内 code 唯一）
type Role struct {
	Base
	OrgID       ID        `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	Code        string    `gorm:"size:64;not null;comment:角色编码（企业内唯一，字母数字下划线中划线）" json:"code"`
	Name        string    `gorm:"size:64;not null;comment:角色名称" json:"name"`
	Description string    `gorm:"size:512;comment:描述" json:"description"`
	Permissions JSONB     `gorm:"type:jsonb;comment:权限码列表（jsonb数组，取值见 AllPermissions）" json:"permissions"`
	Status      string    `gorm:"size:16;not null;default:active;comment:状态 active正常/disabled停用" json:"status"`
	CreatedAt   time.Time `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt   time.Time `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Role) TableName() string { return "roles" }

// UserRole 用户-角色绑定（多对多，无外键，代码层维护）。删除策略：硬删。
type UserRole struct {
	UserID    ID        `gorm:"primaryKey;comment:用户ID（无外键）" json:"userId,string"`
	RoleID    ID        `gorm:"primaryKey;comment:角色ID（无外键）" json:"roleId,string"`
	OrgID     ID        `gorm:"index;not null;comment:所属企业ID（冗余，行级过滤用）" json:"orgId,string"`
	CreatedAt time.Time `gorm:"comment:绑定时间" json:"createdAt"`
}

func (UserRole) TableName() string { return "user_roles" }
