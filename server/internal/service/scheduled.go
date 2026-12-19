package service

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/queue"
	"ai-agent-go/server/internal/repository"
)

/*
 * 定时任务服务：CRUD + cron 校验/预览 + 到期认领 + 触发执行。
 *
 * 执行模型：每次执行（cron 到期/手动试运行）= 一个全新隐藏会话
 * （kind=scheduled，内含任务 prompt 一条 user 消息）+ tasks 表一行
 * （type=scheduled）+ scheduled_task_runs 一行；入 chat 队列后由
 * worker 的 ProcessChat 主链路执行（ChatPayload.ScheduledRunID 标记）。
 * 全新会话天然不带历史聊天记录——这是需求的核心约束。
 */

// 定时任务约束（防误配/防滥用）
const (
	schedMaxActive       = 20              // 每用户活跃任务上限
	schedMinInterval     = 5 * time.Minute // 最小执行间隔（防每分钟刷屏）
	schedMaxNameLen      = 128
	schedMaxPromptLen    = 8000
	schedDefaultTimezone = "Asia/Shanghai"
	schedPreviewCount    = 3 // 预览未来执行次数（确认用）
)

// cronParser 标准 5 字段（分 时 日 月 周），分钟粒度
var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

type ScheduledService struct {
	Tasks  repository.ScheduledTaskRepository
	Runs   repository.ScheduledTaskRunRepository
	Convs  repository.ConversationRepository
	Msgs   repository.MessageRepository
	TasksQ repository.TaskRepository
	Agents repository.AgentRepository
	Tx     repository.TxRunner
	Queue  *queue.Client // 执行任务入队（api 试运行与 worker 调度共用）
}

// SchedReq 创建/更新入参（web 端点与聊天工具共用校验路径）
type SchedReq struct {
	Name     string `json:"name"`
	Prompt   string `json:"prompt"`
	CronExpr string `json:"cronExpr"`
	Timezone string `json:"timezone"`
	// AgentID 执行 agent：创建时 nil/""=助理；更新时 nil=保持不变、""=改为助理、
	// 其他=指定 agent ID（web 表单显式传，聊天侧管理他人任务传 nil 不动绑定）
	AgentID *string `json:"agentId"`
	Notify  *bool   `json:"notify"` // 指针：更新时 nil=不改动
}

// CronPreview cron 预览（表单/聊天确认共用）
type CronPreview struct {
	Desc     string   `json:"desc"`     // 中文描述
	NextRuns []string `json:"nextRuns"` // 未来 3 次执行时间（任务时区）
}

// ParseSchedTimezone 解析时区（空=默认 Asia/Shanghai）
func ParseSchedTimezone(tz string) (*time.Location, error) {
	if tz == "" {
		tz = schedDefaultTimezone
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, errs.BadRequest("时区不正确：" + tz)
	}
	return loc, nil
}

// validateSchedule 校验 cron + 时区 + 间隔约束，返回调度器与下次执行时间
func validateSchedule(cronExpr, tz string) (cron.Schedule, *time.Location, time.Time, error) {
	cronExpr = strings.TrimSpace(cronExpr)
	if cronExpr == "" {
		return nil, nil, time.Time{}, errs.BadRequest("请填写执行周期（cron 表达式）")
	}
	sc, err := cronParser.Parse(cronExpr)
	if err != nil {
		return nil, nil, time.Time{}, errs.BadRequest("cron 表达式不合法：" + err.Error())
	}
	loc, err := ParseSchedTimezone(tz)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	now := time.Now().In(loc)
	next := sc.Next(now)
	if next.IsZero() {
		return nil, nil, time.Time{}, errs.BadRequest("该周期永远不会触发，请检查表达式")
	}
	// 间隔约束：预览两次，间隔过密拒绝（防 * * * * * 之类误配刷屏）
	next2 := sc.Next(next)
	if !next2.IsZero() && next2.Sub(next) < schedMinInterval {
		return nil, nil, time.Time{}, errs.BadRequest(
			fmt.Sprintf("执行间隔过密（最小 %s），请拉大周期", schedMinInterval))
	}
	return sc, loc, next, nil
}

