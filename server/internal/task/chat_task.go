package task

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"ai-agent-go/server/internal/agent"
	"ai-agent-go/server/internal/channel"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/queue"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/safe"
	"ai-agent-go/server/internal/service"
)

/*
 * task：worker 进程执行的任务。
 * ChatHandler.ProcessChat 是一次对话在 worker 侧的完整生命周期：
 *   ① 标记 running（queued → running，防重复执行）
 *   ② 读会话与全量历史（最后一条 user 消息是本轮输入）
 *   ③ 沙箱启用时：DeepRunner.Begin（取沙箱/挂技能/拨 MCP）→ 推附件进沙箱 →
 *      重写转录文件 → 快照工作区 → 流式执行（转发 thinking/delta/tool/command 事件，
 *      同时聚合中间过程段）→ 回收产物文件落库；未启用时走旧纯文本路径
 *   ④ 完成后事务落库（assistant 消息 + 中间过程 process jsonb + 附件关联 + 会话时间），
 *      任务置 done，沙箱续期
 * 用户取消（api 侧 asynq CancelProcessing → 本进程 ctx Canceled）：
 *   保存已流出的部分结果（正文/思考/工具段，未完成步骤置 cancelled），任务置 cancelled，
 *   发布 cancelled 终态事件——前端所见的即落库的，刷新后一致。
 * 任何一步失败：任务置 failed，发布 error 事件（前端能看到错误）。
 */

// 中间过程段类型（messages.process jsonb 数组元素，与 SSE 事件时序一致：
//
//	[{"type":"thinking","content":"思考段"},{"type":"tool","name":"execute",...},...]
const (
	segThinking = "thinking" // 思考段（Content=思考文本）
	segTool     = "tool"     // 工具段（Name/Args/Result/Status）
)

// 工具段状态
const (
	segStatusRunning   = "running"   // 执行中
	segStatusSuccess   = "success"   // 完成（历史记录缺省值）
	segStatusCancelled = "cancelled" // 用户取消时仍在执行
)

// SSE 与落库共用的截断上限（保证"所见即所存"：刷新后与实时看到的一致）
const (
	maxArgsLen     = 4000   // 工具参数（write_file 参数含整个文件，必须截断）
	maxStepContent = 200000 // 工具结果/命令输出（SSE tool_end 与 DB result 同上限）
)

type ChatHandler struct {
	Tasks  repository.TaskRepository
	Convs  repository.ConversationRepository
	Msgs   repository.MessageRepository
	Tx     repository.TxRunner
	Runner agent.ChatRunner // 无沙箱降级路径（Deep 为 nil 时使用）
	Deep   *agent.DeepRunner
	Events *queue.Events
	Files  *service.FileService

	// TaskEvents 事件日志（SSE 断线重连回放，经事件流水线写入）
	TaskEvents repository.TaskEventRepository
	// Providers/Models AI 自动命名用（org 默认 chat 供应商；nil 时回退截断命名）
	Providers repository.ModelProviderRepository
	Models    *service.ModelProviderService
	// Memories 个人记忆面（nil=未装配，跳过检索注入与提取）
	Memories *service.MemoryService
	// Scheduled 定时任务面（nil=未装配）：ScheduledRunID 非 0 的任务终态时更新执行记录
	Scheduled *service.ScheduledService
	// Replies 通道回执（助理微信等外部 IM：channel 名 → 发送器；nil/缺项=无回执）
	Replies map[string]channel.Replier
}

func NewChatHandler(
	tasks repository.TaskRepository,
	convs repository.ConversationRepository,
	msgs repository.MessageRepository,
	tx repository.TxRunner,
	runner agent.ChatRunner,
	deep *agent.DeepRunner,
	events *queue.Events,
	files *service.FileService,
	taskEvents repository.TaskEventRepository,
	providers repository.ModelProviderRepository,
	models *service.ModelProviderService,
	memories *service.MemoryService,
	scheduled *service.ScheduledService,
	replies map[string]channel.Replier,
) *ChatHandler {
	return &ChatHandler{
		Tasks: tasks, Convs: convs, Msgs: msgs, Tx: tx,
		Runner: runner, Deep: deep, Events: events, Files: files,
		TaskEvents: taskEvents, Providers: providers, Models: models,
		Memories: memories, Scheduled: scheduled, Replies: replies,
	}
}

// toolCallRecord assistant 消息 tool_calls jsonb 的结构（旧格式，新消息同时双写
// process jsonb；保留是为了兼容旧前端/旧数据的读取路径）
type toolCallRecord struct {
	Name   string `json:"name"`
	Args   string `json:"args,omitempty"`
	Result string `json:"result,omitempty"`
}

// segRecord 中间过程段（messages.process jsonb 数组元素）
type segRecord struct {
	Type    string `json:"type"`              // thinking | tool
	Content string `json:"content,omitempty"` // thinking：思考文本
	Name    string `json:"name,omitempty"`    // tool：工具名
	Args    string `json:"args,omitempty"`    // tool：JSON 参数（截断）
	Result  string `json:"result,omitempty"`  // tool：结果内容
	Status  string `json:"status,omitempty"`  // tool：success/cancelled（空=success）
}

