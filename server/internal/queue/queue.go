package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"

	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/safe"
)

/*
 * queue：api 与 worker 之间的桥梁。
 *   - Client     入队（api 端用）
 *   - Server     消费（worker 端用，main 里 Run）
 *   - Events     事件流：worker 发布任务事件，api 订阅后转成 SSE 推给前端
 *
 * 队列（Asynq/Redis List 语义：任务必达）和事件流（Pub/Sub：只管在线订阅）
 * 是两种语义，故分开两个机制，都用同一个 Redis 实例。
 */

// ChatQueue 队列里的任务类型名
const ChatQueue = "chat"

// DocParseQueue 知识库文档解析队列（可并发，不受会话互斥约束）
const DocParseQueue = "docparse"

// ChatPayload 对话任务的入参（worker 拿到后从 DB 读完整数据，payload 只带定位信息）。
// TaskID 带 json:",string"：雪花 ID 超出 JS Number 精度，跨端一律走字符串。
type ChatPayload struct {
	TaskID    int64  `json:"taskId,string"`
	RequestID string `json:"requestId,omitempty"` // 跨进程串联日志
	// ReplyChannel/ReplyTo 通道回执（助理微信等外部 IM 来的消息）：
	// 非空时 worker 在任务终态把结果发回该通道（ReplyTo=外部会话对象，如绑定的 wxid）
	ReplyChannel string `json:"replyChannel,omitempty"`
	ReplyTo      string `json:"replyTo,omitempty"`
	// ScheduledRunID 定时任务执行标记（scheduled_task_runs 行 ID）：
	// 非 0 时该任务是一次定时执行——全新隐藏会话（无历史上下文）、跳过记忆沉淀、
	// 完成后更新执行记录并按任务配置推送已连接通道
	ScheduledRunID int64 `json:"scheduledRunId,string,omitempty"`
}

// DocParsePayload 文档解析任务的入参
type DocParsePayload struct {
	TaskID    int64  `json:"taskId,string"`
	DocID     int64  `json:"docId,string"`
	RequestID string `json:"requestId,omitempty"`
}

// ----- 队列：入队 -----

type Client struct {
	client    *asynq.Client
	inspector *asynq.Inspector
}

func NewClient(cfg config.RedisConfig) *Client {
	opt := asynq.RedisClientOpt{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
	}
	return &Client{client: asynq.NewClient(opt), inspector: asynq.NewInspector(opt)}
}

// EnqueueChat 把对话任务入队。TaskID=任务记录 ID，Asynq 按 ID 去重（排队中重复入队直接失败）。
func (c *Client) EnqueueChat(ctx context.Context, payload ChatPayload) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = c.client.EnqueueContext(ctx,
		asynq.NewTask(ChatQueue, body),
		asynq.TaskID(strconv.FormatInt(payload.TaskID, 10)), // 按 ID 去重
		asynq.MaxRetry(0),                                   // 本轮不自动重试（worker 崩溃的任务标记 failed）
		asynq.Timeout(15*time.Minute),                       // 单任务最长执行时间（deepagent 多轮工具执行可达十几分钟）
		asynq.Queue(ChatQueue),
	)
	return err
}

// EnqueueDocParse 把文档解析任务入队（按任务 ID 去重；文档解析可长达数分钟，超时 30 分钟）
func (c *Client) EnqueueDocParse(ctx context.Context, payload DocParsePayload) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = c.client.EnqueueContext(ctx,
		asynq.NewTask(DocParseQueue, body),
		asynq.TaskID(strconv.FormatInt(payload.TaskID, 10)),
		asynq.MaxRetry(0),
		asynq.Timeout(30*time.Minute),
		asynq.Queue(DocParseQueue),
	)
	return err
}

// CancelChat 跨进程取消一个对话任务（用户停止生成）：
//   - running：CancelProcessing 走 asynq 内置取消通道（Redis pubsub），
//     worker 侧任务处理 ctx 立即变为 context.Canceled；任务不在运行时是 no-op；
//   - queued：DeleteTask 直接出队（任务尚未被 worker 拾起）。
//
// 注意：running 状态下 DeleteTask 会返回 "cannot delete task in active state"，
// 属预期（已用 CancelProcessing 取消），这里只忽略 TaskNotFound。
// DB 侧任务状态是真正的防迟到闸门：worker 的 TryMarkRunning 要求 status=queued，
// 取消端点先把状态置为 cancelled 后，残留的队列消息不会被执行。
func (c *Client) CancelChat(ctx context.Context, taskID string) error {
	if err := c.inspector.CancelProcessing(taskID); err != nil {
		return err
	}
	if err := c.inspector.DeleteTask(ChatQueue, taskID); err != nil &&
		!errors.Is(err, asynq.ErrTaskNotFound) &&
		!isAsynkActiveStateErr(err) {
		return err
	}
	return nil
}

