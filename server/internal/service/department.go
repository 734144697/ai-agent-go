package service

import (
	"context"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * 部门服务：树形 CRUD。
 * 删除策略：部门直接物理删除——仅限空部门（无子部门、无成员）；
 * status 字段保留但不再有归档语义（v5.1 移除归档概念）。
 */

type DepartmentService struct {
	Depts repository.DepartmentRepository
	Users repository.UserRepository
	Tx    repository.TxRunner
	Audit *AuditService
}

// DeptTreeItem 树节点（children 递归）
type DeptTreeItem struct {
	model.Department
	Children []*DeptTreeItem `json:"children,omitempty"`
}

// Tree 全量部门树
func (s *DepartmentService) Tree(ctx context.Context, orgID model.ID) ([]*DeptTreeItem, error) {
	list, err := s.Depts.List(ctx, orgID)
	if err != nil {
		return nil, err
	}
	return buildDeptTree(list), nil
}

func buildDeptTree(list []model.Department) []*DeptTreeItem {
	byID := make(map[model.ID]*DeptTreeItem, len(list))
	for i := range list {
		byID[list[i].ID] = &DeptTreeItem{Department: list[i]}
	}
	var roots []*DeptTreeItem
	for i := range list {
		d := byID[list[i].ID]
		if d.ParentID != nil {
			if p, ok := byID[*d.ParentID]; ok {
				p.Children = append(p.Children, d)
				continue
			}
		}
		roots = append(roots, d)
	}
	return roots
}

type DeptReq struct {
	ParentID     *model.ID `json:"parentId,string,omitempty"`
	Name         string    `json:"name" binding:"required"`
	SortOrder    int       `json:"sortOrder"`
	LeaderUserID *model.ID `json:"leaderUserId,string,omitempty"`
}

func (s *DepartmentService) Create(ctx context.Context, orgID model.ID, req DeptReq) (*model.Department, error) {
	if req.ParentID != nil && *req.ParentID != 0 {
		if _, err := s.Depts.GetByID(ctx, *req.ParentID, orgID); err != nil {
			return nil, errs.BadRequest("上级部门不存在")
		}
	}
	d := &model.Department{
		OrgID:        orgID,
		ParentID:     normalizeID(req.ParentID),
		Name:         req.Name,
		SortOrder:    req.SortOrder,
		LeaderUserID: normalizeID(req.LeaderUserID),
		Status:       model.DeptActive,
	}
	if err := s.Depts.Create(ctx, d); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "dept.create", "dept", d.ID, d.Name, nil)
	return d, nil
}

// Update 更新部门（支持移动父级：禁止移到自己或自己的子孙下，防环）
func (s *DepartmentService) Update(ctx context.Context, orgID, id model.ID, req DeptReq) (*model.Department, error) {
	d, err := s.Depts.GetByID(ctx, id, orgID)
	if err != nil {
		return nil, err
	}
	newParent := normalizeID(req.ParentID)
	if newParent != nil {
		if *newParent == d.ID {
			return nil, errs.BadRequest("上级部门不能是自己")
		}
		if ok, _ := s.Depts.IsDescendant(ctx, orgID, d.ID, *newParent); ok {
			return nil, errs.BadRequest("上级部门不能是自己的子部门")
		}
		if _, err := s.Depts.GetByID(ctx, *newParent, orgID); err != nil {
			return nil, errs.BadRequest("上级部门不存在")
		}
	}
	d.ParentID = newParent
	d.Name = req.Name
	d.SortOrder = req.SortOrder
	d.LeaderUserID = normalizeID(req.LeaderUserID)
	if err := s.Depts.Update(ctx, d); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "dept.update", "dept", d.ID, d.Name, nil)
	return d, nil
}

// Delete 物理删除：仅空部门（无子部门、无成员）。
// 部门没有归档概念（v5.1 移除）：删不掉的部门说明还在使用，移出成员/子部门后即可物理删除。
func (s *DepartmentService) Delete(ctx context.Context, orgID, id model.ID) error {
	d, err := s.Depts.GetByID(ctx, id, orgID)
	if err != nil {
		return err
	}
	if n, err := s.Depts.CountChildren(ctx, id); err != nil {
		return err
	} else if n > 0 {
		return errs.BadRequest("存在子部门，请先处理子部门")
	}
	if n, err := s.Users.CountByDept(ctx, id); err != nil {
		return err
	} else if n > 0 {
		return errs.BadRequest("部门下还有成员，请先移出成员")
	}
	if err := s.Depts.Delete(ctx, id); err != nil {
		return err
	}
	s.Audit.Record(ctx, orgID, "dept.delete", "dept", d.ID, d.Name, nil)
	return nil
}

func normalizeID(p *model.ID) *model.ID {
	if p == nil || *p == 0 {
		return nil
	}
	return p
}