// legacyToolRecords tool 段转旧格式 tool_calls（双写用）
func legacyToolRecords(segs []segRecord) []toolCallRecord {
	var out []toolCallRecord
	for _, s := range segs {
		if s.Type != segTool {
			continue
		}
		out = append(out, toolCallRecord{Name: s.Name, Args: s.Args, Result: s.Result})
	}
	return out
}

// segAggregator 中间过程段聚合器（runDeep 流循环用，前端 handleStreamEvent 对称实现）：
// thinking 追加到当前打开的思考段；正文/工具开始即关闭思考段（后续思考另起一段，
// 实现 Codex 式"每轮思考跟着对应步骤"的分段展示）。
type segAggregator struct {
	segs         []segRecord
	openThinking int // 当前打开的思考段下标（-1=无）
}

func newSegAggregator() *segAggregator { return &segAggregator{openThinking: -1} }

// addThinking 思考增量：追加到当前段，无则新开一段
func (a *segAggregator) addThinking(text string) {
	if a.openThinking >= 0 {
		a.segs[a.openThinking].Content += text
		return
	}
	a.segs = append(a.segs, segRecord{Type: segThinking, Content: text})
	a.openThinking = len(a.segs) - 1
}

// closeThinking 结束当前思考段（正文/工具开始时调用）
func (a *segAggregator) closeThinking() { a.openThinking = -1 }

// addTool 工具调用开始（status=running，结束时 endTool 回填）
func (a *segAggregator) addTool(name, args string) {
	a.closeThinking()
	a.segs = append(a.segs, segRecord{Type: segTool, Name: name, Args: args, Status: segStatusRunning})
}

// endTool 工具调用完成：回填到最近一次同名未完成段（流式下 start/end 交替出现）
func (a *segAggregator) endTool(name, result string) {
	for i := len(a.segs) - 1; i >= 0; i-- {
		if a.segs[i].Type == segTool && a.segs[i].Name == name && a.segs[i].Status == segStatusRunning {
			a.segs[i].Result = result
			a.segs[i].Status = segStatusSuccess
			return
		}
	}
	// 没匹配到 start（重放/异常场景）：补一个完成态段
	a.segs = append(a.segs, segRecord{Type: segTool, Name: name, Result: result, Status: segStatusSuccess})
}

// markCancelled 用户取消：仍在执行的段置 cancelled（刷新后前端显示"已取消"）
func (a *segAggregator) markCancelled() {
	for i := range a.segs {
		if a.segs[i].Type == segTool && a.segs[i].Status == segStatusRunning {
			a.segs[i].Status = segStatusCancelled
		}
	}
}

