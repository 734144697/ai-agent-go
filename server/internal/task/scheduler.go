package task

import (
	"context"
	"log/slog"
	"time"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/safe"
	"ai-agent-go/server/internal/service"
)

/*
 * Scheduler：定时任务调度循环（worker 进程内单例）。
 *
 * 每 30s 扫一次到期任务（scheduled_tasks.status=active 且 next_run_at<=now），
 * 乐观锁认领（next_run_at 前移，防重复触发）后为每次执行建一个全新隐藏会话
 * + tasks 行 + 执行记录行，入 chat 队列（ScheduledRunID 标记），由
 * ProcessChat 主链路执行——全新会话即全新上下文（不带历史聊天记录）。
 *
 * 注意：单 worker 进程假设（与 asynq 消费一致）；多 worker 部署时
 * 认领的乐观锁仍保证不重复触发，但扫描会有冗余，可接受。
 */

// Scheduler 定时任务调度器
type Scheduler struct {
	Sched    *service.ScheduledService
	log      *slog.Logger
	interval time.Duration
}

// NewScheduler 构造（interval<=0 时取默认 30s）
func NewScheduler(sched *service.ScheduledService, log *slog.Logger, interval time.Duration) *Scheduler {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return &Scheduler{Sched: sched, log: log, interval: interval}
}

// Start 启动调度循环（worker main 调用，随 ctx 退出）
func (s *Scheduler) Start(ctx context.Context) {
	safe.Go(s.log, "task.scheduler", func() {
		s.tick(ctx) // 启动即扫一次（worker 重启后补错过的到期任务）
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.tick(ctx)
			}
		}
	})
}

// tick 一轮扫描：认领到期 → 触发执行 → 入队
func (s *Scheduler) tick(ctx context.Context) {
	claimed := s.Sched.ClaimDue(ctx, time.Now())
	for _, t := range claimed {
		s.launch(ctx, &t)
	}
}

// launch 单个任务触发执行（失败仅记日志：next_run_at 已前移，下个周期自然继续）
func (s *Scheduler) launch(ctx context.Context, t *model.ScheduledTask) {
	runID, _, err := s.Sched.TriggerAndDispatch(ctx, t, model.SchedTriggerCron)
	if err != nil {
		s.log.Warn("定时任务触发失败", "taskId", t.ID, "name", t.Name, "err", err)
		return
	}
	s.log.Info("定时任务已触发", "taskId", t.ID, "name", t.Name, "runId", runID)
}
