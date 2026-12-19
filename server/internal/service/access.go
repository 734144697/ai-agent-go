package service

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * access：两套权限的统一判定入口。
 *   1. 功能权限（RBAC）：is_org_admin 直通；否则查 user_roles → roles.permissions；
 *   2. 资源角色：owner(3) > org admin=editor(2) > 授权命中 editor(2)/viewer(1)。
 * 短缓存（60s）避免每个请求都查库；用户被禁用/角色变更后最多 60s 生效。
 */

// 资源角色等级（owner 最高；model.RoleRank 只有 viewer/editor，owner 在此补齐）
const (
	rankViewer = 1
	rankEditor = 2
	rankOwner  = 3
)

// RankViewer/RankEditor 对外暴露给各资源服务做最低等级校验
const (
	RankViewer = rankViewer
	RankEditor = rankEditor
)

const permCacheTTL = 60 * time.Second

type permEntry struct {
	orgID      model.ID
	deptID     model.ID
	deptChain  []model.ID
	isOrgAdmin bool
	perms      map[string]struct{}
	expire     time.Time
}

// AccessService 权限判定服务
type AccessService struct {
	Users  repository.UserRepository
	Roles  repository.RoleRepository
	Grants repository.GrantRepository
	Depts  repository.DepartmentRepository

	mu    sync.Mutex
	cache map[model.ID]*permEntry
}

func NewAccessService(users repository.UserRepository, roles repository.RoleRepository, grants repository.GrantRepository, depts repository.DepartmentRepository) *AccessService {
	return &AccessService{Users: users, Roles: roles, Grants: grants, Depts: depts, cache: map[model.ID]*permEntry{}}
}

// entry 取（或加载）用户权限缓存
func (s *AccessService) entry(ctx context.Context, userID model.ID) (*permEntry, error) {
	s.mu.Lock()
	if e, ok := s.cache[userID]; ok && time.Now().Before(e.expire) {
		s.mu.Unlock()
		return e, nil
	}
	s.mu.Unlock()

	user, err := s.Users.GetByID(ctx, userID)
	if err != nil {
		return nil, errs.Unauthorized("用户不存在")
	}
	chain, err := s.Depts.GetDeptChain(ctx, user.OrgID, derefID(user.DeptID))
	if err != nil {
		return nil, err
	}
	perms := map[string]struct{}{}
	roles, err := s.Roles.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, ro := range roles {
		for _, p := range parsePermissions(ro.Permissions) {
			perms[p] = struct{}{}
		}
	}
	e := &permEntry{
		orgID:      user.OrgID,
		deptID:     derefID(user.DeptID),
		deptChain:  chain,
		isOrgAdmin: user.IsOrgAdmin,
		perms:      perms,
		expire:     time.Now().Add(permCacheTTL),
	}

	s.mu.Lock()
	s.cache[userID] = e
	s.mu.Unlock()
	return e, nil
}

// Invalidate 用户/角色变更后清缓存（简单起见按用户清）
func (s *AccessService) Invalidate(userID model.ID) {
	s.mu.Lock()
	delete(s.cache, userID)
	s.mu.Unlock()
}

// HasPermission 功能权限判定（middleware.PermissionChecker 签名）
func (s *AccessService) HasPermission(ctx context.Context, userID model.ID, perm string) (bool, error) {
	e, err := s.entry(ctx, userID)
	if err != nil {
		return false, err
	}
	if e.isOrgAdmin {
		return true, nil
	}
	_, ok := e.perms[perm]
	return ok, nil
}

// ViewerInfo 视角信息：orgID / deptChain / 是否 org admin（资源列表查询的公共参数）
func (s *AccessService) ViewerInfo(ctx context.Context, userID model.ID) (orgID model.ID, deptChain []model.ID, isOrgAdmin bool, err error) {
	e, err := s.entry(ctx, userID)
	if err != nil {
		return 0, nil, false, err
	}
	return e.orgID, e.deptChain, e.isOrgAdmin, nil
}

// ResourceRole 资源角色判定（含 owner 与 org admin 直通）
func (s *AccessService) ResourceRole(ctx context.Context, resourceType string, resourceID, orgID, ownerUserID, userID model.ID) (int, error) {
	e, err := s.entry(ctx, userID)
	if err != nil {
		return 0, err
	}
	if userID == ownerUserID {
		return rankOwner, nil
	}
	if e.isOrgAdmin {
		return rankEditor, nil
	}
	role, err := s.Grants.RoleOn(ctx, resourceType, resourceID, userID, orgID, e.deptChain)
	if err != nil {
		return 0, err
	}
	return model.RoleRank[role], nil
}

// RequireRole 校验资源角色达到 min，不足返回 403
func (s *AccessService) RequireRole(ctx context.Context, resourceType string, resourceID, orgID, ownerUserID, userID model.ID, min int) error {
	rank, err := s.ResourceRole(ctx, resourceType, resourceID, orgID, ownerUserID, userID)
	if err != nil {
		return err
	}
	if rank < min {
		return errs.Forbidden("没有该资源的操作权限")
	}
	return nil
}

// parsePermissions 解析角色权限码 JSON（格式非法时静默为空——角色数据损坏不放大成请求失败）
func parsePermissions(raw model.JSONB) []string {
	if raw == "" {
		return nil
	}
	var ps []string
	if err := json.Unmarshal([]byte(raw), &ps); err != nil {
		return nil
	}
	return ps
}

func derefID(p *model.ID) model.ID {
	if p == nil {
		return 0
	}
	return *p
}