// ProcessChat 实现 queue.ChatProcessor 接口
func (h *ChatHandler) ProcessChat(ctx context.Context, payload queue.ChatPayload) error {
	// 接上 api 侧的追踪链：request_id 随任务 payload 带过来
	if payload.RequestID != "" {
		ctx = logger.ContextWithRequestID(ctx, payload.RequestID)
	}
	started := time.Now()

	// ① 防重复：queued → running；已被处理过直接跳过
	task, err := h.Tasks.GetByID(ctx, payload.TaskID)
	if err != nil {
		return fmt.Errorf("查询任务失败: %w", err)
	}
	ctx = logger.ContextWithUserID(ctx, task.UserID) // worker 日志带上 user_id
	log := logger.From(ctx)
	ok, err := h.Tasks.TryMarkRunning(ctx, task.ID)
	if err != nil {
		return fmt.Errorf("更新任务状态失败: %w", err)
	}
	if !ok {
		log.Warn("task not in queued state, skip", "taskId", task.ID, "status", task.Status)
		return nil
	}

	// 事件流水线：本任务全部 SSE 事件的出口（先落库再发布，attach 回放依赖此不变式）。
	// defer 注册顺序即执行顺序的倒序：Close 最先注册→最后执行，
	// 保证下面 finalErr 兜底发布走完（含终态事件的落库确认）后流水线才收尾。
	pipe := newEventPipeline(ctx, task.ID, h.Events, h.TaskEvents, log)
	defer pipe.Close()

	// 任何退出路径都要保证：任务终态 + error 事件（前端不能干等）。
	var finalErr error
	defer func() {
		if finalErr == nil {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cleanupCtx = logger.ContextWithRequestID(cleanupCtx, logger.RequestIDFrom(ctx))
		if uid := logger.UserIDFrom(ctx); uid != 0 {
			cleanupCtx = logger.ContextWithUserID(cleanupCtx, uid)
		}
		if uerr := h.Tasks.UpdateStatus(cleanupCtx, task.ID, model.TaskFailed, finalErr.Error()); uerr != nil {
			log.Error("mark task failed error", "taskId", task.ID, "err", uerr)
		}
		if perr := pipe.publish(map[string]any{"event": "error", "message": "生成失败，请稍后重试"}); perr != nil {
			log.Error("publish error event failed", "taskId", task.ID, "err", perr)
		}
		// 通道回执（助理微信等）：出错也不让用户的聊天断掉，回友好文案
		h.replyToChannel(cleanupCtx, task, payload, "刚才出了点问题，请稍后再试 🙏")
		// 定时任务执行：失败也要收尾记录 + 按配置通知
		h.finishScheduledRun(cleanupCtx, task, payload, model.SchedRunFailed, "", finalErr, nil)
		h.scheduleEventCleanup(context.WithoutCancel(ctx), task.ID)
		log.Error("chat task failed", "taskId", task.ID, "err", finalErr, "duration", time.Since(started).String())
	}()

	// panic 兜底（defer 后注册先执行）：把 panic 转成 finalErr
	defer func() {
		if r := recover(); r != nil {
			finalErr = fmt.Errorf("panic: %v", r)
			log.Error("chat task panic", "taskId", task.ID,
				"panic", r, "stack", string(debug.Stack()))
		}
	}()

	// ② 读会话与历史：最后一条 user 消息是本轮输入，其余是历史
	convID := task.ConversationID // chat 任务必有会话（见 tasks 表约束）
	conv, err := h.Convs.GetOwned(ctx, *convID, task.UserID)
	if err != nil {
		finalErr = err
		return err
	}
	msgs, err := h.Msgs.ListByConversation(ctx, *convID)
	if err != nil {
		finalErr = err
		return err
	}
	userMsg, history := splitLastUser(msgs)
	if userMsg == nil {
		finalErr = fmt.Errorf("未找到本轮用户消息")
		return finalErr
	}

	// 首轮对话自动命名（AI 起名）：与回复生成并行，终态事件前汇合（见 waitTitle）。
	// 存量会话 title_generated=false，下次对话同样补一次命名。
	var titleCh chan string
	if !conv.TitleGenerated {
		titleCh = make(chan string, 1)
		startTitleGeneration(ctx, h, task, conv, userMsg, titleCh, log)
	}

	// ③ 执行：沙箱路径（deepagent）或降级路径（纯文本）
	var (
		assistantText string
		segs          []segRecord
		modelName     string
		durationMs    int
		artifacts     []model.MessageFileView
	)
	if h.useDeep() {
		assistantText, segs, modelName, durationMs, artifacts, err =
			h.runDeep(ctx, task, conv, userMsg, history, pipe)
	} else {
		var dur int64
		assistantText, modelName, dur, err = h.runPlain(ctx, task, userMsg, history, pipe)
		durationMs = int(dur)
	}
	// 用户取消（asynq CancelProcessing → ctx Canceled）：
	// 保存已流出的部分结果并置 cancelled；取消窗口内的执行错误也按取消收尾。
	cancelled := ctx.Err() != nil
	if err != nil && !cancelled {
		finalErr = err
		return err
	}
	// 汇合标题生成（与回复并行的任务通常早已完成；超时放弃，标题仍会自行落库）
	newTitle := waitTitle(titleCh)

	if cancelled {
		if durationMs == 0 {
			durationMs = int(time.Since(started).Milliseconds())
		}
		// 取消得太早（如取沙箱阶段被取消），无任何可落库内容：只置任务状态
		if assistantText == "" && len(segs) == 0 && len(artifacts) == 0 {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if uerr := h.Tasks.UpdateStatus(cleanupCtx, task.ID, model.TaskCancelled, "用户取消"); uerr != nil {
				finalErr = uerr
				return uerr
			}
			if perr := pipe.publish(withTitle(map[string]any{"event": "cancelled"}, newTitle)); perr != nil {
				log.Error("publish cancelled event failed", "taskId", task.ID, "err", perr)
			}
			h.replyToChannel(ctx, task, payload, "已停止生成")
			h.scheduleEventCleanup(cleanupCtx, task.ID)
			log.Info("chat task cancelled (no content)", "taskId", task.ID, "duration", time.Since(started).String())
			return nil
		}
	}

	// ④ 事务落库：assistant 消息（+中间过程 process jsonb+产物关联）+ 会话时间 + 任务置终态。
	// 取消时 ctx 已失效，落库用 WithoutCancel 派生（部分结果必须保存）。
	saveCtx := ctx
	if cancelled {
		saveCtx = context.WithoutCancel(ctx)
	}
	taskStatus := model.TaskDone
	if cancelled {
		taskStatus = model.TaskCancelled
	}
	var assistantID model.ID
	err = h.Tx.RunInTx(saveCtx, func(ctx context.Context) error {
		assistant := &model.Message{
			OrgID:          task.OrgID,
			ConversationID: *convID,
			Role:           model.RoleAssistant,
			Content:        assistantText,
			Model:          modelName,
			DurationMs:     durationMs,
		}
		if len(segs) > 0 {
			if b, jerr := json.Marshal(segs); jerr == nil {
				assistant.Process = model.JSONB(b)
			}
			if tools := legacyToolRecords(segs); len(tools) > 0 { // 旧格式双写，兼容旧读取方
				if b, jerr := json.Marshal(tools); jerr == nil {
					assistant.ToolCalls = model.JSONB(b)
				}
			}
		}
		if err := h.Msgs.Append(ctx, assistant); err != nil {
			return err
		}
		assistantID = assistant.ID
		if len(artifacts) > 0 {
			rows := make([]model.MessageFile, 0, len(artifacts))
			for _, f := range artifacts {
				rows = append(rows, model.MessageFile{
					MessageID: assistant.ID, FileID: f.FileID, FileName: f.Name, FileSize: f.Size,
				})
			}
			if err := h.Msgs.AttachFiles(ctx, rows); err != nil {
				return err
			}
		}
		if err := h.Convs.Touch(ctx, *convID, time.Now()); err != nil {
			return err
		}
		return h.Tasks.UpdateStatus(ctx, task.ID, taskStatus, "")
	})
	if err != nil {
		finalErr = err
		return err
	}

	if cancelled {
		// cancelled 终态事件（携带部分正文，前端兜底自愈；publish 内部已 WithoutCancel）
		if err := pipe.publish(withTitle(map[string]any{
			"event":          "cancelled",
			"conversationId": strconv.FormatInt(*convID, 10),
			"messageId":      strconv.FormatInt(assistantID, 10),
			"content":        assistantText,
			"durationMs":     durationMs,
		}, newTitle)); err != nil {
			finalErr = err
			return err
		}
		h.replyToChannel(ctx, task, payload, assistantText) // 部分结果回执
		h.replyArtifactsToChannel(ctx, task, payload, artifacts)
		h.scheduleEventCleanup(ctx, task.ID)
		log.Info("chat task cancelled",
			"taskId", task.ID,
			"conversationId", convID,
			"replyBytes", len(assistantText),
			"segments", len(segs),
			"duration", time.Since(started).String())
		return nil
	}

	// 产物 file 事件（前端据此追加文件卡片；文件本体已可按 fileId 预览）
	for _, f := range artifacts {
		if err := pipe.publish(map[string]any{
			"event": "file",
			"file":  ginH(f),
		}); err != nil {
			finalErr = err
			return err
		}
	}

	// done 事件（conversationId/messageId 输出字符串防 JS 精度丢失；
	// content 携带完整正文：pubsub 至多一次投递，增量丢失时前端据此兜底补齐；
	// title 首轮 AI 命名结果，前端即时更新侧边栏）
	if err := pipe.publish(withTitle(map[string]any{
		"event":          "done",
		"conversationId": strconv.FormatInt(*convID, 10),
		"messageId":      strconv.FormatInt(assistantID, 10),
		"content":        assistantText,
		"durationMs":     durationMs,
	}, newTitle)); err != nil {
		finalErr = err
		return err
	}
	h.scheduleEventCleanup(ctx, task.ID)
	if payload.ScheduledRunID > 0 {
		// 定时任务执行：更新执行记录 + 按任务配置推送已连接通道；
		// 不做聊天通道回执/记忆沉淀（机器运行，不污染个人记忆）
		h.finishScheduledRun(ctx, task, payload, model.SchedRunSuccess, assistantText, nil, artifacts)
	} else {
		// 通道回执（助理微信等外部 IM）：完整回复 + 产物文件发回外部会话
		h.replyToChannel(ctx, task, payload, assistantText)
		h.replyArtifactsToChannel(ctx, task, payload, artifacts)
		// 长期记忆沉淀（个人空间"个人记忆"开关开启时）：异步提取本轮值得记住的信息
		h.extractMemories(ctx, task, userMsg, assistantText)
	}
	log.Info("chat task done",
		"taskId", task.ID,
		"conversationId", convID,
		"replyBytes", len(assistantText),
		"segments", len(segs),
		"artifacts", len(artifacts),
		"duration", time.Since(started).String())
	return nil
}

// ginH 文件视图转 map（SSE 事件内嵌结构）
func ginH(f model.MessageFileView) map[string]any {
	return map[string]any{
		"fileId": strconv.FormatInt(f.FileID, 10),
		"name":   f.Name,
		"size":   f.Size,
		"mime":   f.Mime,
	}
}

// useDeep 沙箱执行面是否启用
func (h *ChatHandler) useDeep() bool {
	return h.Deep != nil && h.Deep.Sandbox != nil
}

// runPlain 降级路径：纯文本对话（无沙箱/工具）
func (h *ChatHandler) runPlain(ctx context.Context, task *model.Task, userMsg *model.Message, history []model.Message, pipe *eventPipeline) (text, modelName string, duration int64, err error) {
	histText := make([]string, 0, len(history))
	for _, m := range history {
		role := "user"
		if m.Role == model.RoleAssistant {
			role = "assistant"
		}
		histText = append(histText, role+": "+m.Content)
	}
	// 长期记忆注入（降级路径同样生效）
	if note := h.memoryNote(ctx, task, userMsg.Content); note != "" {
		histText = append([]string{"[系统提示] " + note}, histText...)
	}
	stream := h.Runner.StreamChat(ctx, histText, userMsg.Content)
	for chunk := range stream {
		switch chunk.Kind {
		case agent.ChunkThinking:
			if err := pipe.publish(map[string]any{"event": "thinking", "content": chunk.Text}); err != nil {
				return "", "", 0, err
			}
		case agent.ChunkDelta:
			text += chunk.Text
			if err := pipe.publish(map[string]any{"event": "delta", "content": chunk.Text}); err != nil {
				return "", "", 0, err
			}
		case agent.ChunkDone:
			text, duration = chunk.Text, chunk.Duration
		case agent.ChunkError:
			return "", "", 0, fmt.Errorf("%s", chunk.Text)
		}
	}
	return text, "", duration, nil
}

// runDeep 沙箱路径：DeepAgent 全流程（附件 → 转录 → 快照 → 流式 → 产物回收）。
// 流式转发的同时聚合中间过程段（segs，落 messages.process）；
// 用户取消时不丢弃：返回已流出的部分结果，未完成工具段置 cancelled。
func (h *ChatHandler) runDeep(
	ctx context.Context, task *model.Task, conv *model.Conversation,
	userMsg *model.Message, history []model.Message, pipe *eventPipeline,
) (text string, segs []segRecord, modelName string, durationMs int, artifacts []model.MessageFileView, err error) {

	params := &agent.DeepParams{
		OrgID:        task.OrgID,
		UserID:       task.UserID,
		Conversation: *conv,
		UserText:     userMsg.Content,
		History:      history,
		// 长期记忆注入（个人空间"个人记忆"：向量检索命中条目；未装配/未命中为空）
		MemoryNote: h.memoryNote(ctx, task, userMsg.Content),
		// 历史压缩结果持久化（summarization Finalize 回调里触发）
		OnCompress: func(summary string, uptoID model.ID) {
			if uptoID == 0 {
				return
			}
			if cerr := h.Convs.SaveSummary(ctx, conv.ID, summary, uptoID); cerr != nil {
				logger.From(ctx).Warn("保存会话摘要失败", "err", cerr)
			} else {
				logger.From(ctx).Info("会话历史已压缩", "conversationId", conv.ID, "uptoMessageId", uptoID)
			}
		},
	}
	sess, err := h.Deep.Begin(ctx, params)
	if err != nil {
		return "", nil, "", 0, nil, err
	}
	defer func() {
		// 取消后 ctx 已失效，收尾（关 MCP/沙箱续期）用 WithoutCancel 派生
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		sess.Close(cleanupCtx)
		// 沙箱续期（AI 回复完成，30 分钟无交互则回收）
		h.Deep.Sandbox.Touch(cleanupCtx, sess.SandboxRow)
		// 工作区快照（后台）：沙箱被回收后，用户下次开沙箱从快照恢复，文件不丢。
		// 快照在任务结束状态上打（含取消场景的部分结果），best-effort 不阻塞任务收尾
		row := sess.SandboxRow
		safe.Go(logger.From(ctx), "sandbox.snapshot", func() {
			snapCtx, snapCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
			defer snapCancel()
			h.Deep.Sandbox.Snapshot(snapCtx, row)
		})
	}()

	// 心跳续期：单任务可能跑很久（deepagent 多轮工具 + 长输出），
	// Touch 只在任务结束时打一次不够——运行中过期会被 GC 当空闲沙箱误收
	//（间隔取空闲超时的 1/3，上限 5 分钟：GC 每 60s 扫一次，余量充足）
	hbInterval := h.Deep.Cfg.Sandbox.IdleTimeout / 3
	if hbInterval > 5*time.Minute {
		hbInterval = 5 * time.Minute
	}
	if hbInterval < 10*time.Second {
		hbInterval = 10 * time.Second
	}
	hbStop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(hbInterval)
		defer ticker.Stop()
		for {
			select {
			case <-hbStop:
				return
			case <-ticker.C:
				h.Deep.Sandbox.Touch(ctx, sess.SandboxRow)
			}
		}
	}()
	defer close(hbStop)

	// ① 推送本轮附件进沙箱
	note, aerr := h.pushAttachments(ctx, userMsg, sess)
	if aerr != nil {
		logger.From(ctx).Warn("附件推送沙箱失败", "err", aerr) // 附件失败不阻断，对话继续
	} else if note != "" {
		sess.SetAttachmentsNote(note)
	}

	// ② 重写完整转录文件（历史压缩后模型可回读原文）
	if terr := h.rewriteTranscript(ctx, sess, userMsg, history); terr != nil {
		logger.From(ctx).Warn("转录文件写入失败", "err", terr)
	}

	// ②.5 预建产物目录（提示词约定的输出位置；模型看到目录存在会更守规矩）
	if merr := sess.Instance.MkdirAll(ctx, "/workspace/outputs"); merr != nil {
		logger.From(ctx).Warn("产物目录创建失败（不影响对话）", "err", merr)
	}

	// ③ 快照工作区（回收产物用 diff）
	before := snapshotWorkspace(ctx, sess)

	// ④ 流式执行：转发事件 + 聚合中间过程段
	var full strings.Builder
	agg := newSegAggregator()
	cmdSent := 0 // 当前 execute 命令已转发字节数（与落库同上限，保证所见即所存）
	for chunk := range sess.Stream(ctx) {
		switch chunk.Kind {
		case agent.ChunkThinking:
			agg.addThinking(chunk.Text)
			if err := pipe.publish(map[string]any{"event": "thinking", "content": chunk.Text}); err != nil {
				return "", nil, "", 0, nil, err
			}
		case agent.ChunkDelta:
			agg.closeThinking() // 正文开始：思考段关闭（后续思考另起一段）
			full.WriteString(chunk.Text)
			if err := pipe.publish(map[string]any{"event": "delta", "content": chunk.Text}); err != nil {
				return "", nil, "", 0, nil, err
			}
		case agent.ChunkToolStart:
			cmdSent = 0
			agg.addTool(chunk.ToolName, truncateStr(chunk.ToolArgs, maxArgsLen))
			if err := pipe.publish(map[string]any{
				"event": "tool_start", "id": chunk.ToolID,
				"name": chunk.ToolName, "arguments": truncateStr(chunk.ToolArgs, maxArgsLen),
			}); err != nil {
				return "", nil, "", 0, nil, err
			}
		case agent.ChunkToolEnd:
			content := truncateStr(chunk.ToolContent, maxStepContent)
			agg.endTool(chunk.ToolName, content)
			if err := pipe.publish(map[string]any{
				"event": "tool_end", "name": chunk.ToolName, "content": content,
			}); err != nil {
				return "", nil, "", 0, nil, err
			}
		case agent.ChunkCommand:
			// 命令输出增量：与 tool_end/落库共用 maxStepContent 上限（刷新后与实时所见一致）
			if remain := maxStepContent - cmdSent; remain > 0 {
				text := chunk.Text
				if len(text) > remain {
					text = text[:remain]
				}
				cmdSent += len(text)
				if err := pipe.publish(map[string]any{"event": "command", "content": text}); err != nil {
					return "", nil, "", 0, nil, err
				}
			}
		case agent.ChunkDone:
			full.Reset()
			full.WriteString(chunk.Text)
			durationMs = int(chunk.Duration)
		case agent.ChunkError:
			return "", nil, "", 0, nil, fmt.Errorf("%s", chunk.Text)
		}
	}
	text = full.String()
	modelName = sess.ModelName

	// 用户取消：不回收产物，未完成工具段置 cancelled，返回部分结果（调用方落库）
	if ctx.Err() != nil {
		agg.markCancelled()
		return text, agg.segs, modelName, durationMs, nil, nil
	}
	segs = agg.segs

	// ⑤ 回收 AI 产物文件（新增/变更 → 对象存储 + files 表）
	artifacts, aerr = h.collectArtifacts(ctx, task, sess, before)
	if aerr != nil {
		logger.From(ctx).Warn("产物文件回收失败", "err", aerr)
		artifacts = nil
	}

	return text, segs, modelName, durationMs, artifacts, nil
}

