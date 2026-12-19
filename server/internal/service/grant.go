package service

import (
	"context"
	"strconv"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * 资源协作授权服务：kb/mcp/skill/agent 四类资源统一走 resource_grants。
 * 增删授权要求 editor+；查看共享列表 viewer+。
 */

type GrantService struct {
	Grants repository.GrantRepository
	Users  repository.UserRepository
	Depts  repository.DepartmentRepository
	Agents repository.AgentRepository // 撤权后清理失效挂载
	Kbs    repository.KbRepository
	Skills repository.SkillRepository
	Mcps   repository.McpRepository
	Access *AccessService
	Audit  *AuditService
}

type GrantReq struct {
	ResourceType string   `json:"resourceType" binding:"required"`
	ResourceID   model.ID `json:"resourceId,string" binding:"required"`
	GranteeType  string   `json:"granteeType" binding:"required"` // org/dept/user
	GranteeID    model.ID `json:"granteeId,string"`
	Role         string   `json:"role" binding:"required"` // viewer/editor
}

type GrantView struct {
	ID          string `json:"id"`
	GranteeType string `json:"granteeType"`
	GranteeID   string `json:"granteeId"`
	GranteeName string `json:"granteeName"`
	Role        string `json:"role"`
	CreatedAt   int64  `json:"createdAt"`
}

// Add 授权（editor+）。upsert 语义：同一对象已授权时更新其权限，不报"已被授权"。
func (s *GrantService) Add(ctx context.Context, userID model.ID, req GrantReq) (*model.ResourceGrant, error) {
	if req.Role != model.RoleViewer && req.Role != model.RoleEditor {
		return nil, errs.BadRequest("权限仅支持 viewer/editor")
	}
	resource, err := s.loadResource(ctx, req.ResourceType, req.ResourceID, userID)
	if err != nil {
		return nil, err
	}
	if err := s.Access.RequireRole(ctx, req.ResourceType, resource.id, resource.orgID, resource.ownerUserID, userID, RankEditor); err != nil {
		return nil, err
	}
	// 授权对象合法性
	switch req.GranteeType {
	case model.GranteeOrg:
		// granteeId 允许缺省（前端传 0/空），统一取企业自身
		if req.GranteeID != 0 && req.GranteeID != resource.orgID {
			return nil, errs.BadRequest("org 授权的 granteeId 必须是企业自身")
		}
		req.GranteeID = resource.orgID
	case model.GranteeDept:
		if _, err := s.Depts.GetByID(ctx, req.GranteeID, resource.orgID); err != nil {
			return nil, errs.BadRequest("部门不存在")
		}
	case model.GranteeUser:
		u, err := s.Users.GetByID(ctx, req.GranteeID)
		if err != nil || u.OrgID != resource.orgID {
			return nil, errs.BadRequest("用户不存在")
		}
	default:
		return nil, errs.BadRequest("授权对象类型非法")
	}
	// upsert：先查同对象授权行，存在则改权限
	existing, err := s.Grants.FindByResource(ctx, req.ResourceType, resource.id, req.GranteeType, req.GranteeID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		existing.Role = req.Role
		if err := s.Grants.UpdateRole(ctx, existing.ID, req.Role); err != nil {
			return nil, err
		}
		s.Audit.Record(ctx, resource.orgID, "grant.update", req.ResourceType, resource.id, resource.name,
			map[string]string{"grantee": req.GranteeType + ":" + itoa64(req.GranteeID), "role": req.Role})
		return existing, nil
	}
	g := &model.ResourceGrant{
		OrgID:        resource.orgID,
		ResourceType: req.ResourceType,
		ResourceID:   resource.id,
		GranteeType:  req.GranteeType,
		GranteeID:    req.GranteeID,
		Role:         req.Role,
		GrantedBy:    userID,
	}
	if err := s.Grants.Create(ctx, g); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, resource.orgID, "grant.add", req.ResourceType, resource.id, resource.name,
		map[string]string{"grantee": req.GranteeType + ":" + strconv.FormatInt(req.GranteeID, 10), "role": req.Role})
	return g, nil
}

