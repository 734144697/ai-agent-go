package model

import (
	"time"

	"gorm.io/gorm"
)

/*
 * 系统连接域：用户登记的外部系统入口（网址 + 账号密码），供 AI 在聊天中
 * 经 browser_* 内置工具登录目标系统、读取数据、执行网页操作。
 *
 * 归属：仅本人使用（user_id 归属校验，与定时任务/个人记忆同模式）。
 * 安全：PasswordEnc 落库前 AES-GCM 加密（service 层，复用 cryptox.Cipher），
 * json:"-" 永不出库；明文只在 worker 工具调用栈内解密直传沙箱浏览器，
 * 不经过 LLM 上下文、聊天事件与日志。
 * 删除策略：软删（业务主体，误删可恢复）。
 */

// SystemConnection 系统连接：一个外部系统的登录入口与凭据
type SystemConnection struct {
	Base
	OrgID  ID `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	UserID ID `gorm:"index;not null;comment:归属用户ID（仅本人可用，无外键）" json:"userId,string"`
	// Name 展示名（如"公司OA"），AI 经 browser_list_connections 识别用哪个连接
	Name string `gorm:"size:128;not null;comment:系统名称" json:"name"`
	// URL 系统入口网址；LoginURL 为空时也作为登录页
	URL      string `gorm:"size:512;not null;comment:系统网址" json:"url"`
	LoginURL string `gorm:"size:512;comment:登录页网址（空=用系统网址）" json:"loginUrl,omitempty"`
	// Username 登录账号（非敏感，AI 可见用于核对；密码绝不外发）
	Username string `gorm:"size:256;not null;comment:登录账号" json:"username"`
	// PasswordEnc 密码密文（AES-GCM，service 层加密；json:"-" 永不出库）
	PasswordEnc string `gorm:"size:1024;not null;comment:密码密文（AES-GCM加密）" json:"-"`
	// Note 备注/登录窍门（如"验证码固定1234""先用短信登录"），登录前注入给 AI
	Note string `gorm:"size:1024;comment:备注（登录提示，AI 可见）" json:"note,omitempty"`
	// HasPassword 查询时由 service 填充（gorm 忽略），前端显示"已配置"
	HasPassword bool           `gorm:"-" json:"hasPassword"`
	CreatedAt   time.Time      `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt   time.Time      `gorm:"comment:更新时间" json:"updatedAt"`
	DeletedAt   gorm.DeletedAt `gorm:"index;comment:软删时间" json:"-"`
}

func (SystemConnection) TableName() string { return "system_connections" }
