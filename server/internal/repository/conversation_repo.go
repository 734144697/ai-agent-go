package repository

import (
	"context"
	"time"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/model"
)

// ConversationRepo 会话表仓储
type ConversationRepo struct{ db *gorm.DB }

func NewConversationRepo(db *gorm.DB) *ConversationRepo {
	return &ConversationRepo{db: db}
}

func (r *ConversationRepo) Create(ctx context.Context, conv *model.Conversation) error {
	return dbFrom(ctx, r.db).Create(conv).Error
}

func (r *ConversationRepo) ListByUser(ctx context.Context, userID model.ID) ([]model.Conversation, error) {
	var list []model.Conversation
	err := dbFrom(ctx, r.db).Where("user_id = ?", userID).
		Where("kind = ?", model.ConvKindNormal). // 助理会话是固定入口，不进普通列表
		Order("updated_at DESC").Find(&list).Error
	return list, err
}

// ListByUserProject 按项目过滤的会话列表：
//   - projectID=nil：全部（含项目内+快速会话）
//   - projectID 指向 0：仅快速会话（未分组）——service 用哨兵 0 表达"未分组"
//   - 其他值：该项目下的会话
func (r *ConversationRepo) ListByUserProject(ctx context.Context, userID model.ID, projectID *model.ID) ([]model.Conversation, error) {
	db := dbFrom(ctx, r.db).Where("user_id = ?", userID).
		Where("kind = ?", model.ConvKindNormal) // 助理会话不进普通列表
	if projectID != nil {
		if *projectID == 0 {
			db = db.Where("project_id IS NULL")
		} else {
			db = db.Where("project_id = ?", *projectID)
		}
	}
	var list []model.Conversation
	err := db.Order("pinned DESC, last_message_at DESC NULLS LAST, updated_at DESC").Find(&list).Error
	return list, err
}

func (r *ConversationRepo) GetOwned(ctx context.Context, id, userID model.ID) (*model.Conversation, error) {
	var conv model.Conversation
	err := dbFrom(ctx, r.db).Where("id = ? AND user_id = ?", id, userID).First(&conv).Error
	if err != nil {
		return nil, translateNotFound(err, ErrConversationNotFound)
	}
	return &conv, nil
}

// Delete 软删（model 带 gorm.DeletedAt，此处 Update deleted_at）；消息保留
func (r *ConversationRepo) Delete(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Delete(&model.Conversation{}, "id = ?", id).Error
}

func (r *ConversationRepo) Touch(ctx context.Context, id model.ID, at time.Time) error {
	return dbFrom(ctx, r.db).Model(&model.Conversation{}).Where("id = ?", id).
		Update("updated_at", at).Error
}

// SaveSummary 持久化历史压缩结果（summarization 中间件 Finalize 回调调用）
func (r *ConversationRepo) SaveSummary(ctx context.Context, id model.ID, summary string, summaryUptoID model.ID) error {
	return dbFrom(ctx, r.db).Model(&model.Conversation{}).Where("id = ?", id).
		Updates(map[string]any{"summary": summary, "summary_upto_id": summaryUptoID}).Error
}

// GetAssistantByUser 取该用户的助理会话；无则返回 nil（懒创建由 service 决定）
func (r *ConversationRepo) GetAssistantByUser(ctx context.Context, userID model.ID) (*model.Conversation, error) {
	var c model.Conversation
	err := dbFrom(ctx, r.db).
		Where("user_id = ? AND kind = ?", userID, model.ConvKindAssistant).
		First(&c).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &c, nil
}

// UpdateTitle 更新会话标题并标记已生成（AI 自动命名写入；title_generated 防止重复命名，
// 落库失败时保持 false，下轮对话会再试一次）
func (r *ConversationRepo) UpdateTitle(ctx context.Context, id model.ID, title string) error {
	return dbFrom(ctx, r.db).Model(&model.Conversation{}).Where("id = ?", id).
		Updates(map[string]any{"title": title, "title_generated": true}).Error
}

// UpdateAgentID 切换会话的智能体（agentID 为 nil=切回默认助手；下一轮消息生效）
func (r *ConversationRepo) UpdateAgentID(ctx context.Context, id model.ID, agentID *model.ID) error {
	return dbFrom(ctx, r.db).Model(&model.Conversation{}).Where("id = ?", id).
		Update("agent_id", agentID).Error
}