// isAsynkActiveStateErr DeleteTask 对 running 任务的预期报错（asynq 未导出错误类型，按消息判定）
func isAsynkActiveStateErr(err error) bool {
	return err != nil && strings.Contains(err.Error(), "active state")
}

func (c *Client) Close() error {
	if err := c.inspector.Close(); err != nil {
		return err
	}
	return c.client.Close()
}

// ----- 队列：消费 -----

type Server struct{ server *asynq.Server }

func NewServer(cfg config.RedisConfig, concurrency int) *Server {
	return &Server{server: asynq.NewServer(asynq.RedisClientOpt{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
	}, asynq.Config{
		Concurrency: concurrency,
		// 文档解析权重高于对话（大文档排队久；对话有互斥锁天然低并发）
		Queues: map[string]int{ChatQueue: 1, DocParseQueue: 2}, // 必须声明要消费的队列，否则默认只听 default
	})}
}

// ChatProcessor worker 处理一个对话任务（task 包实现）
type ChatProcessor interface {
	// ProcessChat 处理对话任务；返回 error 表示任务失败（Asynq 会记录）
	ProcessChat(ctx context.Context, payload ChatPayload) error
}

// DocParseProcessor worker 处理一个文档解析任务（task 包实现）
type DocParseProcessor interface {
	ProcessDocParse(ctx context.Context, payload DocParsePayload) error
}

// Run 启动消费循环（阻塞，收到退出信号时优雅停止）：chat + docparse 两个队列
func (s *Server) Run(chat ChatProcessor, docparse DocParseProcessor) error {
	mux := asynq.NewServeMux()
	mux.HandleFunc(ChatQueue, func(ctx context.Context, t *asynq.Task) error {
		var p ChatPayload
		if err := json.Unmarshal(t.Payload(), &p); err != nil {
			return fmt.Errorf("解析任务参数失败: %w", err)
		}
		return chat.ProcessChat(ctx, p)
	})
	mux.HandleFunc(DocParseQueue, func(ctx context.Context, t *asynq.Task) error {
		var p DocParsePayload
		if err := json.Unmarshal(t.Payload(), &p); err != nil {
			return fmt.Errorf("解析任务参数失败: %w", err)
		}
		return docparse.ProcessDocParse(ctx, p)
	})
	return s.server.Run(mux)
}

// Shutdown 停止取新任务，等待在途任务完成（Run 随后返回）
func (s *Server) Shutdown() { s.server.Shutdown() }

// ----- 事件流：worker 发布 / api 订阅 -----

type Events struct{ rdb *redis.Client }

func NewEvents(cfg config.RedisConfig) *Events {
	return &Events{rdb: redis.NewClient(&redis.Options{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
	})}
}

// channel 任务事件通道名（taskID 为雪花 ID，十进制字符串）
func channel(taskID int64) string { return "task:" + strconv.FormatInt(taskID, 10) }

// PublishTaskEvent worker 端：发布一条任务事件（JSON，与 SSE 事件同格式）
func (e *Events) PublishTaskEvent(ctx context.Context, taskID int64, eventJSON []byte) error {
	return e.rdb.Publish(ctx, channel(taskID), eventJSON).Err()
}

// Subscription 一次任务事件的订阅
type Subscription struct {
	pubsub *redis.PubSub

	chOnce sync.Once
	ch     chan string
}

// SubscribeTaskEvents api 端：订阅任务的实时事件（必须先订阅再入队，避免漏事件）
func (e *Events) SubscribeTaskEvents(ctx context.Context, taskID int64) (*Subscription, error) {
	sub := e.rdb.Subscribe(ctx, channel(taskID))
	if _, err := sub.Receive(ctx); err != nil {
		return nil, err
	}
	return &Subscription{pubsub: sub}, nil
}

// Channel 返回事件 JSON 流（订阅关闭时关闭）。转发 goroutine 带 panic 兜底。
// 幂等：重复调用返回同一个 channel。若每次调用都新起一个转发 goroutine，
// 多个 goroutine 会从同一个 go-redis 通道里"抢"消息，被抢走的消息就丢失了
// （调用方在 select 里写 <-sub.Channel() 时表达式会被反复求值，极易踩中）。
func (s *Subscription) Channel() <-chan string {
	s.chOnce.Do(func() {
		ch := make(chan string)
		s.ch = ch
		safe.Go(slog.Default(), "queue.subscription", func() {
			defer close(ch)
			for msg := range s.pubsub.Channel() {
				ch <- msg.Payload
			}
		})
	})
	return s.ch
}

func (s *Subscription) Close() error { return s.pubsub.Close() }

func (e *Events) Close() error { return e.rdb.Close() }
