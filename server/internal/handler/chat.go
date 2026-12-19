package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/resp"
)

/*
 * 对话流式接口（SSE）——api 在这条链路上只是"中继"：
 *   ① 调 ChatService 准备任务（存用户消息 + 建任务记录）
 *   ② 订阅该任务的 Redis 事件流（先订阅，再入队，避免漏事件）
 *   ③ 入队（worker 开始干活）
 *   ④ worker 发布的事件原样转成 SSE 推给前端，直到 done/error
 *
 * 断线恢复（刷新/切页后"刷新前所见=刷新后所见"）：
 *   GET /chat/attach/:taskId   —— 重新附着：回放事件日志（task_events，按 seq）+ 续传实时
 *   GET /conversations/:id/active-task —— 查会话进行中的任务（前端判断是否需要附着）
 *
 * 事件协议（与前端 utils/sse.js 约定，与 worker 发布格式一致；所有事件带 seq 递增序号）：
 *   data: {"event":"start","taskId":"..."}                     任务已建（取消用）
 *   data: {"event":"thinking","content":"..."}            思考增量
 *   data: {"event":"delta","content":"..."}               正文增量
 *   data: {"event":"tool_start","id","name","arguments"}  模型发起工具调用
 *   data: {"event":"tool_end","name","content"}           工具执行完成
 *   data: {"event":"command","content":"..."}             命令输出增量（终端卡片）
 *   data: {"event":"file","file":{...}}                   AI 产物文件
 *   data: {"event":"error","message":"..."}
 *   data: {"event":"cancelled","conversationId","messageId","content"}  用户取消（部分结果已落库）
 *   data: {"event":"done","conversationId","messageId","content","durationMs","title"}
 *         title：首轮对话 AI 自动命名的会话标题（未命名轮次不带该字段）
 */

type chatReq struct {
	ConversationID int64     `json:"conversationId,string" binding:"required"`
	Content        string    `json:"content" binding:"required"`
	FileIDs        model.IDs `json:"fileIds"` // 附件（files 表 ID，须为本人上传）
}

type cancelReq struct {
	TaskID int64 `json:"taskId,string" binding:"required"`
}

// streamIdleWatchdog SSE 空闲兜底：deepagent 任务可达十几分钟（多轮工具执行），
// 用"事件间空闲超时"而非总时长——只要 worker 还在产出事件（思考/工具/输出）就不掐断。
const streamIdleWatchdog = 3 * time.Minute

func (h *Handler) ChatStream(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req chatReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}

	// SSE 响应头
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)

	// 客户端断开时 request context 自动取消（worker 不受影响，任务照常完成落库）
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()

	// 助理会话的"清空上下文"指令：直接清空并合成 done（不走生成；普通会话不受影响）
	if handled, rerr := h.Assistant.TryReset(ctx, userID, req.ConversationID, req.Content); rerr != nil {
		writeSSE(c, map[string]any{"event": "error", "message": resp.MessageOf(rerr)})
		return
	} else if handled {
		writeSSE(c, map[string]any{
			"event":          "done",
			"conversationId": strconv.FormatInt(req.ConversationID, 10),
			"content":        "已清空当前上下文 ✅",
			"durationMs":     0,
		})
		return
	}

	// ① 准备任务（校验归属、存用户消息+附件、建任务记录）
	taskID, err := h.Chat.PrepareChat(ctx, orgID, userID, req.ConversationID, req.Content, req.FileIDs)
	if err != nil {
		writeSSE(c, map[string]any{"event": "error", "message": resp.MessageOf(err)})
		return
	}

	// start 事件：taskId 先行告知前端（停止生成时调 POST /chat/cancel 用）
	writeSSE(c, map[string]any{"event": "start", "taskId": strconv.FormatInt(taskID, 10)})
	c.Writer.Flush()

	// ② 先订阅任务事件（再入队，保证不漏事件）
	sub, err := h.Events.SubscribeTaskEvents(ctx, taskID)
	if err != nil {
		h.Chat.FailTask(ctx, taskID, "订阅任务事件失败: "+err.Error())
		writeSSE(c, map[string]any{"event": "error", "message": "服务器开小差了，请稍后重试"})
		return
	}
	defer sub.Close()

	// ③ 入队
	if err := h.Chat.DispatchChat(ctx, taskID); err != nil {
		h.Chat.FailTask(ctx, taskID, "任务入队失败: "+err.Error())
		writeSSE(c, map[string]any{"event": "error", "message": "服务器开小差了，请稍后重试"})
		return
	}

	// ④ 中继事件直到 done/error（空闲超时：事件间隔超过阈值才掐断）
	relayTaskEvents(c, ctx, sub.Channel(), 0)
}

