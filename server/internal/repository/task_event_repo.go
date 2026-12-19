package repository

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"ai-agent-go/server/internal/model"
)

/*
 * TaskEventRepo 任务事件日志仓储：worker 写入（先落库再发布）、api 回放（attach）、
 * 终态延迟清理 + 残留兜底清扫。
 */

// TaskEventRepo 任务事件表仓储
type TaskEventRepo struct{ db *gorm.DB }

func NewTaskEventRepo(db *gorm.DB) *TaskEventRepo { return &TaskEventRepo{db: db} }

// Append 批量写入事件。幂等：(task_id, seq) 唯一索引冲突跳过（重试/重放安全）
func (r *TaskEventRepo) Append(ctx context.Context, rows []model.TaskEvent) error {
	if len(rows) == 0 {
		return nil
	}
	return dbFrom(ctx, r.db).Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}

// ListByTask 按任务取全部事件（seq 升序，attach 回放用）
func (r *TaskEventRepo) ListByTask(ctx context.Context, taskID model.ID) ([]model.TaskEvent, error) {
	var rows []model.TaskEvent
	err := dbFrom(ctx, r.db).Where("task_id = ?", taskID).Order("seq ASC").Find(&rows).Error
	return rows, err
}

// DeleteByTask 清理单个任务的全部事件（任务终态后延迟调用，保留回放窗口）
func (r *TaskEventRepo) DeleteByTask(ctx context.Context, taskID model.ID) error {
	return dbFrom(ctx, r.db).Where("task_id = ?", taskID).Delete(&model.TaskEvent{}).Error
}

// DeleteBefore 清理早于 at 的事件行（残留兜底：任务最长 15 分钟 + 清理延迟，
// 定期清掉 1 小时前的行即可，不必反查任务状态）
func (r *TaskEventRepo) DeleteBefore(ctx context.Context, at time.Time) error {
	return dbFrom(ctx, r.db).Where("created_at < ?", at).Delete(&model.TaskEvent{}).Error
}
