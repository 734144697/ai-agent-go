package model

import "time"

// 部门状态
const (
	DeptActive   = "active"
	DeptArchived = "archived" // 归档（软语义）：不再参与业务，树保留供历史追溯
)

// Department 部门表（树形：parent_id 邻接表 + 递归 CTE 查子树，不设虚拟根节点）
type Department struct {
	Base
	OrgID        int64     `gorm:"index;not null;comment:所属企业ID（无外键，代码层保证）" json:"orgId,string"`
	ParentID     *ID       `gorm:"index;comment:上级部门ID，空=顶级部门（无外键）" json:"parentId,string,omitempty"`
	Name         string    `gorm:"size:64;not null;comment:部门名称（同级不重名，函数唯一索引保证）" json:"name"`
	SortOrder    int       `gorm:"comment:同级排序号，小的在前" json:"sortOrder"`
	LeaderUserID *ID       `gorm:"comment:部门负责人用户ID（部门管理权限载体，运行时判定，无外键）" json:"leaderUserId,string,omitempty"`
	Status       string    `gorm:"size:16;not null;default:active;comment:状态 active正常/archived归档" json:"status"`
	CreatedAt    time.Time `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt    time.Time `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Department) TableName() string { return "departments" }
