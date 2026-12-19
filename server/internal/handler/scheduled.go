package handler

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/resp"
	"ai-agent-go/server/internal/service"
)

/*
 * 定时任务接口：网页管理端（列表/建/改/删/启停/试运行/执行记录）。
 * 聊天侧创建走 agent 内置工具（create_scheduled_task），两边共用
 * service.ScheduledService 的校验与两步确认预览。
 */

// parseSchedID 路径参数 → ID
func parseSchedID(c *gin.Context) (model.ID, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		resp.Handle(c, errs.BadRequest("ID 不正确"))
		return 0, false
	}
	return id, true
}

// ListScheduledTasks 用户的全部定时任务
func (h *Handler) ListScheduledTasks(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	tasks, err := h.Scheduled.List(c.Request.Context(), userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"items": tasks})
}

// PreviewScheduledCron cron 预览（表单实时校验：中文描述 + 未来 3 次）
func (h *Handler) PreviewScheduledCron(c *gin.Context) {
	var req struct {
		CronExpr string `json:"cronExpr" binding:"required"`
		Timezone string `json:"timezone"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("请填写 cron 表达式"))
		return
	}
	preview, err := h.Scheduled.PreviewCron(req.CronExpr, req.Timezone)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, preview)
}

// CreateScheduledTask 创建（web 来源）
func (h *Handler) CreateScheduledTask(c *gin.Context) {
	orgID, userID, err := currentUserAndOrg(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.SchedReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	task, preview, err := h.Scheduled.Create(c.Request.Context(), orgID, userID, req, model.SchedViaWeb)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"task": task, "preview": preview})
}

// UpdateScheduledTask 编辑
func (h *Handler) UpdateScheduledTask(c *gin.Context) {
	orgID, userID, err := currentUserAndOrg(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	id, ok := parseSchedID(c)
	if !ok {
		return
	}
	var req service.SchedReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	task, err := h.Scheduled.Update(c.Request.Context(), orgID, userID, id, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"task": task})
}

// SetScheduledTaskStatus 启停
func (h *Handler) SetScheduledTaskStatus(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	id, ok := parseSchedID(c)
	if !ok {
		return
	}
	var req struct {
		Status string `json:"status" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("状态缺失"))
		return
	}
	task, err := h.Scheduled.SetStatus(c.Request.Context(), userID, id, req.Status)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"task": task})
}

// DeleteScheduledTask 删除（连执行记录）
func (h *Handler) DeleteScheduledTask(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	id, ok := parseSchedID(c)
	if !ok {
		return
	}
	if err := h.Scheduled.Delete(c.Request.Context(), userID, id); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// RunScheduledTaskNow 立即试运行一次（manual 触发，不影响周期）
func (h *Handler) RunScheduledTaskNow(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	id, ok := parseSchedID(c)
	if !ok {
		return
	}
	task, err := h.Scheduled.Tasks.GetOwned(c.Request.Context(), id, userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	runID, chatTaskID, err := h.Scheduled.TriggerAndDispatch(c.Request.Context(), task, model.SchedTriggerManual)
	if err != nil {
		resp.Handle(c, errs.Internal("任务触发失败："+err.Error()))
		return
	}
	resp.OK(c, gin.H{"runId": model.ID(runID), "taskId": model.ID(chatTaskID)})
}

// ListScheduledRuns 执行记录（?taskId= 过滤，分页）
func (h *Handler) ListScheduledRuns(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var taskID model.ID
	if v := c.Query("taskId"); v != "" {
		taskID, err = strconv.ParseInt(v, 10, 64)
		if err != nil || taskID <= 0 {
			resp.Handle(c, errs.BadRequest("taskId 不正确"))
			return
		}
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "20"))
	items, total, err := h.Scheduled.ListRuns(c.Request.Context(), userID, taskID, page, pageSize)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"items": items, "total": total})
}

// GetScheduledRun 执行记录详情（run + 本轮会话消息含产物，完整回看）。
// 消息形态与聊天历史接口一致（role/content/files），前端复用渲染。
func (h *Handler) GetScheduledRun(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	id, ok := parseSchedID(c)
	if !ok {
		return
	}
	run, err := h.Scheduled.GetRun(c.Request.Context(), userID, id)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	type runMsg struct {
		ID        string                  `json:"id"`
		Role      string                  `json:"role"`
		Content   string                  `json:"content"`
		Files     []model.MessageFileView `json:"files"`
		CreatedAt int64                   `json:"createdAt"`
	}
	msgs := []runMsg{}
	if run.ConversationID != nil {
		list, err := h.Scheduled.Msgs.ListByConversation(c.Request.Context(), *run.ConversationID)
		if err == nil {
			ids := make([]model.ID, 0, len(list))
			for _, m := range list {
				ids = append(ids, m.ID)
			}
			filesByMsg, ferr := h.Scheduled.Msgs.ListFilesByMessages(c.Request.Context(), ids)
			if ferr != nil {
				filesByMsg = map[model.ID][]model.MessageFileView{}
			}
			for _, m := range list {
				files := filesByMsg[m.ID]
				if files == nil {
					files = []model.MessageFileView{}
				}
				msgs = append(msgs, runMsg{ID: strconv.FormatInt(m.ID, 10), Role: m.Role,
					Content: m.Content, Files: files, CreatedAt: m.CreatedAt.UnixMilli()})
			}
		}
	}
	resp.OK(c, gin.H{"run": run, "messages": msgs})
}
