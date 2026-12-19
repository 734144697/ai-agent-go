package repository

import (
	"context"
	"time"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/model"
)

/*
 * SandboxRepo 用户沙箱映射表仓储。
 * 并发防重：每用户只允许一条 active 行（部分唯一索引保证），
 * 并发创建时唯一冲突返回 ErrSandboxActiveExists，调用方回读现有行复用。
 */

// SandboxRepo 沙箱映射表仓储
type SandboxRepo struct{ db *gorm.DB }

func NewSandboxRepo(db *gorm.DB) *SandboxRepo { return &SandboxRepo{db: db} }

// Create 写入映射行；该用户已有 active 沙箱时返回 ErrSandboxActiveExists
func (r *SandboxRepo) Create(ctx context.Context, s *model.Sandbox) error {
	err := dbFrom(ctx, r.db).Create(s).Error
	if err != nil && isUniqueViolation(err) {
		return ErrSandboxActiveExists
	}
	return err
}

// GetActiveByUser 取该用户的活跃沙箱；无则返回 ErrSandboxNotFound
func (r *SandboxRepo) GetActiveByUser(ctx context.Context, userID model.ID) (*model.Sandbox, error) {
	var s model.Sandbox
	err := dbFrom(ctx, r.db).Where("user_id = ? AND status = ?", userID, model.SandboxActive).
		Order("created_at DESC").First(&s).Error
	if err != nil {
		return nil, translateNotFound(err, ErrSandboxNotFound)
	}
	return &s, nil
}

// Touch 续期：刷新最近交互时间与过期时间（只对 active 行生效）
func (r *SandboxRepo) Touch(ctx context.Context, id model.ID, idle time.Duration) error {
	now := time.Now()
	return dbFrom(ctx, r.db).Model(&model.Sandbox{}).
		Where("id = ? AND status = ?", id, model.SandboxActive).
		Updates(map[string]any{"last_active_at": now, "expires_at": now.Add(idle)}).Error
}

// MarkClosed 置 closed（带 active 条件，防止并发下误关新沙箱）；返回是否生效
func (r *SandboxRepo) MarkClosed(ctx context.Context, id model.ID, reason string) (bool, error) {
	res := dbFrom(ctx, r.db).Model(&model.Sandbox{}).
		Where("id = ? AND status = ?", id, model.SandboxActive).
		Updates(map[string]any{"status": model.SandboxClosed, "last_error": truncateReason(reason)})
	return res.RowsAffected > 0, res.Error
}

// ListExpired 取全部已过期的 active 行（GC 扫描用）
func (r *SandboxRepo) ListExpired(ctx context.Context, now time.Time) ([]model.Sandbox, error) {
	var list []model.Sandbox
	err := dbFrom(ctx, r.db).Where("status = ? AND expires_at < ?", model.SandboxActive, now).
		Find(&list).Error
	return list, err
}

// DeleteClosedBefore 物理清理早于 at 的 closed 行（追溯保留期由调用方决定）
func (r *SandboxRepo) DeleteClosedBefore(ctx context.Context, at time.Time) error {
	return dbFrom(ctx, r.db).Where("status = ? AND updated_at < ?", model.SandboxClosed, at).
		Delete(&model.Sandbox{}).Error
}

func truncateReason(reason string) string {
	if len(reason) > 512 {
		return reason[:512]
	}
	return reason
}
