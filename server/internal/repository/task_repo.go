package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/model"
)

// TaskRepo 异步任务表仓储
type TaskRepo struct{ db *gorm.DB }

func NewTaskRepo(db *gorm.DB) *TaskRepo { return &TaskRepo{db: db} }

// Create 写入任务；会话已有未完成任务时（唯一索引冲突）返回 ErrActiveTaskExists
func (r *TaskRepo) Create(ctx context.Context, task *model.Task) error {
	err := dbFrom(ctx, r.db).Create(task).Error
	if err != nil && isUniqueViolation(err) {
		return ErrActiveTaskExists
	}
	return err
}

func (r *TaskRepo) GetByID(ctx context.Context, id model.ID) (*model.Task, error) {
	var t model.Task
	err := dbFrom(ctx, r.db).First(&t, "id = ?", id).Error
	if err != nil {
		return nil, translateNotFound(err, ErrConversationNotFound)
	}
	return &t, nil
}

// TryMarkRunning queued → running（带状态条件）；返回 false 说明任务已被处理过
func (r *TaskRepo) TryMarkRunning(ctx context.Context, id model.ID) (bool, error) {
	res := dbFrom(ctx, r.db).Model(&model.Task{}).
		Where("id = ? AND status = ?", id, model.TaskQueued).
		Update("status", model.TaskRunning)
	return res.RowsAffected > 0, res.Error
}

// UpdateStatus 更新任务状态；进入终态（done/failed/cancelled）时一并回填 finished_at
func (r *TaskRepo) UpdateStatus(ctx context.Context, id model.ID, status, errMsg string) error {
	updates := map[string]any{"status": status, "error": errMsg}
	if status == model.TaskDone || status == model.TaskFailed || status == model.TaskCancelled {
		updates["finished_at"] = time.Now()
	}
	return dbFrom(ctx, r.db).Model(&model.Task{}).
		Where("id = ?", id).
		Updates(updates).Error
}

// GetActiveChatByConversation 查会话进行中的 chat 任务（同会话互斥索引保证至多一条；
// 无进行中任务返回 nil，nil task——前端刷新恢复时据此判断是否需要重新附着流）
func (r *TaskRepo) GetActiveChatByConversation(ctx context.Context, conversationID model.ID) (*model.Task, error) {
	var t model.Task
	err := dbFrom(ctx, r.db).
		Where("conversation_id = ? AND type = ? AND status IN ?",
			conversationID, model.TaskTypeChat, []string{model.TaskQueued, model.TaskRunning}).
		First(&t).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// UpdateProgress 更新进度百分比（doc_parse 等长任务；不影响状态）
func (r *TaskRepo) UpdateProgress(ctx context.Context, id model.ID, progress int) error {
	if progress < 0 {
		progress = 0
	}
	if progress > 100 {
		progress = 100
	}
	return dbFrom(ctx, r.db).Model(&model.Task{}).Where("id = ?", id).
		Update("progress", progress).Error
}