// pushAttachments 把本轮用户消息的附件推进沙箱 /workspace/uploads/{messageId}/
func (h *ChatHandler) pushAttachments(ctx context.Context, userMsg *model.Message, sess *agent.DeepSession) (string, error) {
	views, err := h.Msgs.ListFilesByMessages(ctx, []model.ID{userMsg.ID})
	if err != nil {
		return "", err
	}
	atts := views[userMsg.ID]
	if len(atts) == 0 {
		return "", nil
	}
	dir := fmt.Sprintf("/workspace/uploads/%d", userMsg.ID)
	if err := sess.Instance.MkdirAll(ctx, dir); err != nil {
		return "", err
	}
	var pushed []string
	for _, att := range atts {
		f, err := h.Files.Get(ctx, att.FileID)
		if err != nil {
			continue
		}
		rc, err := h.Files.Open(ctx, f)
		if err != nil {
			continue
		}
		uploadErr := sess.Instance.Upload(ctx, dir+"/"+att.Name, rc)
		rc.Close()
		if uploadErr != nil {
			continue
		}
		pushed = append(pushed, dir+"/"+att.Name)
	}
	if len(pushed) == 0 {
		return "", nil
	}
	return "（用户上传的附件已放入沙箱：" + strings.Join(pushed, "、") + "，可用文件工具直接读取）", nil
}

