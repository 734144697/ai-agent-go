package repository

import (
	"context"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
)

// RoleRepo 功能角色仓储（roles + user_roles）
type RoleRepo struct{ db *gorm.DB }

func NewRoleRepo(db *gorm.DB) *RoleRepo { return &RoleRepo{db: db} }

var ErrRoleNotFound = errs.NotFound("角色不存在")

func (r *RoleRepo) List(ctx context.Context, orgID model.ID) ([]model.Role, error) {
	var list []model.Role
	err := dbFrom(ctx, r.db).Where("org_id = ?", orgID).Order("id").Find(&list).Error
	return list, err
}

func (r *RoleRepo) GetByID(ctx context.Context, id, orgID model.ID) (*model.Role, error) {
	var ro model.Role
	err := dbFrom(ctx, r.db).Where("id = ? AND org_id = ?", id, orgID).First(&ro).Error
	if err != nil {
		return nil, translateNotFound(err, ErrRoleNotFound)
	}
	return &ro, nil
}

// Create 创建角色；org 内 code 唯一冲突翻译为业务错误
func (r *RoleRepo) Create(ctx context.Context, ro *model.Role) error {
	err := dbFrom(ctx, r.db).Create(ro).Error
	if err != nil && isUniqueViolation(err) {
		return errs.BadRequest("角色编码已存在")
	}
	return err
}

func (r *RoleRepo) Update(ctx context.Context, ro *model.Role) error {
	err := dbFrom(ctx, r.db).Model(&model.Role{}).Where("id = ?", ro.ID).Updates(map[string]any{
		"name":        ro.Name,
		"description": ro.Description,
		"permissions": ro.Permissions,
		"status":      ro.Status,
	}).Error
	if err != nil && isUniqueViolation(err) {
		return errs.BadRequest("角色编码已存在")
	}
	return err
}

// Delete 物理删除（service 层保证无用户绑定；绑定关系硬删随行）
func (r *RoleRepo) Delete(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Delete(&model.Role{}, id).Error
}

func (r *RoleRepo) CountUsers(ctx context.Context, roleID model.ID) (int64, error) {
	var n int64
	err := dbFrom(ctx, r.db).Model(&model.UserRole{}).Where("role_id = ?", roleID).Count(&n).Error
	return n, err
}

// ReplaceUserRoles 全量覆盖某用户的角色绑定（差量删除+插入；事务由 service 层保证）
func (r *RoleRepo) ReplaceUserRoles(ctx context.Context, userID, orgID model.ID, roleIDs []model.ID) error {
	db := dbFrom(ctx, r.db)
	if err := db.Where("user_id = ?", userID).Delete(&model.UserRole{}).Error; err != nil {
		return err
	}
	if len(roleIDs) == 0 {
		return nil
	}
	rows := make([]model.UserRole, 0, len(roleIDs))
	for _, rid := range roleIDs {
		rows = append(rows, model.UserRole{UserID: userID, RoleID: rid, OrgID: orgID})
	}
	return db.Create(&rows).Error
}

// ListByUser 用户绑定的角色（disabled 的跳过——停用角色不再生效）
func (r *RoleRepo) ListByUser(ctx context.Context, userID model.ID) ([]model.Role, error) {
	var list []model.Role
	err := dbFrom(ctx, r.db).
		Joins("JOIN user_roles ur ON ur.role_id = roles.id AND ur.user_id = ?", userID).
		Where("roles.status = ?", model.RoleActive).
		Find(&list).Error
	return list, err
}