// PreviewCron 预览：中文描述 + 未来 N 次执行时间（表单实时预览/聊天确认共用）
func (s *ScheduledService) PreviewCron(cronExpr, tz string) (*CronPreview, error) {
	sc, loc, next, err := validateSchedule(cronExpr, tz)
	if err != nil {
		return nil, err
	}
	p := &CronPreview{Desc: DescribeCron(strings.TrimSpace(cronExpr))}
	for i := 0; i < schedPreviewCount && !next.IsZero(); i++ {
		p.NextRuns = append(p.NextRuns,
			next.In(loc).Format("2006-01-02 15:04")+" "+weekdayCN(next.In(loc).Weekday()))
		next = sc.Next(next)
	}
	return p, nil
}

// weekdayCN 星期几（中文）
func weekdayCN(w time.Weekday) string {
	names := []string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
	return names[int(w)]
}

// Create 创建定时任务（via: chat/web）
func (s *ScheduledService) Create(ctx context.Context, orgID, userID model.ID, req SchedReq, via string) (*model.ScheduledTask, *CronPreview, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > schedMaxNameLen {
		return nil, nil, errs.BadRequest(fmt.Sprintf("任务名必填且不超过 %d 字", schedMaxNameLen))
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return nil, nil, errs.BadRequest("执行内容不能为空")
	}
	if len(prompt) > schedMaxPromptLen {
		return nil, nil, errs.BadRequest(fmt.Sprintf("执行内容过长（上限 %d 字）", schedMaxPromptLen))
	}
	_, _, next, err := validateSchedule(req.CronExpr, req.Timezone)
	if err != nil {
		return nil, nil, err
	}
	if n, err := s.Tasks.CountActive(ctx, userID); err == nil && n >= schedMaxActive {
		return nil, nil, errs.BadRequest(fmt.Sprintf("活跃定时任务已达上限（%d 个）", schedMaxActive))
	}

	agentIDStr := ""
	if req.AgentID != nil {
		agentIDStr = *req.AgentID
	}
	agentID, err := s.resolveAgentID(ctx, orgID, userID, agentIDStr)
	if err != nil {
		return nil, nil, err
	}
	notify := true
	if req.Notify != nil {
		notify = *req.Notify
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = schedDefaultTimezone
	}

	t := &model.ScheduledTask{
		OrgID: orgID, UserID: userID, AgentID: agentID,
		Name: name, Prompt: prompt,
		CronExpr: strings.TrimSpace(req.CronExpr), Timezone: tz,
		Status: model.SchedActive, Notify: notify, CreatedVia: via,
		NextRunAt: &next,
	}
	if err := s.Tasks.Create(ctx, t); err != nil {
		return nil, nil, err
	}
	preview, _ := s.PreviewCron(t.CronExpr, t.Timezone)
	return t, preview, nil
}

// Update 编辑任务（cron 变化时重算 next_run_at）
func (s *ScheduledService) Update(ctx context.Context, orgID, userID, taskID model.ID, req SchedReq) (*model.ScheduledTask, error) {
	t, err := s.Tasks.GetOwned(ctx, taskID, userID)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > schedMaxNameLen {
		return nil, errs.BadRequest(fmt.Sprintf("任务名必填且不超过 %d 字", schedMaxNameLen))
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" || len(prompt) > schedMaxPromptLen {
		return nil, errs.BadRequest("执行内容不能为空且不超过 8000 字")
	}
	_, _, next, err := validateSchedule(req.CronExpr, req.Timezone)
	if err != nil {
		return nil, err
	}
	// agent 绑定：req.AgentID=nil 保持原绑定（聊天侧管理不动绑定）；
	// 非 nil 则重新解析（""=助理，web 表单显式切换）
	agentID := t.AgentID
	if req.AgentID != nil {
		id, err := s.resolveAgentID(ctx, orgID, userID, *req.AgentID)
		if err != nil {
			return nil, err
		}
		agentID = id
	}
	tz := strings.TrimSpace(req.Timezone)
	if tz == "" {
		tz = schedDefaultTimezone
	}
	t.Name, t.Prompt = name, prompt
	t.CronExpr, t.Timezone = strings.TrimSpace(req.CronExpr), tz
	t.AgentID = agentID
	if req.Notify != nil {
		t.Notify = *req.Notify
	}
	t.NextRunAt = &next
	if err := s.Tasks.Update(ctx, t); err != nil {
		return nil, err
	}
	return t, nil
}

