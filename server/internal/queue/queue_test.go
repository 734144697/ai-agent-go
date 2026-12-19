package queue

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"ai-agent-go/server/internal/config"
)

/*
 * 事件流订阅的回归测试（需要本地 Redis，不可达则跳过）。
 *
 * 背景 bug：handler 的中继循环曾在 select 里写 <-sub.Channel()，表达式每轮
 * 重新求值，每轮新起一个转发 goroutine 从同一个 go-redis 通道抢消息，
 * 导致 delta/done 事件被随机吞掉（前端表现为"只有思考没有回复"或
 * "一直卡在思考中"）。Subscription.Channel() 改为幂等后此处锁住该行为。
 */

// testEvents 连测试用 Redis（REDIS_ADDR 环境变量，默认 .env 同款端口）
func testEvents(t *testing.T) *Events {
	t.Helper()
	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		addr = "127.0.0.1:6379"
	}
	probe := redis.NewClient(&redis.Options{Addr: addr})
	defer probe.Close()
	if err := probe.Ping(context.Background()).Err(); err != nil {
		t.Skipf("本地 Redis 不可达（%s），跳过：%v", addr, err)
	}
	return NewEvents(config.RedisConfig{Addr: addr})
}

// Channel 必须幂等：重复调用返回同一个 channel，
// 否则在 select 里反复求值时会起多个转发 goroutine 互抢消息。
func TestSubscriptionChannelIdempotent(t *testing.T) {
	e := testEvents(t)
	defer e.Close()

	ctx := context.Background()
	sub, err := e.SubscribeTaskEvents(ctx, 9527)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer sub.Close()

	ch1, ch2 := sub.Channel(), sub.Channel()
	if ch1 == nil || ch2 == nil {
		t.Fatal("Channel() 不应返回 nil")
	}
	if ch1 != ch2 {
		t.Fatal("Channel() 必须幂等：重复调用应返回同一 channel")
	}
}

// 模拟 handler 中继循环（先取好 channel 再收）：连发 200 条事件必须全量按序到达
func TestSubscriptionDeliversAllEvents(t *testing.T) {
	e := testEvents(t)
	defer e.Close()

	ctx := context.Background()
	const taskID = 9528
	sub, err := e.SubscribeTaskEvents(ctx, taskID)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer sub.Close()

	events := sub.Channel() // handler 修复后的用法：循环外取一次

	go func() {
		for i := 0; i < 200; i++ {
			payload, _ := json.Marshal(map[string]any{"event": "delta", "content": strconv.Itoa(i)})
			if err := e.PublishTaskEvent(ctx, taskID, payload); err != nil {
				t.Errorf("发布第 %d 条失败: %v", i, err)
				return
			}
		}
	}()

	deadline := time.After(10 * time.Second)
	for got := 0; got < 200; got++ {
		select {
		case payload, ok := <-events:
			if !ok {
				t.Fatalf("通道提前关闭：已收到 %d/200", got)
			}
			var ev struct {
				Content string `json:"content"`
			}
			if err := json.Unmarshal([]byte(payload), &ev); err != nil {
				t.Fatalf("事件解析失败: %v", err)
			}
			if ev.Content != strconv.Itoa(got) {
				t.Fatalf("事件乱序或丢失：第 %d 条收到 %q", got, ev.Content)
			}
		case <-deadline:
			t.Fatalf("超时：只收到 %d/200 条事件", got)
		}
	}
}
