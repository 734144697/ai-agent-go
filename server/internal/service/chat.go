package service

import (
	"context"
	"strconv"
	"time"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/queue"
	"ai-agent-go/server/internal/repository"
)

/*
 * 对话服务：api 进程侧的编排。
 *
 * 一次对话分两步（handler 调用顺序固定，不能颠倒）：
 *   1. PrepareChat —— 校验归属；事务内（存用户消息 + 刷新会话时间 + 建任务记录）
 *   2. handler 先订阅任务事件（见 queue.Events，先订阅再入队才不会漏事件）
 *   3. DispatchChat —— 任务入队，交给 worker 执行
 *
 * 之后生成过程在 worker 进程完成（task 包），api 只负责把事件转发给前端。
 */

type ChatService struct {
	Convs repository.ConversationRepository
	Msgs  repository.MessageRepository
	Tasks repository.TaskRepository
	Files repository.FileRepository
	// TaskEvents 任务事件日志（SSE 断线重连回放，attach 端点用）
	TaskEvents repository.TaskEventRepository
	Tx         repository.TxRunner
	Queue      *queue.Client
}

// PrepareChat 准备对话任务：返回 taskId（雪花 ID，model.Base 钩子生成）。
// org_id 随写入落库（租户隔离）；同一会话已有未完成任务时返回 ErrActiveTaskExists（409）。
// fileIds：随消息发送的附件（files 表 ID），校验本人上传后建 message_files 关联。
func (s *ChatService) PrepareChat(ctx context.Context, orgID, userID model.ID, conversationID model.ID, content string, fileIDs model.IDs) (model.ID, error) {
	conv, err := s.Convs.GetOwned(ctx, conversationID, userID)
	if err != nil {
		return 0, err
	}
	// 会话必须已选数字员工（默认助手已下线；助理会话恒有专属 agent，不受影响）
	if conv.AgentID == nil {
		return 0, errs.BadRequest("请先选择数字员工再发送消息")
	}

	// 附件归属校验（必须是本人上传的文件）+ 快照
	var atts []model.MessageFile
	for _, fid := range fileIDs {
		f, err := s.Files.GetByID(ctx, fid)
		if err != nil {
			return 0, errs.BadRequest("附件不存在或已删除")
		}
		if f.OwnerUserID != userID {
			return 0, errs.Forbidden("不能使用他人的文件")
		}
		atts = append(atts, model.MessageFile{
			FileID: f.ID, FileName: f.Name, FileSize: f.Size,
		})
	}

	task := &model.Task{
		OrgID:          orgID,
		UserID:         userID,
		ConversationID: &conversationID,
		Type:           model.TaskTypeChat,
		Status:         model.TaskQueued,
	}
	err = s.Tx.RunInTx(ctx, func(ctx context.Context) error {
		userMsg := &model.Message{
			OrgID:          orgID,
			ConversationID: conversationID,
			Role:           model.RoleUser,
			Content:        content,
		}
		if err := s.Msgs.Append(ctx, userMsg); err != nil {
			return err
		}
		for i := range atts {
			atts[i].MessageID = userMsg.ID
		}
		if err := s.Msgs.AttachFiles(ctx, atts); err != nil {
			return err
		}
		if err := s.Convs.Touch(ctx, conversationID, time.Now()); err != nil {
			return err
		}
		return s.Tasks.Create(ctx, task)
	})
	if err != nil {
		return 0, err
	}
	return task.ID, nil
}

// DispatchChat 任务入队（handler 必须先订阅任务事件再调用本方法）
func (s *ChatService) DispatchChat(ctx context.Context, taskID model.ID) error {
	return s.Queue.EnqueueChat(ctx, queue.ChatPayload{
		TaskID:    taskID,
		RequestID: logger.RequestIDFrom(ctx),
	})
}

// DispatchChatReply 任务入队（带通道回执：worker 终态后把结果发回外部 IM，如助理微信）
func (s *ChatService) DispatchChatReply(ctx context.Context, taskID model.ID, channel, to string) error {
	return s.Queue.EnqueueChat(ctx, queue.ChatPayload{
		TaskID:       taskID,
		RequestID:    logger.RequestIDFrom(ctx),
		ReplyChannel: channel,
		ReplyTo:      to,
	})
}