// SetStatus 启停（resume 重算下次执行时间）
func (s *ScheduledService) SetStatus(ctx context.Context, userID, taskID model.ID, status string) (*model.ScheduledTask, error) {
	t, err := s.Tasks.GetOwned(ctx, taskID, userID)
	if err != nil {
		return nil, err
	}
	switch status {
	case model.SchedActive:
		_, _, next, err := validateSchedule(t.CronExpr, t.Timezone)
		if err != nil {
			return nil, err
		}
		if err := s.Tasks.SetStatus(ctx, t.ID, model.SchedActive, &next); err != nil {
			return nil, err
		}
	case model.SchedPaused:
		if err := s.Tasks.SetStatus(ctx, t.ID, model.SchedPaused, nil); err != nil {
			return nil, err
		}
	default:
		return nil, errs.BadRequest("状态只支持 active/paused")
	}
	t.Status = status
	return t, nil
}

// Delete 删除任务（连执行记录一起删）
func (s *ScheduledService) Delete(ctx context.Context, userID, taskID model.ID) error {
	if _, err := s.Tasks.GetOwned(ctx, taskID, userID); err != nil {
		return err
	}
	if err := s.Runs.DeleteByTask(ctx, taskID); err != nil {
		return err
	}
	return s.Tasks.Delete(ctx, taskID)
}

// List 用户的全部任务（前端管理页）
func (s *ScheduledService) List(ctx context.Context, userID model.ID) ([]model.ScheduledTask, error) {
	return s.Tasks.ListByUser(ctx, userID)
}

// GetRun 执行记录详情
func (s *ScheduledService) GetRun(ctx context.Context, userID, runID model.ID) (*model.ScheduledTaskRun, error) {
	run, err := s.Runs.GetByID(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run.UserID != userID {
		return nil, errs.Forbidden("不能查看他人的执行记录")
	}
	return run, nil
}

// ListRuns 执行记录分页（taskID=0 全部）
func (s *ScheduledService) ListRuns(ctx context.Context, userID, taskID model.ID, page, pageSize int) ([]model.ScheduledTaskRun, int64, error) {
	if page < 1 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}
	return s.Runs.ListByUser(ctx, repository.RunFilter{
		UserID: userID, TaskID: taskID,
		Limit: pageSize, Offset: (page - 1) * pageSize,
	})
}

// ClaimDue 认领到期任务（调度循环调用）：乐观锁前移 next_run_at，成功者触发执行
func (s *ScheduledService) ClaimDue(ctx context.Context, now time.Time) []model.ScheduledTask {
	due, err := s.Tasks.ListDue(ctx, now)
	if err != nil {
		return nil
	}
	var claimed []model.ScheduledTask
	for _, t := range due {
		sc, loc, _, err := validateSchedule(t.CronExpr, t.Timezone)
		if err != nil {
			continue // 历史数据坏行：跳过（下次仍到期会重试跳过，不阻塞他人）
		}
		newNext := sc.Next(now.In(loc))
		if newNext.IsZero() {
			continue
		}
		ok, err := s.Tasks.Claim(ctx, t.ID, *t.NextRunAt, newNext)
		if err != nil || !ok {
			continue // 已被并发认领（或行已变化）
		}
		t.NextRunAt = &newNext
		claimed = append(claimed, t)
	}
	return claimed
}

