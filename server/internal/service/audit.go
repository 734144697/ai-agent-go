package service

import (
	"context"
	"encoding/json"

	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * audit：关键管理动作的审计记录（只追加，永不改删）。
 * actor 与 request_id 从 ctx 自动提取（middleware 已注入）；
 * best-effort：写失败只记日志不回滚业务——审计不阻断主流程。
 */

// AuditService 审计记录服务
type AuditService struct{ Repo repository.AuditRepository }

// Record 记一条审计日志。detail 为任意结构（jsonb 落库）。
func (s *AuditService) Record(ctx context.Context, orgID model.ID,
	action, resourceType string, resourceID model.ID, targetName string, detail any) {

	if s == nil || s.Repo == nil {
		return
	}
	detailJSON := ""
	if detail != nil {
		if b, err := json.Marshal(detail); err == nil {
			detailJSON = string(b)
		}
	}
	log := model.AuditLog{
		OrgID:        orgID,
		ActorUserID:  logger.UserIDFrom(ctx),
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   itoa64(resourceID),
		TargetName:   targetName,
		Detail:       model.JSONB(detailJSON),
		RequestID:    logger.RequestIDFrom(ctx),
	}
	if err := s.Repo.Append(ctx, &log); err != nil {
		logger.From(ctx).Error("audit append error", "action", action, "err", err)
	}
}

func itoa64(id model.ID) string {
	if id == 0 {
		return ""
	}
	// 雪花 ID 十进制字符串（与对外 JSON 序列化约定一致）
	buf := [20]byte{}
	i := len(buf)
	for n := id; n > 0; n /= 10 {
		i--
		buf[i] = byte('0' + n%10)
	}
	return string(buf[i:])
}
