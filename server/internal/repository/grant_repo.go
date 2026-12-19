package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
)

// GrantRepo 资源协作授权仓储（resource_grants，硬删语义）
type GrantRepo struct{ db *gorm.DB }

func NewGrantRepo(db *gorm.DB) *GrantRepo { return &GrantRepo{db: db} }

var ErrGrantNotFound = errs.NotFound("授权记录不存在")

// Create 新增授权；唯一索引冲突（同资源同对象）翻译为业务错误
func (r *GrantRepo) Create(ctx context.Context, g *model.ResourceGrant) error {
	err := dbFrom(ctx, r.db).Create(g).Error
	if err != nil && isUniqueViolation(err) {
		return errs.BadRequest("该对象已被授权")
	}
	return err
}

func (r *GrantRepo) ListByResource(ctx context.Context, resourceType string, resourceID model.ID) ([]model.ResourceGrant, error) {
	var list []model.ResourceGrant
	err := dbFrom(ctx, r.db).
		Where("resource_type = ? AND resource_id = ?", resourceType, resourceID).
		Order("created_at").Find(&list).Error
	return list, err
}

func (r *GrantRepo) GetByID(ctx context.Context, id, orgID model.ID) (*model.ResourceGrant, error) {
	var g model.ResourceGrant
	err := dbFrom(ctx, r.db).Where("id = ? AND org_id = ?", id, orgID).First(&g).Error
	if err != nil {
		return nil, translateNotFound(err, ErrGrantNotFound)
	}
	return &g, nil
}

// Delete 撤权（硬删，立即生效）
func (r *GrantRepo) Delete(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Delete(&model.ResourceGrant{}, id).Error
}

// FindByResource 查同对象的已有授权行；无则返回 nil（upsert 判定用）
func (r *GrantRepo) FindByResource(ctx context.Context, resourceType string, resourceID model.ID, granteeType string, granteeID model.ID) (*model.ResourceGrant, error) {
	var g model.ResourceGrant
	err := dbFrom(ctx, r.db).
		Where("resource_type = ? AND resource_id = ? AND grantee_type = ? AND grantee_id = ?",
			resourceType, resourceID, granteeType, granteeID).
		First(&g).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &g, nil
}

// UpdateRole 更新授权行权限
func (r *GrantRepo) UpdateRole(ctx context.Context, id model.ID, role string) error {
	return dbFrom(ctx, r.db).Model(&model.ResourceGrant{}).Where("id = ?", id).
		Update("role", role).Error
}

// RoleOn 计算用户在某资源上的最高授权角色（user/org/dept 三态命中取最高）。
// owner 与 org admin 的判定在 service 层（RoleOn 只看授权表）。
func (r *GrantRepo) RoleOn(ctx context.Context, resourceType string, resourceID, userID, orgID model.ID, deptChain []model.ID) (string, error) {
	cond := `((grantee_type = 'user' AND grantee_id = ?) OR (grantee_type = 'org' AND grantee_id = ?)`
	args := []any{userID, orgID}
	if len(deptChain) > 0 {
		cond += ` OR (grantee_type = 'dept' AND grantee_id IN (?))`
		args = append(args, deptChain)
	}
	cond += `)`
	var list []model.ResourceGrant
	err := dbFrom(ctx, r.db).
		Where("resource_type = ? AND resource_id = ?", resourceType, resourceID).
		Where(cond, args...).
		Find(&list).Error
	if err != nil {
		return "", err
	}
	best := ""
	for _, g := range list {
		if model.RoleRank[g.Role] > model.RoleRank[best] {
			best = g.Role
		}
	}
	return best, nil
}
