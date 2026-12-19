package service

import (
	"context"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * 项目服务：会话的工作台分组（Codex 式"项目 → 会话"）。
 * v1 个人工作台（仅 owner 可见）；将来团队共享复用 resource_grants 加 resource_type=project。
 */

type ProjectService struct {
	Projects repository.ProjectRepository
	Convs    repository.ConversationRepository
	Tx       repository.TxRunner
}

type ProjectReq struct {
	Name        string `json:"name" binding:"required"`
	Description string `json:"description"`
	SortOrder   int    `json:"sortOrder"`
	Archived    *bool  `json:"archived"`
}

func (s *ProjectService) List(ctx context.Context, userID model.ID) ([]model.Project, error) {
	return s.Projects.ListByUser(ctx, userID)
}

func (s *ProjectService) Create(ctx context.Context, userID model.ID, req ProjectReq) (*model.Project, error) {
	p := &model.Project{
		OwnerUserID: userID,
		Name:        req.Name,
		Description: req.Description,
		SortOrder:   req.SortOrder,
	}
	if err := s.Projects.Create(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *ProjectService) Update(ctx context.Context, userID, id model.ID, req ProjectReq) (*model.Project, error) {
	p, err := s.Projects.GetOwned(ctx, id, userID)
	if err != nil {
		return nil, err
	}
	p.Name = req.Name
	p.Description = req.Description
	p.SortOrder = req.SortOrder
	if req.Archived != nil {
		p.ArchivedAt = nil
		if *req.Archived {
			now := nowUTC()
			p.ArchivedAt = &now
		}
	}
	if err := s.Projects.Update(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *ProjectService) Delete(ctx context.Context, userID, id model.ID) error {
	if _, err := s.Projects.GetOwned(ctx, id, userID); err != nil {
		return err
	}
	return s.Projects.Delete(ctx, id)
}

// Touch 会话活动后刷新项目活跃时间（侧边栏排序）
func (s *ProjectService) Touch(ctx context.Context, projectID model.ID) {
	if projectID == 0 {
		return
	}
	_ = s.Projects.Touch(ctx, projectID, nowUTC())
}
