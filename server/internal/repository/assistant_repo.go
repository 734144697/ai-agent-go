package repository

import (
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"ai-agent-go/server/internal/model"
)

/*
 * AssistantChannelRepo 助理通道绑定仓储 + OrgSettingRepo 企业设置仓储。
 */

type AssistantChannelRepo struct{ db *gorm.DB }

func NewAssistantChannelRepo(db *gorm.DB) *AssistantChannelRepo {
	return &AssistantChannelRepo{db: db}
}

// GetByUserType 取该用户某通道的绑定行；无则返回 nil
func (r *AssistantChannelRepo) GetByUserType(ctx context.Context, userID model.ID, channelType string) (*model.AssistantChannel, error) {
	var row model.AssistantChannel
	err := dbFrom(ctx, r.db).
		Where("user_id = ? AND type = ?", userID, channelType).
		First(&row).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

// ListByType 取某通道的全部绑定行（worker 对账用：表很小，每用户至多一行）
func (r *AssistantChannelRepo) ListByType(ctx context.Context, channelType string) ([]model.AssistantChannel, error) {
	var rows []model.AssistantChannel
	err := dbFrom(ctx, r.db).Where("type = ?", channelType).Find(&rows).Error
	return rows, err
}

// Upsert 写入绑定行（user_id+type 冲突更新 status/wxid/qr_data/error/config）
func (r *AssistantChannelRepo) Upsert(ctx context.Context, row *model.AssistantChannel) error {
	return dbFrom(ctx, r.db).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "type"}},
		DoUpdates: clause.AssignmentColumns([]string{"status", "wx_id", "qr_data", "error", "config", "updated_at"}),
	}).Create(row).Error
}

// UpdateStatus 更新通道状态（含可选的二维码/错误清写）
func (r *AssistantChannelRepo) UpdateStatus(ctx context.Context, userID model.ID, channelType, status, qr, errMsg string) error {
	return dbFrom(ctx, r.db).Model(&model.AssistantChannel{}).
		Where("user_id = ? AND type = ?", userID, channelType).
		Updates(map[string]any{"status": status, "qr_data": qr, "error": errMsg}).Error
}

// UpdateWxID 记录绑定微信的 wxid（worker 收到首条消息时学习写入，前端展示用）
func (r *AssistantChannelRepo) UpdateWxID(ctx context.Context, userID model.ID, channelType, wxID string) error {
	return dbFrom(ctx, r.db).Model(&model.AssistantChannel{}).
		Where("user_id = ? AND type = ?", userID, channelType).
		Update("wx_id", wxID).Error
}

type OrgSettingRepo struct{ db *gorm.DB }

func NewOrgSettingRepo(db *gorm.DB) *OrgSettingRepo { return &OrgSettingRepo{db: db} }

// Get 取企业设置；无则返回 nil
func (r *OrgSettingRepo) Get(ctx context.Context, orgID model.ID, key string) (*model.OrgSetting, error) {
	var row model.OrgSetting
	err := dbFrom(ctx, r.db).Where("org_id = ? AND key = ?", orgID, key).First(&row).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

// Upsert 写入企业设置（org_id+key 冲突更新 value）
func (r *OrgSettingRepo) Upsert(ctx context.Context, row *model.OrgSetting) error {
	return dbFrom(ctx, r.db).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "org_id"}, {Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
	}).Create(row).Error
}
