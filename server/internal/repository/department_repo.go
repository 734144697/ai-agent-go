package repository

import (
	"context"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
)

// DepartmentRepo 部门表仓储
type DepartmentRepo struct{ db *gorm.DB }

func NewDepartmentRepo(db *gorm.DB) *DepartmentRepo { return &DepartmentRepo{db: db} }

func (r *DepartmentRepo) List(ctx context.Context, orgID model.ID) ([]model.Department, error) {
	var list []model.Department
	err := dbFrom(ctx, r.db).Where("org_id = ?", orgID).Order("sort_order, id").Find(&list).Error
	return list, err
}

func (r *DepartmentRepo) GetByID(ctx context.Context, id, orgID model.ID) (*model.Department, error) {
	var d model.Department
	err := dbFrom(ctx, r.db).Where("id = ? AND org_id = ?", id, orgID).First(&d).Error
	if err != nil {
		return nil, translateNotFound(err, ErrDeptNotFound)
	}
	return &d, nil
}

// Create 创建部门；同级重名（函数唯一索引）冲突翻译为业务错误
func (r *DepartmentRepo) Create(ctx context.Context, d *model.Department) error {
	err := dbFrom(ctx, r.db).Create(d).Error
	if err != nil && isUniqueViolation(err) {
		return errs.BadRequest("同级下已存在同名部门")
	}
	return err
}

func (r *DepartmentRepo) Update(ctx context.Context, d *model.Department) error {
	err := dbFrom(ctx, r.db).Model(&model.Department{}).Where("id = ?", d.ID).Updates(map[string]any{
		"parent_id":      d.ParentID,
		"name":           d.Name,
		"sort_order":     d.SortOrder,
		"leader_user_id": d.LeaderUserID,
		"status":         d.Status,
	}).Error
	if err != nil && isUniqueViolation(err) {
		return errs.BadRequest("同级下已存在同名部门")
	}
	return err
}

// Delete 物理删除（service 层保证已无子部门、无用户）
func (r *DepartmentRepo) Delete(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Delete(&model.Department{}, id).Error
}

func (r *DepartmentRepo) CountChildren(ctx context.Context, id model.ID) (int64, error) {
	var n int64
	err := dbFrom(ctx, r.db).Model(&model.Department{}).Where("parent_id = ?", id).Count(&n).Error
	return n, err
}

// GetDeptChain 部门自身及其全部祖先 ID（递归 CTE）。
// 资源授权的 dept 覆盖语义：授权给部门 D = D 及其子树成员可见，反过来说
// 用户 U（在部门 L）命中"U 部门链上任意部门的授权行"。
func (r *DepartmentRepo) GetDeptChain(ctx context.Context, orgID, deptID model.ID) ([]model.ID, error) {
	if deptID == 0 {
		return nil, nil
	}
	sql := `
WITH RECURSIVE chain AS (
    SELECT id, parent_id FROM departments WHERE id = ? AND org_id = ?
    UNION ALL
    SELECT d.id, d.parent_id FROM departments d JOIN chain c ON d.id = c.parent_id
)
SELECT id FROM chain`
	var ids []model.ID
	err := dbFrom(ctx, r.db).Raw(sql, deptID, orgID).Scan(&ids).Error
	return ids, err
}

// IsDescendant child 是否 parent 自身或其子孙（移动部门时防环）
func (r *DepartmentRepo) IsDescendant(ctx context.Context, orgID, parent, child model.ID) (bool, error) {
	if parent == child {
		return true, nil
	}
	sql := `
WITH RECURSIVE tree AS (
    SELECT id FROM departments WHERE id = ? AND org_id = ?
    UNION ALL
    SELECT d.id FROM departments d JOIN tree t ON d.parent_id = t.id
)
SELECT EXISTS(SELECT 1 FROM tree WHERE id = ?) AS hit`
	var hit bool
	err := dbFrom(ctx, r.db).Raw(sql, parent, orgID, child).Scan(&hit).Error
	return hit, err
}

var ErrDeptNotFound = errs.NotFound("部门不存在")
