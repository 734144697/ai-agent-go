package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/model"
)

/*
 * SystemConnectionRepo 系统连接仓储：用户登记的外部系统登录入口（browser_* 工具用）。
 * 归属校验走 GetOwned（user_id 双条件），与定时任务同模式。
 */

type SystemConnectionRepo struct{ db *gorm.DB }

func NewSystemConnectionRepo(db *gorm.DB) *SystemConnectionRepo {
	return &SystemConnectionRepo{db: db}
}

// GetOwned 取本人的系统连接；不存在或非本人返回 ErrSystemConnectionNotFound
func (r *SystemConnectionRepo) GetOwned(ctx context.Context, id, userID model.ID) (*model.SystemConnection, error) {
	var c model.SystemConnection
	err := dbFrom(ctx, r.db).Where("id = ? AND user_id = ?", id, userID).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrSystemConnectionNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// ListByUser 用户的全部系统连接（每用户至多几十条，不分页）
func (r *SystemConnectionRepo) ListByUser(ctx context.Context, userID model.ID) ([]model.SystemConnection, error) {
	var list []model.SystemConnection
	err := dbFrom(ctx, r.db).Where("user_id = ?", userID).
		Order("created_at DESC").Find(&list).Error
	return list, err
}

// CountByUser 数量上限校验用
func (r *SystemConnectionRepo) CountByUser(ctx context.Context, userID model.ID) (int64, error) {
	var n int64
	err := dbFrom(ctx, r.db).Model(&model.SystemConnection{}).
		Where("user_id = ?", userID).Count(&n).Error
	return n, err
}

func (r *SystemConnectionRepo) Create(ctx context.Context, c *model.SystemConnection) error {
	return dbFrom(ctx, r.db).Create(c).Error
}

func (r *SystemConnectionRepo) Update(ctx context.Context, c *model.SystemConnection) error {
	return dbFrom(ctx, r.db).Model(&model.SystemConnection{}).
		Where("id = ?", c.ID).
		Updates(map[string]any{
			"name": c.Name, "url": c.URL, "login_url": c.LoginURL,
			"username": c.Username, "password_enc": c.PasswordEnc, "note": c.Note,
		}).Error
}

// Delete 软删（gorm.DeletedAt，业务主体可恢复）
func (r *SystemConnectionRepo) Delete(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Where("id = ?", id).Delete(&model.SystemConnection{}).Error
}
