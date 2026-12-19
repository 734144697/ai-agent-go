package service

import (
	"context"
	"time"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

// ----- 会话 -----

type ConversationService struct {
	Convs    repository.ConversationRepository
	Msgs     repository.MessageRepository
	Projects repository.ProjectRepository
	Agents   repository.AgentRepository
	Tx       repository.TxRunner
}

func (s *ConversationService) List(ctx context.Context, userID model.ID) ([]model.Conversation, error) {
	return s.Convs.ListByUser(ctx, userID)
}

// ListByProject 按项目过滤（projectID 为 nil=全部；指向 0=仅快速会话/未分组）
func (s *ConversationService) ListByProject(ctx context.Context, userID model.ID, projectID *model.ID) ([]model.Conversation, error) {
	return s.Convs.ListByUserProject(ctx, userID, projectID)
}

// Create 新建会话（可挂项目与智能体；主键由 model.Base 钩子生成雪花 ID）。
// projectId：空=快速会话（新任务）；有值=项目内会话（归属校验）。
// agentId：空=默认助手；有值=已发布智能体（draft 不可选用，与选择器口径一致）。
func (s *ConversationService) Create(ctx context.Context, orgID, userID model.ID, title string, projectID, agentID *model.ID) (*model.Conversation, error) {
	if projectID != nil && *projectID != 0 {
		if _, err := s.Projects.GetOwned(ctx, *projectID, userID); err != nil {
			return nil, repository.ErrProjectNotFound
		}
	}
	if agentID != nil && *agentID != 0 {
		if err := s.mustPublishedAgent(ctx, orgID, *agentID); err != nil {
			return nil, err
		}
	}
	conv := &model.Conversation{
		OrgID:     orgID,
		UserID:    userID,
		ProjectID: normalizeID(projectID),
		AgentID:   normalizeID(agentID),
		Title:     title,
	}
	if err := s.Convs.Create(ctx, conv); err != nil {
		return nil, err
	}
	if conv.ProjectID != nil {
		s.touchProject(ctx, *conv.ProjectID)
	}
	return conv, nil
}

// SwitchAgent 切换会话的智能体（agentID 为 nil/0 = 切回默认助手）。
// agent 配置每轮对话实时加载（deep.go resolveAgent）：下一轮消息即用新 agent 生效，
// 历史消息原样保留。
func (s *ConversationService) SwitchAgent(ctx context.Context, orgID, userID, conversationID model.ID, agentID *model.ID) error {
	if _, err := s.Convs.GetOwned(ctx, conversationID, userID); err != nil {
		return err
	}
	if agentID != nil && *agentID != 0 {
		if err := s.mustPublishedAgent(ctx, orgID, *agentID); err != nil {
			return err
		}
	}
	return s.Convs.UpdateAgentID(ctx, conversationID, normalizeID(agentID))
}

// mustPublishedAgent 校验智能体存在且已发布
func (s *ConversationService) mustPublishedAgent(ctx context.Context, orgID, agentID model.ID) error {
	a, err := s.Agents.GetByID(ctx, agentID, orgID)
	if err != nil {
		return repository.ErrAgentNotFound
	}
	if a.Status != model.AgentPublished {
		return errs.BadRequest("智能体未发布，不可选用")
	}
	return nil
}

// Delete 软删会话（回收站语义）：只标记 deleted_at，消息原样保留，
// 恢复即完整可用；"彻底删除"（物理清消息+会话行）是独立流程，后续随回收站功能实现。
func (s *ConversationService) Delete(ctx context.Context, userID model.ID, id model.ID) error {
	_, err := s.Convs.GetOwned(ctx, id, userID)
	if err != nil {
		return err
	}
	return s.Convs.Delete(ctx, id)
}

// Messages 消息列表（内部校验归属）
func (s *ConversationService) Messages(ctx context.Context, userID model.ID, conversationID model.ID) ([]model.Message, error) {
	if _, err := s.Convs.GetOwned(ctx, conversationID, userID); err != nil {
		return nil, err
	}
	return s.Msgs.ListByConversation(ctx, conversationID)
}

// touchProject 项目内会话活动后刷新项目活跃时间
func (s *ConversationService) touchProject(ctx context.Context, projectID model.ID) {
	if projectID == 0 {
		return
	}
	_ = s.Projects.Touch(ctx, projectID, time.Now())
}

// touch 刷新会话更新时间（侧边栏排序用）
func (s *ConversationService) touch(ctx context.Context, conversationID model.ID) error {
	return s.Convs.Touch(ctx, conversationID, time.Now())
}