// relayTaskEvents 中继任务事件直到终态/客户端断开/空闲超时（ChatStream 与 ChatAttach 共用）。
// maxSeq > 0 时跳过 seq ≤ maxSeq 的事件（attach 回放与实时订阅的衔接处会重复投递，按 seq 去重）。
// 事件通道必须先取好再进 select：select 的 case 表达式每轮都会重新求值，
// 写成 <-sub.Channel() 会在每轮循环里新起一个转发 goroutine 抢消息，事件被随机吞掉。
func relayTaskEvents(c *gin.Context, ctx context.Context, events <-chan string, maxSeq int) {
	watchdog := time.NewTimer(streamIdleWatchdog)
	defer watchdog.Stop()
	for {
		select {
		case <-ctx.Done(): // 客户端断开：任务在 worker 继续执行，结果正常落库
			return
		case <-watchdog.C:
			writeSSE(c, map[string]any{"event": "error", "message": "响应超时，请稍后在历史记录中查看结果"})
			return
		case payload, ok := <-events:
			if !ok {
				writeSSE(c, map[string]any{"event": "error", "message": "连接中断，请在历史记录中查看结果"})
				return
			}
			watchdog.Reset(streamIdleWatchdog)
			if seq := seqOf(payload); seq > 0 && seq <= maxSeq {
				continue // 回放已投递过
			}
			_, _ = fmt.Fprintf(c.Writer, "data: %s\n\n", payload)
			c.Writer.Flush()
			if isTerminalEvent(payload) {
				return
			}
		}
	}
}

// seqOf 从事件 JSON 中取 seq（worker 侧所有事件都带；解析失败返回 0=不去重）
func seqOf(payload string) int {
	var e struct {
		Seq int `json:"seq"`
	}
	if err := json.Unmarshal([]byte(payload), &e); err != nil {
		return 0
	}
	return e.Seq
}

// ActiveChatTask 查询会话当前进行中的任务（前端刷新/切回页面时先调它判断是否需要附着恢复）
func (h *Handler) ActiveChatTask(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var p idParam
	if err := c.ShouldBindUri(&p); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	task, err := h.Chat.GetActiveChat(c.Request.Context(), userID, model.ID(p.ID))
	if err != nil {
		resp.Handle(c, err)
		return
	}
	if task == nil {
		resp.OK(c, nil)
		return
	}
	resp.OK(c, gin.H{"taskId": strconv.FormatInt(int64(task.ID), 10), "status": task.Status})
}

/*
 * ChatAttach 重新附着到进行中的任务（刷新/切页/断线后恢复，GET SSE）：
 *   ① 先订阅实时事件（缓冲，防回放期间漏新事件）
 *   ② 回放事件日志（task_events 按 seq 升序——刷新前已发生的思考/工具/增量全部还原）
 *   ③ 续传实时事件（按 seq 去重，跳过已回放的）
 * 正确性依赖 worker 的不变式"事件先落库再发布"（见 task/chat_events.go）：
 *   - 发布早于订阅 → 已在日志，回放覆盖；
 *   - 订阅与读日志之间发布 → 日志有且订阅也收到，去重；
 *   - 读日志之后发布 → 只有订阅收到。
 * 任务已终态（日志可能已清理）时不订阅，从消息表兜底合成终态事件——任何路径前端都不干等。
 */
