package model

import "time"

/*
 * 助理域：跨通道（网页 + 微信等外部 IM）的常驻智能助手。
 *
 * 助理 = 每用户一个隐藏 Agent（agents.personal=true，技能/MCP/模型绑定复用 agent 体系）
 *     + 每用户一个固定会话（conversations.kind='assistant'，网页与通道消息共汇于此）
 *     + 通道绑定（assistant_channels，每用户每通道一条）。
 */

// 会话类型（conversations.kind）
const (
	ConvKindNormal    = ""          // 普通会话
	ConvKindAssistant = "assistant" // 助理会话（每用户一个）
	ConvKindScheduled = "scheduled" // 定时任务执行会话（每次执行一个，隐藏不进列表）
)

// 助理通道状态（assistant_channels.status）
const (
	ChannelDisconnected = "disconnected" // 未绑定
	ChannelConnecting   = "connecting"   // 扫码中（qr_data 有当前二维码）
	ChannelConnected    = "connected"    // 已绑定（wxid 已知，bot 在线）
)

// 助理通道类型（assistant_channels.type）
const (
	ChannelTypeWeChat = "wechat" // 微信（iLink，扫码绑定用户本人微信）
)

// AssistantChannel 助理通道绑定：用户 ↔ 外部 IM 的连接状态。
// 微信 iLink：扫码登录的是用户自己的微信，对话发生在「文件传输助手」；
// token/syncbuf 持久化在 worker 的 ILINK_TOKEN_DIR 下（目录约定 path 与 user_id 对应），重启免扫码。
// 删除策略：硬删——解绑即断（token 文件由通道管理器清理）。
type AssistantChannel struct {
	Base
	OrgID     ID        `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	UserID    ID        `gorm:"uniqueIndex:uq_assistant_channels_user_type,priority:1;not null;comment:归属用户ID（无外键）" json:"userId,string"`
	Type      string    `gorm:"uniqueIndex:uq_assistant_channels_user_type,priority:2;size:16;not null;comment:通道类型 wechat" json:"type"`
	Status    string    `gorm:"size:16;not null;default:disconnected;comment:状态 disconnected/connecting/connected" json:"status"`
	WxID      string    `gorm:"size:64;comment:绑定的微信ID（iLink 登录账号）" json:"wxId,omitempty"`
	QRData    string    `gorm:"type:text;comment:当前登录二维码（data URI，轮询展示用；连接成功后清空）" json:"-"`
	Error     string    `gorm:"size:512;comment:最近一次连接/运行错误" json:"error,omitempty"`
	Config    JSONB     `gorm:"type:jsonb;comment:通道配置（jsonb，预留）" json:"config,omitempty"`
	CreatedAt time.Time `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt time.Time `gorm:"comment:更新时间" json:"updatedAt"`
}

func (AssistantChannel) TableName() string { return "assistant_channels" }

// OrgSetting 企业级设置（org_id+key 唯一）。当前用途：助理默认绑定（key=assistant_defaults，
// value={"skillIds":[],"mcps":[{"mcpId":"","toolWhitelist":[]}]}），新用户懒建助理时继承。
type OrgSetting struct {
	Base
	OrgID     ID        `gorm:"uniqueIndex:uq_org_settings_org_key,priority:1;not null;comment:所属企业ID（无外键）" json:"orgId,string"`
	Key       string    `gorm:"uniqueIndex:uq_org_settings_org_key,priority:2;size:64;not null;comment:设置键（如 assistant_defaults）" json:"key"`
	Value     JSONB     `gorm:"type:jsonb;not null;comment:设置值（jsonb）" json:"value"`
	CreatedAt time.Time `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt time.Time `gorm:"comment:更新时间" json:"updatedAt"`
}

func (OrgSetting) TableName() string { return "org_settings" }

// Org 设置键
const OrgSettingAssistantDefaults = "assistant_defaults"
