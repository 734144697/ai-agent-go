package repository

import (
	"context"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/model"
)

// MessageRepo 消息表仓储
type MessageRepo struct{ db *gorm.DB }

func NewMessageRepo(db *gorm.DB) *MessageRepo { return &MessageRepo{db: db} }

func (r *MessageRepo) Append(ctx context.Context, msg *model.Message) error {
	return dbFrom(ctx, r.db).Create(msg).Error
}

func (r *MessageRepo) ListByConversation(ctx context.Context, conversationID model.ID) ([]model.Message, error) {
	var list []model.Message
	err := dbFrom(ctx, r.db).Where("conversation_id = ?", conversationID).
		Order("created_at ASC").Find(&list).Error
	return list, err
}

func (r *MessageRepo) DeleteByConversation(ctx context.Context, conversationID model.ID) error {
	return dbFrom(ctx, r.db).Where("conversation_id = ?", conversationID).
		Delete(&model.Message{}).Error
}

// AttachFiles 建立消息-附件关联（message_files；调用方保证文件归属校验已完成）
func (r *MessageRepo) AttachFiles(ctx context.Context, rows []model.MessageFile) error {
	if len(rows) == 0 {
		return nil
	}
	return dbFrom(ctx, r.db).Create(&rows).Error
}

// ListFilesByMessages 批量取若干消息的附件（files 未软删的行），
// 按消息 ID 分组返回；无附件的消息不在 map 中。
func (r *MessageRepo) ListFilesByMessages(ctx context.Context, messageIDs []model.ID) (map[model.ID][]model.MessageFileView, error) {
	out := make(map[model.ID][]model.MessageFileView)
	if len(messageIDs) == 0 {
		return out, nil
	}
	var rows []model.MessageFileView
	err := dbFrom(ctx, r.db).
		Table("message_files AS mf").
		Joins("JOIN files f ON f.id = mf.file_id AND f.deleted_at IS NULL").
		Where("mf.message_id IN ?", messageIDs).
		Order("mf.created_at ASC").
		Select("mf.message_id AS message_id, mf.file_id AS file_id, mf.file_name AS name, mf.file_size AS size, f.mime AS mime").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.MessageID] = append(out[row.MessageID], row)
	}
	return out, nil
}