func (h *Handler) ChatAttach(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	taskID, err := strconv.ParseInt(c.Param("taskId"), 10, 64)
	if err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	task, err := h.Chat.GetChatTask(c.Request.Context(), userID, model.ID(taskID))
	if err != nil {
		resp.Handle(c, err)
		return
	}

	// SSE 响应头
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()

	// start 事件先行（前端拿 taskId，停止生成用）
	writeSSE(c, map[string]any{"event": "start", "taskId": strconv.FormatInt(taskID, 10)})
	c.Writer.Flush()

	// 任务已终态：日志可能已清理，直接合成终态事件
	if task.Status != model.TaskQueued && task.Status != model.TaskRunning {
		h.writeTerminalSnapshot(c, ctx, task)
		return
	}

	// ① 先订阅（缓冲实时事件），再读日志回放——顺序不能颠倒，否则衔接处会漏事件
	sub, err := h.Events.SubscribeTaskEvents(ctx, taskID)
	if err != nil {
		writeSSE(c, map[string]any{"event": "error", "message": "服务器开小差了，请稍后重试"})
		return
	}
	defer sub.Close()

	// ② 回放：刷新前已发生的全部事件（含终态则到此为止）
	rows, err := h.Chat.ListTaskEvents(ctx, model.ID(taskID))
	if err != nil {
		writeSSE(c, map[string]any{"event": "error", "message": "恢复失败，请稍后重试"})
		return
	}
	maxSeq := 0
	for _, row := range rows {
		payload := string(row.Event)
		if seq := seqOf(payload); seq > maxSeq {
			maxSeq = seq
		}
		_, _ = fmt.Fprintf(c.Writer, "data: %s\n\n", payload)
		c.Writer.Flush()
		if isTerminalEvent(payload) {
			return
		}
	}

	// ③ 续传实时事件（seq 去重；含衔接处可能重复投递的回放尾巴）
	relayTaskEvents(c, ctx, sub.Channel(), maxSeq)
}

// writeTerminalSnapshot 任务已终态（事件日志已清理或落库失败）时，从消息表合成终态事件，
// 保证 attach 的前端不干等：done/cancelled 携带全量正文，failed 携带原因。
func (h *Handler) writeTerminalSnapshot(c *gin.Context, ctx context.Context, task *model.Task) {
	if task.Status == model.TaskFailed {
		msg := "生成失败，请稍后重试"
		if task.Error != "" {
			msg = task.Error
		}
		writeSSE(c, map[string]any{"event": "error", "message": msg})
		return
	}
	ev := map[string]any{
		"event":      "done",
		"durationMs": 0,
	}
	if task.Status == model.TaskCancelled {
		ev["event"] = "cancelled"
	}
	if task.ConversationID != nil {
		ev["conversationId"] = strconv.FormatInt(*task.ConversationID, 10)
		// assistant 消息与任务终态同事务落库（见 worker 收尾），状态终态时消息必已可见
		if m, err := h.Chat.LastAssistant(ctx, *task.ConversationID); err == nil && m != nil {
			ev["messageId"] = strconv.FormatInt(int64(m.ID), 10)
			ev["content"] = m.Content
			ev["durationMs"] = m.DurationMs
		}
	}
	writeSSE(c, ev)
}

// isTerminalEvent 判断是否结束事件（done / error / cancelled 都结束流）
func isTerminalEvent(payload string) bool {
	var e struct {
		Event string `json:"event"`
	}
	if err := json.Unmarshal([]byte(payload), &e); err != nil {
		return false
	}
	return e.Event == "done" || e.Event == "error" || e.Event == "cancelled"
}

// ChatCancel 用户停止生成：发跨进程取消信号（worker 保存部分结果并置 cancelled），
// 等任务进入终态（会话互斥锁释放）后返回，避免停止后立即重发撞 409。
func (h *Handler) ChatCancel(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req cancelReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	if err := h.Chat.CancelChat(c.Request.Context(), userID, req.TaskID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// writeSSE 写一条 data: {...}\n\n 事件
func writeSSE(c *gin.Context, payload map[string]any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(c.Writer, "data: %s\n\n", data)
}