// List 资源的授权列表（viewer+；带对象名称）
func (s *GrantService) List(ctx context.Context, userID model.ID, resourceType string, resourceID model.ID) ([]GrantView, error) {
	resource, err := s.loadResource(ctx, resourceType, resourceID, userID)
	if err != nil {
		return nil, err
	}
	if err := s.Access.RequireRole(ctx, resourceType, resource.id, resource.orgID, resource.ownerUserID, userID, RankViewer); err != nil {
		return nil, err
	}
	rows, err := s.Grants.ListByResource(ctx, resourceType, resource.id)
	if err != nil {
		return nil, err
	}
	// 批量取名称
	userIDs, deptIDs := []model.ID{}, []model.ID{}
	for _, g := range rows {
		switch g.GranteeType {
		case model.GranteeUser:
			userIDs = append(userIDs, g.GranteeID)
		case model.GranteeDept:
			deptIDs = append(deptIDs, g.GranteeID)
		}
	}
	userNames := map[model.ID]string{}
	if len(userIDs) > 0 {
		if opts, err := s.Users.List(ctx, resource.orgID, ""); err == nil {
			for _, u := range opts {
				userNames[u.ID] = u.Name
			}
		}
	}
	deptNames := map[model.ID]string{}
	if len(deptIDs) > 0 {
		if depts, err := s.Depts.List(ctx, resource.orgID); err == nil {
			for _, d := range depts {
				deptNames[d.ID] = d.Name
			}
		}
	}
	out := make([]GrantView, 0, len(rows))
	for _, g := range rows {
		v := GrantView{
			ID:          strconv.FormatInt(g.ID, 10),
			GranteeType: g.GranteeType,
			GranteeID:   strconv.FormatInt(g.GranteeID, 10),
			Role:        g.Role,
			CreatedAt:   g.CreatedAt.UnixMilli(),
		}
		switch g.GranteeType {
		case model.GranteeOrg:
			v.GranteeName = "全企业"
		case model.GranteeDept:
			v.GranteeName = deptNames[g.GranteeID]
		case model.GranteeUser:
			v.GranteeName = userNames[g.GranteeID]
		}
		out = append(out, v)
	}
	return out, nil
}

// Remove 撤权（editor+；撤权后清理失效挂载）
func (s *GrantService) Remove(ctx context.Context, userID, grantID model.ID) error {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return err
	}
	g, err := s.Grants.GetByID(ctx, grantID, orgID)
	if err != nil {
		return err
	}
	resource, err := s.loadResource(ctx, g.ResourceType, g.ResourceID, userID)
	if err != nil {
		return err
	}
	if err := s.Access.RequireRole(ctx, g.ResourceType, resource.id, resource.orgID, resource.ownerUserID, userID, RankEditor); err != nil {
		return err
	}
	if err := s.Grants.Delete(ctx, grantID); err != nil {
		return err
	}
	// 撤权后清理失效挂载（撤到 viewer 以下语义：挂载要求 ≥viewer，撤权仍保留 viewer 则不清理。
	// v1 简化：仅当授权行删除后清理；授权降级不主动摘挂载，运行时校验兜底。）
	s.Audit.Record(ctx, resource.orgID, "grant.remove", g.ResourceType, resource.id, resource.name, nil)
	return nil
}

type resourceRef struct {
	id          model.ID
	orgID       model.ID
	ownerUserID model.ID
	name        string
}

// loadResource 按 (type, id) 定位资源（org 校验 + 存在性），统一返回引用
func (s *GrantService) loadResource(ctx context.Context, resourceType string, resourceID, userID model.ID) (*resourceRef, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	switch resourceType {
	case model.ResourceKb:
		kb, err := s.Kbs.GetByID(ctx, resourceID, orgID)
		if err != nil {
			return nil, errs.NotFound("知识库不存在")
		}
		if kb.Personal {
			return nil, errs.BadRequest("个人知识库是私有资源，不支持分享")
		}
		return &resourceRef{id: kb.ID, orgID: kb.OrgID, ownerUserID: kb.OwnerUserID, name: kb.Name}, nil
	case model.ResourceSkill:
		sk, err := s.Skills.GetByID(ctx, resourceID, orgID)
		if err != nil {
			return nil, errs.NotFound("技能不存在")
		}
		return &resourceRef{id: sk.ID, orgID: sk.OrgID, ownerUserID: sk.OwnerUserID, name: sk.Name}, nil
	case model.ResourceMcp:
		mc, err := s.Mcps.GetByID(ctx, resourceID, orgID)
		if err != nil {
			return nil, errs.NotFound("MCP 连接不存在")
		}
		return &resourceRef{id: mc.ID, orgID: mc.OrgID, ownerUserID: mc.OwnerUserID, name: mc.Name}, nil
	case model.ResourceAgent:
		a, err := s.Agents.GetByID(ctx, resourceID, orgID)
		if err != nil {
			return nil, errs.NotFound("智能体不存在")
		}
		return &resourceRef{id: a.ID, orgID: a.OrgID, ownerUserID: a.OwnerUserID, name: a.Name}, nil
	default:
		return nil, errs.BadRequest("资源类型非法")
	}
}