// rewriteTranscript 全量重写沙箱内转录文件（幂等覆盖）
func (h *ChatHandler) rewriteTranscript(ctx context.Context, sess *agent.DeepSession, userMsg *model.Message, history []model.Message) error {
	var b strings.Builder
	b.WriteString("# 会话完整记录（自动维护，供需要时回读细节）\n\n")
	for _, m := range history {
		if m.Role != model.RoleUser && m.Role != model.RoleAssistant {
			continue
		}
		role := "用户"
		if m.Role == model.RoleAssistant {
			role = "助手"
		}
		b.WriteString("## " + role + "\n\n" + m.Content + "\n\n")
	}
	b.WriteString("## 用户\n\n" + userMsg.Content + "\n")
	return sess.Instance.Upload(ctx, sess.TranscriptPath(), strings.NewReader(b.String()))
}

// fileStamp 工作区快照条目：path → size+mtime（产物 diff 基准）
type fileStamp struct {
	Size    int64
	ModTime int64
}

// artifactScanRoots 产物扫描根目录：工作区 + AI 习惯性输出目录。
// 模型（训练语料里的沙箱惯例）常把生成文件写到 /mnt/user-data/outputs 而不是工作区，
// 提示词已约束输出位置（agent/deep.go sandboxNote），这里再兜底扫描该路径，两边都收。
var artifactScanRoots = []string{"/workspace", "/mnt/user-data/outputs"}

