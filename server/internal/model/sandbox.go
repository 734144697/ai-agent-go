package model

import (
	"time"
)

/*
 * 沙箱域：用户 → OpenSandbox 实例的映射（每用户一个，跨全部会话/项目）。
 *
 * 真正的沙箱进程在 OpenSandbox 服务端，本表只记"谁现在有一个活沙箱"：
 *   - worker 执行任务时按 user_id 取 active 行 ConnectSandbox 复用；
 *   - 无行或连接失败（被外部清理）则创建新沙箱 + 写新行；
 *   - 任务完成后 Touch 续期：expires_at = now + IdleTimeout（默认 30 分钟）；
 *   - GC 周期任务扫 expires_at < now 的行 → 调 OpenSandbox 删除 → 置 closed。
 * 删除策略：status 承担生命周期（active/closed），closed 行保留做追溯，
 * 由定期清理任务按保留期物理删除。
 */

// 沙箱状态（sandboxes.status）
const (
	SandboxActive = "active" // 活跃：可连接使用
	SandboxClosed = "closed" // 已关闭：空闲超时/销毁失败重试后放弃
)

// Sandbox 用户沙箱映射表
type Sandbox struct {
	Base
	OrgID         ID      `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	UserID        ID      `gorm:"index;not null;comment:归属用户ID（每用户一个沙箱，无外键）" json:"userId,string"`
	OpensandboxID string  `gorm:"size:128;not null;comment:OpenSandbox 服务端的沙箱ID" json:"opensandboxId"`
	Image         string  `gorm:"size:255;comment:创建时使用的镜像" json:"image"`
	Status        string  `gorm:"size:16;not null;default:active;comment:状态 active活跃/closed已关闭" json:"status"`
	LastError     string  `gorm:"size:512;comment:最近一次销毁/连接失败原因" json:"lastError,omitempty"`
	LastActiveAt  time.Time `gorm:"comment:最近交互时间（任务完成时刷新）" json:"lastActiveAt"`
	ExpiresAt     time.Time `gorm:"index;comment:空闲过期时间（过期即可回收）" json:"expiresAt"`
	CreatedAt     time.Time `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt     time.Time `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Sandbox) TableName() string { return "sandboxes" }
