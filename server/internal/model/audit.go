package model

import "time"

/*
 * AuditLog 操作审计表（企业版刚需）。
 * 只追加：不 UPDATE、不 DELETE（合规保留期后归档转冷，不在本表删行）；
 * 记行为不记内容（不落消息正文/文件内容）。
 * target_name 为目标名称快照——资源可能改名甚至删除，审计必须保留"当时它叫什么"。
 */
type AuditLog struct {
	Base
	OrgID        ID        `gorm:"index;not null;comment:所属企业ID（即租户，无外键）" json:"orgId,string"`
	ActorUserID  ID        `gorm:"index;not null;comment:操作人用户ID（无外键）" json:"actorUserId,string"`
	Action       string    `gorm:"size:64;not null;comment:动作，如 kb.create / grant.add / member.disable" json:"action"`
	ResourceType string    `gorm:"size:32;index;comment:资源类型 kb/agent/mcp/skill/user/dept..." json:"resourceType"`
	ResourceID   string    `gorm:"size:64;comment:资源ID（雪花ID十进制字符串，或其它标识）" json:"resourceId"`
	TargetName   string    `gorm:"size:255;comment:目标名称快照（资源改名/删除后审计仍可读）" json:"targetName"`
	Detail       JSONB     `gorm:"type:jsonb;comment:变更详情（jsonb，不含消息/文件内容）" json:"detail,omitempty"`
	IP           string    `gorm:"size:64;comment:来源IP" json:"ip"`
	RequestID    string    `gorm:"size:36;comment:全链路追踪ID（复用request_id）" json:"requestId"`
	CreatedAt    time.Time `gorm:"comment:操作时间" json:"createdAt"`
}

func (AuditLog) TableName() string { return "audit_logs" }
