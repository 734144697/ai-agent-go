package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/model"
)

/*
 * ScheduledTaskRepo / ScheduledTaskRunRepo 定时任务与执行记录仓储。
 */

type ScheduledTaskRepo struct{ db *gorm.DB }

func NewScheduledTaskRepo(db *gorm.DB) *ScheduledTaskRepo {
	return &ScheduledTaskRepo{db: db}
}

// GetOwned 取本人的定时任务；不存在或非本人返回 ErrNotFound
func (r *ScheduledTaskRepo) GetOwned(ctx context.Context, id, userID model.ID) (*model.ScheduledTask, error) {
	var t model.ScheduledTask
	err := dbFrom(ctx, r.db).Where("id = ? AND user_id = ?", id, userID).First(&t).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrScheduledNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ListByUser 用户的全部定时任务（每用户至多几十条，不分页）
func (r *ScheduledTaskRepo) ListByUser(ctx context.Context, userID model.ID) ([]model.ScheduledTask, error) {
	var list []model.ScheduledTask
	err := dbFrom(ctx, r.db).Where("user_id = ?", userID).
		Order("created_at DESC").Find(&list).Error
	return list, err
}

func (r *ScheduledTaskRepo) Create(ctx context.Context, t *model.ScheduledTask) error {
	return dbFrom(ctx, r.db).Create(t).Error
}

func (r *ScheduledTaskRepo) Update(ctx context.Context, t *model.ScheduledTask) error {
	return dbFrom(ctx, r.db).Model(&model.ScheduledTask{}).
		Where("id = ?", t.ID).
		Updates(map[string]any{
			"name": t.Name, "prompt": t.Prompt, "cron_expr": t.CronExpr,
			"timezone": t.Timezone, "notify": t.Notify, "next_run_at": t.NextRunAt,
		}).Error
}

// SetStatus 状态切换（active/paused）；resume 时可选重算下次执行时间
func (r *ScheduledTaskRepo) SetStatus(ctx context.Context, id model.ID, status string, nextRunAt *time.Time) error {
	updates := map[string]any{"status": status}
	if nextRunAt != nil {
		updates["next_run_at"] = *nextRunAt
	}
	return dbFrom(ctx, r.db).Model(&model.ScheduledTask{}).
		Where("id = ?", id).Updates(updates).Error
}

func (r *ScheduledTaskRepo) Delete(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Where("id = ?", id).Delete(&model.ScheduledTask{}).Error
}

// CountActive 用户活跃任务数（上限校验用）
func (r *ScheduledTaskRepo) CountActive(ctx context.Context, userID model.ID) (int64, error) {
	var n int64
	err := dbFrom(ctx, r.db).Model(&model.ScheduledTask{}).
		Where("user_id = ? AND status = ?", userID, model.SchedActive).
		Count(&n).Error
	return n, err
}

// ListDue 取到期任务（调度扫描入口；status=active 且 next_run_at 已过）
func (r *ScheduledTaskRepo) ListDue(ctx context.Context, now time.Time) ([]model.ScheduledTask, error) {
	var list []model.ScheduledTask
	err := dbFrom(ctx, r.db).
		Where("status = ? AND next_run_at IS NOT NULL AND next_run_at <= ?", model.SchedActive, now).
		Order("next_run_at ASC").Limit(100).Find(&list).Error
	return list, err
}

// Claim 乐观锁认领：next_run_at 前移到新值，仅当当前值仍等于旧值（防重复触发）。
// 返回是否认领成功。
func (r *ScheduledTaskRepo) Claim(ctx context.Context, id model.ID, oldNext, newNext time.Time) (bool, error) {
	res := dbFrom(ctx, r.db).Model(&model.ScheduledTask{}).
		Where("id = ? AND next_run_at = ? AND status = ?", id, oldNext, model.SchedActive).
		Updates(map[string]any{
			"next_run_at": newNext,
			"last_run_at": oldNext,
			"last_status": model.SchedRunRunning,
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// FinishRun 更新任务最近执行结果（执行收尾）
func (r *ScheduledTaskRepo) FinishRun(ctx context.Context, id model.ID, status, errMsg string) error {
	return dbFrom(ctx, r.db).Model(&model.ScheduledTask{}).
		Where("id = ?", id).
		Updates(map[string]any{"last_status": status, "last_error": errMsg}).Error
}

// ---- 执行记录 ----

type ScheduledTaskRunRepo struct{ db *gorm.DB }

func NewScheduledTaskRunRepo(db *gorm.DB) *ScheduledTaskRunRepo {
	return &ScheduledTaskRunRepo{db: db}
}

func (r *ScheduledTaskRunRepo) Create(ctx context.Context, run *model.ScheduledTaskRun) error {
	return dbFrom(ctx, r.db).Create(run).Error
}

func (r *ScheduledTaskRunRepo) GetByID(ctx context.Context, id model.ID) (*model.ScheduledTaskRun, error) {
	var run model.ScheduledTaskRun
	err := dbFrom(ctx, r.db).Where("id = ?", id).First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrScheduledNotFound
	}
	if err != nil {
		return nil, err
	}
	return &run, nil
}

// Finish 执行收尾：状态/输出/错误/耗时/结束时间
func (r *ScheduledTaskRunRepo) Finish(ctx context.Context, id model.ID, status, output, errStr string, durationMs int, finishedAt time.Time) error {
	return dbFrom(ctx, r.db).Model(&model.ScheduledTaskRun{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"status": status, "output": output, "error": errStr,
			"duration_ms": durationMs, "finished_at": finishedAt,
		}).Error
}

// RunFilter 记录列表查询条件
type RunFilter struct {
	UserID model.ID
	TaskID model.ID // 0=全部任务
	Limit  int
	Offset int
}

// ListByUser 用户的执行记录（新→旧，分页）；taskID 非 0 时只看该任务
func (r *ScheduledTaskRunRepo) ListByUser(ctx context.Context, f RunFilter) ([]model.ScheduledTaskRun, int64, error) {
	q := dbFrom(ctx, r.db).Model(&model.ScheduledTaskRun{}).Where("user_id = ?", f.UserID)
	if f.TaskID != 0 {
		q = q.Where("task_id = ?", f.TaskID)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if f.Limit <= 0 || f.Limit > 100 {
		f.Limit = 20
	}
	var list []model.ScheduledTaskRun
	err := q.Order("created_at DESC").Limit(f.Limit).Offset(f.Offset).Find(&list).Error
	return list, total, err
}

// DeleteByTask 删除任务时连执行记录一起删（派生流水，任务删除即失义）
func (r *ScheduledTaskRunRepo) DeleteByTask(ctx context.Context, taskID model.ID) error {
	return dbFrom(ctx, r.db).Where("task_id = ?", taskID).
		Delete(&model.ScheduledTaskRun{}).Error
}
