package repository

import (
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"ai-agent-go/server/internal/model"
)

/*
 * MemoryDocRepo 个人记忆文档仓储：每用户一份（user_id 唯一），Upsert 幂等。
 */

type MemoryDocRepo struct{ db *gorm.DB }

func NewMemoryDocRepo(db *gorm.DB) *MemoryDocRepo { return &MemoryDocRepo{db: db} }

// GetByUser 取该用户的记忆文档；无则返回 nil（懒创建由 service 决定）
func (r *MemoryDocRepo) GetByUser(ctx context.Context, userID model.ID) (*model.MemoryDoc, error) {
	var doc model.MemoryDoc
	err := dbFrom(ctx, r.db).Where("user_id = ?", userID).First(&doc).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &doc, nil
}

// Upsert 写入记忆文档（按 user_id 冲突更新）
func (r *MemoryDocRepo) Upsert(ctx context.Context, doc *model.MemoryDoc) error {
	return dbFrom(ctx, r.db).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"enabled", "content", "updated_at"}),
	}).Create(doc).Error
}