// TriggerRun 触发一次执行（调度到期/手动试运行共用）：
// Tx 建隐藏会话（全新上下文）+ user 消息（prompt）+ tasks 行 + runs 行。
// 返回 runID 与 chatTaskID，由调用方入队（queue.EnqueueChat）。
func (s *ScheduledService) TriggerRun(ctx context.Context, t *model.ScheduledTask, trigger string) (runID, chatTaskID model.ID, err error) {
	agentID := t.AgentID
	if agentID == nil {
		agentID, err = s.resolveAgentID(ctx, t.OrgID, t.UserID, "")
		if err != nil {
			return 0, 0, err
		}
	}
	now := time.Now()
	conv := &model.Conversation{
		OrgID: t.OrgID, UserID: t.UserID,
		AgentID: agentID, Kind: model.ConvKindScheduled,
		Title:          fmt.Sprintf("【%s】%s", t.Name, now.Format("01-02 15:04")),
		TitleGenerated: true, // 固定标题，不走 AI 命名
	}
	task := &model.Task{
		OrgID: t.OrgID, UserID: t.UserID,
		ConversationID: nil, Type: model.TaskTypeSched, Status: model.TaskQueued,
	}
	run := &model.ScheduledTaskRun{
		TaskID: t.ID, OrgID: t.OrgID, UserID: t.UserID,
		Trigger: trigger, Status: model.SchedRunRunning, StartedAt: now,
	}
	err = s.Tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.Convs.Create(ctx, conv); err != nil {
			return err
		}
		msg := &model.Message{
			OrgID: t.OrgID, ConversationID: conv.ID,
			Role: model.RoleUser, Content: t.Prompt,
		}
		if err := s.Msgs.Append(ctx, msg); err != nil {
			return err
		}
		task.ConversationID = &conv.ID
		if err := s.TasksQ.Create(ctx, task); err != nil {
			return err
		}
		run.ConversationID = &conv.ID
		return s.Runs.Create(ctx, run)
	})
	if err != nil {
		return 0, 0, err
	}
	return run.ID, task.ID, nil
}

// FinishRun 执行收尾（worker 调用）：更新 run 行 + task 最近结果（耗时按 StartedAt 计算）
func (s *ScheduledService) FinishRun(ctx context.Context, taskID, runID model.ID, status, output, errStr string) {
	run, err := s.Runs.GetByID(ctx, runID)
	if err != nil {
		return
	}
	dur := int(time.Since(run.StartedAt).Milliseconds())
	_ = s.Runs.Finish(ctx, runID, status, output, errStr, dur, time.Now())
	_ = s.Tasks.FinishRun(ctx, taskID, status, errStr)
}

// LoadRunTask 取执行记录与其任务（worker 收尾：更新记录 + 读推送配置）
func (s *ScheduledService) LoadRunTask(ctx context.Context, runID model.ID) (*model.ScheduledTaskRun, *model.ScheduledTask, error) {
	run, err := s.Runs.GetByID(ctx, runID)
	if err != nil {
		return nil, nil, err
	}
	st, err := s.Tasks.GetOwned(ctx, run.TaskID, run.UserID)
	if err != nil {
		return nil, nil, err
	}
	return run, st, nil
}

// TriggerAndDispatch 触发一次执行并入队（调度到期/手动试运行共用入口）。
// runID/chatTaskID 落库后再入队；入队失败直接把 run 置 failed（下个周期自然重试 cron 类）。
func (s *ScheduledService) TriggerAndDispatch(ctx context.Context, t *model.ScheduledTask, trigger string) (runID, chatTaskID model.ID, err error) {
	runID, chatTaskID, err = s.TriggerRun(ctx, t, trigger)
	if err != nil {
		return 0, 0, err
	}
	if err := s.Queue.EnqueueChat(ctx, queue.ChatPayload{
		TaskID:         chatTaskID,
		RequestID:      fmt.Sprintf("sched-%d", runID), // worker 日志关联
		ScheduledRunID: runID,
	}); err != nil {
		s.FinishRun(ctx, t.ID, runID, model.SchedRunFailed, "", "入队失败: "+err.Error())
		return runID, chatTaskID, err
	}
	return runID, chatTaskID, nil
}

// resolveAgentID 解析执行 agent：nil/""=该用户的 personal agent（助理）；
// 更新语义里 nil 由调用方先行处理（保持原值），此处只收到明确的字符串。
func (s *ScheduledService) resolveAgentID(ctx context.Context, orgID, userID model.ID, agentIDStr string) (*model.ID, error) {
	if agentIDStr == "" {
		a, err := s.Agents.GetPersonalByOwner(ctx, orgID, userID)
		if err != nil || a == nil {
			return nil, errs.BadRequest("助理尚未初始化，先在网页端打开一次助理会话")
		}
		return &a.ID, nil
	}
	id, err := strconv.ParseInt(agentIDStr, 10, 64)
	if err != nil || id <= 0 {
		return nil, errs.BadRequest("agentId 不正确")
	}
	a, err := s.Agents.GetByID(ctx, id, orgID)
	if err != nil || a == nil {
		return nil, errs.BadRequest("数字员工不存在或不可用")
	}
	if a.Personal && a.OwnerUserID != userID {
		return nil, errs.Forbidden("不能使用他人的助理")
	}
	return &a.ID, nil
}
