package model

import "time"

// ----- 企业 -----

// Org 企业表（= 租户 tenant，SaaS 化时 org_id 即 tenant_id）
type Org struct {
	Base
	Name      string    `gorm:"size:128;not null;comment:企业名称" json:"name"`
	Slug      string    `gorm:"size:32;not null;uniqueIndex;comment:全局唯一短码，登录定位/子域名用" json:"slug"`
	LogoURL   string    `gorm:"size:512;comment:企业Logo地址" json:"logoUrl"`
	Status    string    `gorm:"size:16;not null;default:active;comment:状态 active正常/suspended冻结" json:"status"`
	CreatedAt time.Time `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt time.Time `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Org) TableName() string { return "orgs" }