// artifactIgnorePrefixes 不算产物的路径前缀（附件/转录文件/浏览器 profile）
var artifactIgnorePrefixes = []string{"/workspace/uploads/", "/workspace/.transcript.md", "/workspace/.browser/"}

// snapshotWorkspace 快照所有扫描根（产物 diff 基准）；目录不存在按空处理
func snapshotWorkspace(ctx context.Context, sess *agent.DeepSession) map[string]fileStamp {
	out := map[string]fileStamp{}
	for _, root := range artifactScanRoots {
		files, err := sess.Instance.ListDirRecursive(ctx, root)
		if err != nil {
			continue // 目录不存在/不可读：该根无产物
		}
		for _, f := range files {
			if f.IsDir || ignoreArtifactPath(f.Path) {
				continue
			}
			out[f.Path] = fileStamp{Size: f.Size, ModTime: f.ModifiedAt.UnixMilli()}
		}
	}
	return out
}

func ignoreArtifactPath(p string) bool {
	for _, prefix := range artifactIgnorePrefixes {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return strings.HasPrefix(path.Base(p), ".") // 隐藏文件不算产物
}

// collectArtifacts diff 所有扫描根，把新增/变更文件下载落库，返回文件视图（关联 + file 事件用）
func (h *ChatHandler) collectArtifacts(
	ctx context.Context, task *model.Task, sess *agent.DeepSession, before map[string]fileStamp,
) ([]model.MessageFileView, error) {
	var out []model.MessageFileView
	for _, root := range artifactScanRoots {
		after, err := sess.Instance.ListDirRecursive(ctx, root)
		if err != nil {
			continue // 目录不存在/不可读：该根无产物
		}
		for _, f := range after {
			if f.IsDir || ignoreArtifactPath(f.Path) {
				continue
			}
			old, existed := before[f.Path]
			if existed && old.Size == f.Size && old.ModTime == f.ModifiedAt.UnixMilli() {
				continue // 未变化
			}
			if f.Size > h.maxFileBytes() {
				logger.From(ctx).Warn("产物文件超限，跳过落库", "path", f.Path, "size", f.Size)
				continue
			}
			rc, derr := sess.Instance.Download(ctx, f.Path)
			if derr != nil {
				logger.From(ctx).Warn("产物下载失败", "path", f.Path, "err", derr)
				continue
			}
			data, rerr := io.ReadAll(io.LimitReader(rc, h.maxFileBytes()+1))
			rc.Close()
			if rerr != nil {
				continue
			}
			name := path.Base(f.Path)
			up, serr := h.Files.SaveBytes(ctx, task.OrgID, task.UserID, name, service.MimeByFileName(name), model.FilePurposeArtifact, data)
			if serr != nil {
				logger.From(ctx).Warn("产物落库失败", "path", f.Path, "err", serr)
				continue
			}
			out = append(out, model.MessageFileView{
				FileID: up.File.ID, Name: name, Size: up.File.Size, Mime: up.File.Mime,
			})
		}
	}
	return out, nil
}

func (h *ChatHandler) maxFileBytes() int64 {
	if h.Deep != nil {
		return h.Deep.Cfg.Sandbox.MaxFileBytes
	}
	return 50 << 20
}

// memoryNote 个人记忆检索 → agent 上下文注入文本（未装配/未开启/无命中返回空）。
// 检索 query 用本轮用户输入（最相关的信号）。
func (h *ChatHandler) memoryNote(ctx context.Context, task *model.Task, query string) string {
	if h.Memories == nil {
		return ""
	}
	hits := h.Memories.Retrieve(ctx, task.OrgID, task.UserID, query)
	if len(hits) == 0 {
		return ""
	}
	return "以下是关于用户的长期记忆（回答时自然运用，不要逐条复述）：\n- " + strings.Join(hits, "\n- ")
}

// memoryExtractWindow 提取整轮的窗口（service 内部 LLM 超时 + 落库/向量余量）
const memoryExtractWindow = 40 * time.Second

// extractMemories 对话成功后异步沉淀长期记忆（fire-and-forget：失败仅记日志，
// 不影响已完成的回复；用户可在个人空间关闭自动记忆）
func (h *ChatHandler) extractMemories(ctx context.Context, task *model.Task, userMsg *model.Message, assistantText string) {
	if h.Memories == nil {
		return
	}
	orgID, userID := task.OrgID, task.UserID
	round := "用户：" + truncateStr(userMsg.Content, 4000) + "\n\n助手：" + truncateStr(assistantText, 4000)
	log := logger.From(ctx)
	safe.Go(log, "chat.memoryExtract", func() {
		ectx, cancel := context.WithTimeout(context.WithoutCancel(ctx), memoryExtractWindow)
		defer cancel()
		added, err := h.Memories.Extract(ectx, orgID, userID, round)
		if err != nil {
			log.Warn("长期记忆提取失败", "userId", userID, "err", err)
			return
		}
		if added {
			log.Info("长期记忆已更新", "userId", userID)
		}
	})
}

// replyToChannel 通道回执（助理微信等外部 IM）：任务终态后把文本发回外部会话。
// 失败仅记日志——绝不影响任务主流程；ctx 可能已取消，用 WithoutCancel 派生。
func (h *ChatHandler) replyToChannel(ctx context.Context, task *model.Task, payload queue.ChatPayload, text string) {
	if payload.ReplyChannel == "" || strings.TrimSpace(text) == "" {
		return
	}
	sender := h.Replies[payload.ReplyChannel]
	if sender == nil {
		logger.From(ctx).Warn("通道回执未装配", "channel", payload.ReplyChannel)
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	if err := sender.SendText(rctx, task.UserID, payload.ReplyTo, text); err != nil {
		logger.From(ctx).Warn("通道回执发送失败", "channel", payload.ReplyChannel, "userId", task.UserID, "err", err)
	}
}

// artifactReplyMaxBytes 单个产物回发外部 IM 的上限（防超大文件长时间阻塞任务收尾）
const artifactReplyMaxBytes = 20 << 20

// replyArtifactsToChannel 产物文件回执：把 AI 生成的文件（文档/表格等）发到外部会话。
// 逐个 best-effort，失败记日志不中断；网页端始终有卡片可下载，这里是 IM 端补发。
func (h *ChatHandler) replyArtifactsToChannel(ctx context.Context, task *model.Task, payload queue.ChatPayload, artifacts []model.MessageFileView) {
	if payload.ReplyChannel == "" || len(artifacts) == 0 {
		return
	}
	sender := h.Replies[payload.ReplyChannel]
	if sender == nil {
		return
	}
	for _, f := range artifacts {
		if f.Size > artifactReplyMaxBytes {
			logger.From(ctx).Warn("产物超限，跳过通道回发", "fileId", f.FileID, "size", f.Size)
			continue
		}
		file, err := h.Files.Get(ctx, f.FileID)
		if err != nil {
			logger.From(ctx).Warn("产物回发读取失败", "fileId", f.FileID, "err", err)
			continue
		}
		rc, err := h.Files.Open(ctx, file)
		if err != nil {
			logger.From(ctx).Warn("产物回发打开失败", "fileId", f.FileID, "err", err)
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(rc, artifactReplyMaxBytes+1))
		rc.Close()
		if rerr != nil {
			continue
		}
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		if err := sender.SendFile(rctx, task.UserID, payload.ReplyTo, f.Name, data); err != nil {
			logger.From(ctx).Warn("产物回发失败", "channel", payload.ReplyChannel, "fileId", f.FileID, "err", err)
		}
		cancel()
	}
}

// finishScheduledRun 定时任务执行收尾（done/failed 终态调用）：
// ① 更新执行记录（status/output/error/耗时）与任务最近结果；
// ② 任务开启 Notify 时把结果推送到该用户所有已连接的外部通道（通道无关——
//
//	遍历 Replies 注册表，将来飞书/钉钉实现 Replier 挂进来即自动纳入）。
//
// 全程 best-effort：失败记日志，绝不影响任务主流程。
func (h *ChatHandler) finishScheduledRun(ctx context.Context, task *model.Task, payload queue.ChatPayload,
	status, output string, runErr error, artifacts []model.MessageFileView) {
	if payload.ScheduledRunID == 0 || h.Scheduled == nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	defer cancel()

	run, st, err := h.Scheduled.LoadRunTask(rctx, payload.ScheduledRunID)
	if err != nil {
		logger.From(ctx).Warn("定时任务执行记录读取失败", "runId", payload.ScheduledRunID, "err", err)
		return
	}
	errStr := ""
	if runErr != nil {
		errStr = runErr.Error()
	}
	h.Scheduled.FinishRun(rctx, st.ID, run.ID, status, output, errStr)
	logger.From(ctx).Info("定时任务执行完成",
		"taskId", st.ID, "runId", run.ID, "status", status, "outputBytes", len(output))

	if !st.Notify {
		return
	}
	// 推送文案：成功带正文，失败给友好提示
	text := "【定时任务·" + st.Name + "】\n"
	if status == model.SchedRunSuccess {
		text += output
		if strings.TrimSpace(output) == "" {
			text += "（本次执行没有文本输出）"
		}
	} else {
		text += "执行失败：" + errStr + "\n（完整记录可在网页端「定时任务」查看）"
	}
	for name, sender := range h.Replies {
		sctx, scancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		if err := sender.SendText(sctx, task.UserID, "", text); err != nil {
			// 通道未连接/发送失败：记日志跳过（记录在网页端始终可看）
			logger.From(ctx).Info("定时任务结果推送跳过", "channel", name, "userId", task.UserID, "err", err)
			scancel()
			continue
		}
		scancel()
	}
	// 产物文件补发（成功且有产物时；逐通道逐文件，超限跳过）
	if status != model.SchedRunSuccess || len(artifacts) == 0 {
		return
	}
	for _, f := range artifacts {
		if f.Size > artifactReplyMaxBytes {
			continue
		}
		file, err := h.Files.Get(ctx, f.FileID)
		if err != nil {
			continue
		}
		rc, err := h.Files.Open(ctx, file)
		if err != nil {
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(rc, artifactReplyMaxBytes+1))
		rc.Close()
		if rerr != nil {
			continue
		}
		for name, sender := range h.Replies {
			sctx, scancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
			if err := sender.SendFile(sctx, task.UserID, "", f.Name, data); err != nil {
				logger.From(ctx).Info("定时任务产物推送跳过", "channel", name, "fileId", f.FileID, "err", err)
			}
			scancel()
		}
	}
}

// scheduleEventCleanup 终态后延迟清理事件日志：保留 2 分钟回放窗口
// （刷新撞上完成瞬间的 attach 仍能完整回放），之后硬删；worker 崩溃等残留由定期清扫兜底。
func (h *ChatHandler) scheduleEventCleanup(ctx context.Context, taskID model.ID) {
	if h.TaskEvents == nil {
		return
	}
	log := logger.From(ctx)
	safe.Go(log, "chat.eventCleanup", func() {
		time.Sleep(eventCleanupDelay)
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := h.TaskEvents.DeleteByTask(cctx, taskID); err != nil {
			log.Warn("清理任务事件失败（残留由定期清扫兜底）", "taskId", taskID, "err", err)
		}
	})
}

// splitLastUser 拆出本轮用户输入与其余历史
func splitLastUser(msgs []model.Message) (*model.Message, []model.Message) {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == model.RoleUser {
			return &msgs[i], msgs[:i]
		}
	}
	return nil, msgs
}
