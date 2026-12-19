package repository

import (
	"context"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
)

// SkillRepo 技能仓储
type SkillRepo struct{ db *gorm.DB }

func NewSkillRepo(db *gorm.DB) *SkillRepo { return &SkillRepo{db: db} }

var ErrSkillNotFound = errs.NotFound("技能不存在")

func (r *SkillRepo) ListAccessible(ctx context.Context, orgID, userID model.ID, deptChain []model.ID, seeAll bool) ([]model.Skill, error) {
	cond, args := resourceVisibleCond("skills", model.ResourceSkill, orgID, userID, deptChain, seeAll)
	var list []model.Skill
	err := dbFrom(ctx, r.db).
		Where("org_id = ?", orgID).
		Where(cond, args...).
		Order("updated_at DESC").Find(&list).Error
	return list, err
}

func (r *SkillRepo) GetByID(ctx context.Context, id, orgID model.ID) (*model.Skill, error) {
	var s model.Skill
	err := dbFrom(ctx, r.db).Where("id = ? AND org_id = ?", id, orgID).First(&s).Error
	if err != nil {
		return nil, translateNotFound(err, ErrSkillNotFound)
	}
	return &s, nil
}

func (r *SkillRepo) Create(ctx context.Context, s *model.Skill) error {
	return dbFrom(ctx, r.db).Create(s).Error
}

func (r *SkillRepo) Update(ctx context.Context, s *model.Skill) error {
	return dbFrom(ctx, r.db).Model(&model.Skill{}).Where("id = ?", s.ID).Updates(map[string]any{
		"name":        s.Name,
		"description": s.Description,
		"content":     s.Content,
		"file_id":     s.FileID,
		"entry_dir":   s.EntryDir,
		"file_count":  s.FileCount,
		"status":      s.Status,
	}).Error
}

func (r *SkillRepo) Delete(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Delete(&model.Skill{}, id).Error
}
