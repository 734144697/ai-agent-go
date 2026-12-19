package repository

import (
	"context"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
)

// ModelProviderRepo 模型配置仓储
type ModelProviderRepo struct{ db *gorm.DB }

func NewModelProviderRepo(db *gorm.DB) *ModelProviderRepo { return &ModelProviderRepo{db: db} }

var ErrProviderNotFound = errs.NotFound("模型配置不存在")

func (r *ModelProviderRepo) List(ctx context.Context, orgID model.ID) ([]model.ModelProvider, error) {
	var list []model.ModelProvider
	err := dbFrom(ctx, r.db).Where("org_id = ?", orgID).Order("model_type, id").Find(&list).Error
	return list, err
}

func (r *ModelProviderRepo) ListByType(ctx context.Context, orgID model.ID, modelType string) ([]model.ModelProvider, error) {
	var list []model.ModelProvider
	err := dbFrom(ctx, r.db).
		Where("org_id = ? AND model_type = ?", orgID, modelType).
		Order("is_default DESC, id").Find(&list).Error
	return list, err
}

func (r *ModelProviderRepo) GetByID(ctx context.Context, id, orgID model.ID) (*model.ModelProvider, error) {
	var p model.ModelProvider
	err := dbFrom(ctx, r.db).Where("id = ? AND org_id = ?", id, orgID).First(&p).Error
	if err != nil {
		return nil, translateNotFound(err, ErrProviderNotFound)
	}
	return &p, nil
}

// GetDefault 取某类型默认配置；无标记默认则取同类型第一个 active 的
func (r *ModelProviderRepo) GetDefault(ctx context.Context, orgID model.ID, modelType string) (*model.ModelProvider, error) {
	var p model.ModelProvider
	err := dbFrom(ctx, r.db).
		Where("org_id = ? AND model_type = ? AND status = ?", orgID, modelType, model.ProviderActive).
		Order("is_default DESC, id").First(&p).Error
	if err != nil {
		return nil, translateNotFound(err, ErrProviderNotFound)
	}
	return &p, nil
}

func (r *ModelProviderRepo) Create(ctx context.Context, p *model.ModelProvider) error {
	return dbFrom(ctx, r.db).Create(p).Error
}

func (r *ModelProviderRepo) Update(ctx context.Context, p *model.ModelProvider) error {
	return dbFrom(ctx, r.db).Model(&model.ModelProvider{}).Where("id = ?", p.ID).Updates(map[string]any{
		"name":       p.Name,
		"model_type": p.ModelType,
		"base_url":   p.BaseURL,
		"api_key":    p.APIKey,
		"model_name": p.ModelName,
		"params":     p.Params,
		"is_default": p.IsDefault,
		"status":     p.Status,
	}).Error
}

func (r *ModelProviderRepo) ClearDefault(ctx context.Context, orgID model.ID, modelType string, exceptID model.ID) error {
	return dbFrom(ctx, r.db).Model(&model.ModelProvider{}).
		Where("org_id = ? AND model_type = ? AND id <> ?", orgID, modelType, exceptID).
		Update("is_default", false).Error
}

func (r *ModelProviderRepo) Delete(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Delete(&model.ModelProvider{}, id).Error
}