// FailTask 入队前失败兜底：任务置为 failed，释放该会话的并发锁
func (s *ChatService) FailTask(ctx context.Context, taskID model.ID, reason string) {
	if err := s.Tasks.UpdateStatus(ctx, taskID, model.TaskFailed, reason); err != nil {
		logger.From(ctx).Error("fail task cleanup error", "taskId", taskID, "err", err)
	}
}

// GetActiveChat 查会话进行中的 chat 任务（前端刷新/切回时判断是否需要重新附着流）；
// 校验会话归属；无进行中任务返回 nil。
func (s *ChatService) GetActiveChat(ctx context.Context, userID, conversationID model.ID) (*model.Task, error) {
	if _, err := s.Convs.GetOwned(ctx, conversationID, userID); err != nil {
		return nil, err
	}
	return s.Tasks.GetActiveChatByConversation(ctx, conversationID)
}

// GetChatTask 取本人的 chat 任务（attach 端点校验用）
func (s *ChatService) GetChatTask(ctx context.Context, userID, taskID model.ID) (*model.Task, error) {
	task, err := s.Tasks.GetByID(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if task.UserID != userID {
		return nil, errs.Forbidden("不能操作他人的任务")
	}
	if task.Type != model.TaskTypeChat {
		return nil, errs.BadRequest("仅支持对话任务")
	}
	return task, nil
}

// ListTaskEvents 任务事件日志（按 seq 升序，attach 回放用）
func (s *ChatService) ListTaskEvents(ctx context.Context, taskID model.ID) ([]model.TaskEvent, error) {
	return s.TaskEvents.ListByTask(ctx, taskID)
}

// LastAssistant 会话最后一条 assistant 消息（attach 兜底合成终态事件用）；无则返回 nil
func (s *ChatService) LastAssistant(ctx context.Context, conversationID model.ID) (*model.Message, error) {
	msgs, err := s.Msgs.ListByConversation(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == model.RoleAssistant {
			return &msgs[i], nil
		}
	}
	return nil, nil
}

// CancelChat 用户停止生成。跨进程取消链路：
//
//	queued  → 直接出队 + 状态置 cancelled（worker 的 TryMarkRunning 要求
//	          status=queued，DB 状态是防迟到执行的真正闸门）；
//	running → CancelProcessing（asynq pubsub）让 worker 的处理 ctx 立即 Canceled，
//	          worker 保存已流出的部分结果后置 cancelled；
//	终态    → 幂等成功。
//
// running 分支会短暂轮询等任务离开 queued/running（会话互斥锁释放），
// 避免用户停止后立即重发撞 409。
func (s *ChatService) CancelChat(ctx context.Context, userID, taskID model.ID) error {
	task, err := s.Tasks.GetByID(ctx, taskID)
	if err != nil {
		return err
	}
	if task.UserID != userID {
		return errs.Forbidden("不能操作他人的任务")
	}
	if task.Type != model.TaskTypeChat {
		return errs.BadRequest("仅支持取消对话任务")
	}

	switch task.Status {
	case model.TaskDone, model.TaskFailed, model.TaskCancelled:
		return nil // 已终态：幂等
	case model.TaskQueued:
		if err := s.Queue.CancelChat(ctx, strconv.FormatInt(taskID, 10)); err != nil {
			// 出队失败不阻断：DB 状态置 cancelled 后 worker 的 TryMarkRunning 会跳过
			logger.From(ctx).Warn("取消出队失败（依赖DB状态兜底）", "taskId", taskID, "err", err)
		}
		return s.Tasks.UpdateStatus(ctx, taskID, model.TaskCancelled, "用户取消")
	default: // running
		if err := s.Queue.CancelChat(ctx, strconv.FormatInt(taskID, 10)); err != nil {
			return errs.Internal("取消信号发送失败：" + err.Error())
		}
		return s.waitTaskTerminal(ctx, taskID, 5*time.Second)
	}
}

// waitTaskTerminal 轮询等任务进入终态（worker 保存部分结果需要一点时间）
func (s *ChatService) waitTaskTerminal(ctx context.Context, taskID model.ID, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		t, err := s.Tasks.GetByID(ctx, taskID)
		if err != nil {
			return err
		}
		if t.Status != model.TaskQueued && t.Status != model.TaskRunning {
			return nil
		}
		if time.Now().After(deadline) {
			// 超时放行：worker 稍后自行落库终态，前端已有本地取消态
			logger.From(ctx).Warn("等待任务取消超时", "taskId", taskID, "status", t.Status)
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
}
