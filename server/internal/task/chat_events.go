package task

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/queue"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/safe"
)

/*
 * 事件流水线：worker 每条 SSE 事件的唯一出口。
 *
 *   publish() ──▶ [ch] ──▶ flusher goroutine ──▶ 批量落库 task_events ──▶ 按序发布 Redis pubsub
 *
 * 核心不变式（SSE 断线重连的正确性基础，api 的 attach 端点依赖它）：
 *   **任何已发布到 pubsub 的事件必然已落库**。
 * 于是 attach"先订阅、再回放日志、再续传实时（按 seq 去重）"在任何时刻衔接都无缺失：
 *   - 发布早于订阅 → 事件已在日志里，回放覆盖；
 *   - 订阅与读日志之间发布 → 日志里有且订阅也会收到，seq 去重；
 *   - 读日志之后发布 → 只有订阅收到。
 *
 * 落库失败：记日志后仍按序发布（在线观看不受影响，回放降级为从当前续传），不中断任务。
 * 终态事件（done/cancelled/error）同步等待落库+发布完成才返回——保证 ProcessChat
 * 结束时事件已可回放，且失败路径（finalErr defer）能确认错误事件确实发出去了。
 *
 * seq 从 1 递增：ProcessChat 单线程调用 publish，无需加锁；
 * (task_id, seq) 唯一索引 + Append 幂等，重试安全。
 */

const (
	eventFlushInterval = 20 * time.Millisecond // 批量落库间隔（在线流的额外延迟上限，感知不到）
	eventFlushBatch    = 32                    // 攒够这么多条立即落库（不等 tick）
	eventStoreTimeout  = 10 * time.Second      // 单批落库超时
	eventPubTimeout    = 5 * time.Second       // 单条 pubsub 发布超时
	eventCleanupDelay  = 2 * time.Minute       // 终态后事件保留时长（回放窗口）
)

// eventEnvelope 流水线内部的事件信封
type eventEnvelope struct {
	seq     int
	payload []byte     // 完整事件 JSON（含 seq 字段）
	done    chan error // 非 nil = 调用方在等落库+发布确认（终态事件）
}

// eventPipeline 一个 chat 任务的事件流水线（ProcessChat 内创建，随任务结束 Close）
type eventPipeline struct {
	taskID model.ID
	events *queue.Events
	store  repository.TaskEventRepository
	log    *slog.Logger

	ctx    context.Context // WithoutCancel 派生：用户取消后终态事件仍要发出
	ch     chan eventEnvelope
	closed chan struct{}
	seq    int
}

func newEventPipeline(ctx context.Context, taskID model.ID, events *queue.Events, store repository.TaskEventRepository, log *slog.Logger) *eventPipeline {
	p := &eventPipeline{
		taskID: taskID,
		events: events,
		store:  store,
		log:    log,
		ctx:    context.WithoutCancel(ctx),
		ch:     make(chan eventEnvelope, 256),
		closed: make(chan struct{}),
	}
	safe.Go(log, "chat.eventPipeline", p.loop)
	return p
}

// publish 发布一条事件（ProcessChat 及其子流程调用）。
// 终态事件（done/cancelled/error）会等到落库+发布完成后返回，错误如实上报；
// 普通事件异步进行，始终返回 nil（失败只记日志——流式过程事件丢了不影响正确性，
// done 事件携带全量正文兜底）。
func (p *eventPipeline) publish(event map[string]any) error {
	p.seq++
	event["seq"] = p.seq
	payload, err := json.Marshal(event)
	if err != nil {
		p.seq--
		return err
	}
	env := eventEnvelope{seq: p.seq, payload: payload}
	if isTerminalEventName(event["event"]) {
		env.done = make(chan error, 1)
	}
	p.ch <- env
	if env.done == nil {
		return nil
	}
	return <-env.done
}

// Close 排空流水线并等待收尾（ProcessChat 返回前调用，保证全部事件落库且已发布）
func (p *eventPipeline) Close() {
	close(p.ch)
	<-p.closed
}

// loop 批量攒事件：攒满一批或到了 tick 间隔就落库+发布
func (p *eventPipeline) loop() {
	defer close(p.closed)
	batch := make([]eventEnvelope, 0, eventFlushBatch)
	ticker := time.NewTicker(eventFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case env, ok := <-p.ch:
			if !ok {
				p.flush(batch)
				return
			}
			batch = append(batch, env)
			if len(batch) >= eventFlushBatch {
				batch = p.flush(batch)
			}
		case <-ticker.C:
			batch = p.flush(batch)
		}
	}
}

// flush 落库一批事件，成功后按序发布（顺序即 seq 顺序，订阅方按序收到）
func (p *eventPipeline) flush(batch []eventEnvelope) []eventEnvelope {
	if len(batch) == 0 {
		return batch
	}
	rows := make([]model.TaskEvent, len(batch))
	for i, env := range batch {
		rows[i] = model.TaskEvent{TaskID: p.taskID, Seq: env.seq, Event: model.JSONB(env.payload)}
	}
	if p.store != nil { // nil = 未装配事件日志（仅测试场景），跳过持久化直接发布
		ctx, cancel := context.WithTimeout(p.ctx, eventStoreTimeout)
		err := p.store.Append(ctx, rows)
		cancel()
		if err != nil {
			// 落库失败不阻断在线流：照常发布，回放缺失该批（观测日志跟进）
			p.log.Error("任务事件落库失败（回放将缺失该批）", "taskId", p.taskID, "count", len(batch), "err", err)
		}
	}
	for _, env := range batch {
		p.publishOne(env)
	}
	return batch[:0]
}

// publishOne 发布单条事件到 pubsub；终态信封回传发布结果
func (p *eventPipeline) publishOne(env eventEnvelope) {
	ctx, cancel := context.WithTimeout(p.ctx, eventPubTimeout)
	defer cancel()
	err := p.events.PublishTaskEvent(ctx, p.taskID, env.payload)
	if err != nil {
		p.log.Error("任务事件发布失败", "taskId", p.taskID, "seq", env.seq, "err", err)
	}
	if env.done != nil {
		env.done <- err
	}
}

// isTerminalEventName 是否终态事件（与 api 侧 isTerminalEvent 的判定保持一致）
func isTerminalEventName(name any) bool {
	s, _ := name.(string)
	return s == "done" || s == "error" || s == "cancelled"
}
