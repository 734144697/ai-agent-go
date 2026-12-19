package model

import "time"

/*
 * 用户表（账号=员工，直接属于企业）。
 * 设计：admin 管企业、部门负责人管部门、用户管自己（users.is_org_admin 是唯一的管理标记）。
 * 删除策略：不物理删除也不软删——离职 = status=suspended 禁用；确需清理时由后台
 * 匿名化任务改写 PII（保留行与历史归属），否则唯一键（email/工号）与审计追溯会被软删污染。
 */

// 用户状态
const (
	UserActive    = "active"
	UserSuspended = "suspended" // 禁用：登录与API拦截，数据保留
)

// User 用户表
type User struct {
	Base
	OrgID        ID         `gorm:"index;not null;comment:所属企业ID（即租户，无外键）" json:"orgId,string"`
	DeptID       *ID        `gorm:"index;comment:所在部门ID，空=未分配（无外键）" json:"deptId,string,omitempty"`
	Email        string     `gorm:"size:255;not null;comment:登录邮箱（大小写归一，唯一性由 lower(email) 函数索引保证）" json:"email"`
	Phone        string     `gorm:"size:32;comment:手机号（可空，非空唯一）" json:"phone"`
	PasswordHash string     `gorm:"size:128;not null;comment:密码哈希（bcrypt）" json:"-"`
	Name         string     `gorm:"size:64;not null;comment:姓名" json:"name"`
	AvatarURL    string     `gorm:"size:512;comment:头像地址" json:"avatarUrl"`
	JobTitle     string     `gorm:"size:64;comment:职位" json:"jobTitle"`
	EmployeeNo   string     `gorm:"size:32;comment:工号（企业内唯一，可空）" json:"employeeNo"`
	IsOrgAdmin   bool       `gorm:"not null;default:false;comment:是否企业管理员（管企业一切）" json:"isOrgAdmin"`
	Status       string     `gorm:"size:16;not null;default:active;comment:状态 active正常/suspended禁用" json:"status"`
	LastLoginAt  *time.Time `gorm:"comment:最后登录时间" json:"lastLoginAt"`
	CreatedAt    time.Time  `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt    time.Time  `gorm:"comment:更新时间" json:"updatedAt"`

	// Username 旧登录名：仅存量库过渡用，新代码一律用 Email，勿再依赖
	Username string `gorm:"size:64;comment:旧登录名（存量过渡字段，勿用）" json:"-"`
}

func (User) TableName() string { return "users" }
