package service

import (
	"context"
	"encoding/json"
	"regexp"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * 功能角色服务（RBAC）：角色的 CRUD 与用户绑定。
 * 角色管"平台管理能力"（权限码），资源协作授权（viewer/editor）走 grant.go，两者互不替代。
 */

type RoleService struct {
	Roles  repository.RoleRepository
	Users  repository.UserRepository
	Tx     repository.TxRunner
	Access *AccessService
	Audit  *AuditService
}

var roleCodeRE = regexp.MustCompile(`^[a-zA-Z0-9_-]{2,64}$`)

type RoleReq struct {
	Code        string   `json:"code" binding:"required"`
	Name        string   `json:"name" binding:"required"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
	Status      string   `json:"status"`
}

func (s *RoleService) List(ctx context.Context, orgID model.ID) ([]model.Role, error) {
	return s.Roles.List(ctx, orgID)
}

func (s *RoleService) Create(ctx context.Context, orgID model.ID, req RoleReq) (*model.Role, error) {
	if err := validateRoleReq(req); err != nil {
		return nil, err
	}
	r := &model.Role{
		OrgID:       orgID,
		Code:        req.Code,
		Name:        req.Name,
		Description: req.Description,
		Permissions: permissionsJSON(req.Permissions),
		Status:      model.RoleActive,
	}
	if err := s.Roles.Create(ctx, r); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "role.create", "role", r.ID, r.Name, nil)
	return r, nil
}

func (s *RoleService) Update(ctx context.Context, orgID, id model.ID, req RoleReq) (*model.Role, error) {
	if err := validateRoleReq(req); err != nil {
		return nil, err
	}
	r, err := s.Roles.GetByID(ctx, id, orgID)
	if err != nil {
		return nil, err
	}
	r.Name = req.Name
	r.Description = req.Description
	r.Permissions = permissionsJSON(req.Permissions)
	if req.Status != "" {
		r.Status = req.Status
	}
	if err := s.Roles.Update(ctx, r); err != nil {
		return nil, err
	}
	s.Access.Invalidate(0) // 角色权限变更影响面广，清全缓存
	s.Audit.Record(ctx, orgID, "role.update", "role", r.ID, r.Name, nil)
	return r, nil
}

// Delete 物理删除：有用户绑定时拒绝
func (s *RoleService) Delete(ctx context.Context, orgID, id model.ID) error {
	r, err := s.Roles.GetByID(ctx, id, orgID)
	if err != nil {
		return err
	}
	if n, err := s.Roles.CountUsers(ctx, id); err != nil {
		return err
	} else if n > 0 {
		return errs.BadRequest("仍有用户绑定该角色，请先解除绑定")
	}
	if err := s.Roles.Delete(ctx, id); err != nil {
		return err
	}
	s.Audit.Record(ctx, orgID, "role.delete", "role", r.ID, r.Name, nil)
	return nil
}

// SetUserRoles 全量覆盖某用户的角色绑定（用户管理界面调用）
func (s *RoleService) SetUserRoles(ctx context.Context, orgID, userID model.ID, roleIDs []model.ID) error {
	for _, rid := range roleIDs {
		if _, err := s.Roles.GetByID(ctx, rid, orgID); err != nil {
			return errs.BadRequest("角色不存在")
		}
	}
	if err := s.Roles.ReplaceUserRoles(ctx, userID, orgID, roleIDs); err != nil {
		return err
	}
	s.Access.Invalidate(userID)
	return nil
}

// ListUserRoles 用户绑定的角色 ID 列表（编辑回显用）
func (s *RoleService) ListUserRoles(ctx context.Context, userID model.ID) ([]model.ID, error) {
	list, err := s.Roles.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]model.ID, 0, len(list))
	for _, r := range list {
		ids = append(ids, r.ID)
	}
	return ids, nil
}

func validateRoleReq(req RoleReq) error {
	if !roleCodeRE.MatchString(req.Code) {
		return errs.BadRequest("角色编码为 2~64 位字母数字下划线中划线")
	}
	if req.Status != "" && req.Status != model.RoleActive && req.Status != model.RoleDisabled {
		return errs.BadRequest("非法状态")
	}
	return nil
}

// permissionsJSON 校验权限码白名单并序列化为 jsonb
func permissionsJSON(perms []string) model.JSONB {
	valid := map[string]struct{}{}
	for _, p := range model.AllPermissions {
		valid[p] = struct{}{}
	}
	out := make([]string, 0, len(perms))
	seen := map[string]struct{}{}
	for _, p := range perms {
		if _, ok := valid[p]; !ok {
			continue // 非法权限码静默丢弃（白名单校验）
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	b, _ := json.Marshal(out)
	return model.JSONB(b)
}
