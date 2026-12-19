package agent

import (
	"context"
	"errors"
	"io"
	"runtime/debug"
	"strings"
	"time"

	"github.com/cloudwego/eino-ext/callbacks/cozeloop"
	openaimodel "github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/callbacks"
	"github.com/cloudwego/eino/schema"
	cozeloopgo "github.com/coze-dev/cozeloop-go"
	"gorm.io/gorm"

	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/logger"
)

/*
 * agent：大模型调用封装（基于 eino ADK，OpenAI 兼容接口）。
 * 对外只暴露 StreamChat 一个方法（ChatRunner 接口），
 * 调用方（task 包）不知道背后是 eino、GLM 还是别的引擎。
 * cozeloop（罗盘）观测上报自动挂载。
 */

const systemInstruction = `你是一个乐于助人的中文 AI 助手。
回答要准确、简洁、结构清晰；不确定的内容要明确说明。`

// ChunkKind 流式事件类型
const (
	ChunkDelta     = "delta"      // 正文增量
	ChunkThinking  = "thinking"   // 思考过程增量（推理模型）
	ChunkDone      = "done"       // 结束（携带完整正文）
	ChunkError     = "error"      // 出错
	ChunkToolStart = "tool_start" // 模型发起工具调用（execute/skill/mcp...）
	ChunkToolEnd   = "tool_end"   // 工具执行完成（携带结果摘要）
	ChunkCommand   = "command"    // execute 命令输出增量（终端卡片实时输出）
)

// Chunk 流式回复切片
type Chunk struct {
	Kind string
	Text string // delta/thinking/command: 增量内容；done: 完整正文；error: 错误信息

	// 工具调用（tool_start/tool_end）
	ToolID      string // 调用ID（对齐前后事件）
	ToolName    string // 工具名
	ToolArgs    string // tool_start: JSON 参数
	ToolContent string // tool_end: 结果内容（可能较长，SSE 层负责截断）

	Duration int64 // 仅 done：耗时毫秒
}

// ChatRunner agent 对外接口（task 包依赖这个接口而非具体实现）
type ChatRunner interface {
	// StreamChat 执行一轮对话并流式回传。
	// 返回的 channel 必然以一个 done 或 error chunk 收尾后关闭（客户端断开时静默关闭）。
	StreamChat(ctx context.Context, history []string, userText string) <-chan Chunk
}

type Agent struct {
	db     *gorm.DB // 预留：后续工具执行落库
	runner *adk.Runner
	model  string
}

// 编译期断言：Agent 满足 ChatRunner 接口
var _ ChatRunner = (*Agent)(nil)

// New 构建 eino agent：OpenAI 兼容 ChatModel -> ChatModelAgent -> Runner。
// 若启用 cozeloop，则注册全局回调，所有 LLM 调用自动上报罗盘。
func New(ctx context.Context, cfg *config.Config, db *gorm.DB) (*Agent, error) {
	cm, err := openaimodel.NewChatModel(ctx, &openaimodel.ChatModelConfig{
		APIKey:  cfg.OpenAI.APIKey,
		BaseURL: cfg.OpenAI.BaseURL,
		Model:   cfg.OpenAI.Model,
	})
	if err != nil {
		return nil, err
	}

	ag, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Model:       cm,
		Instruction: systemInstruction,
	})
	if err != nil {
		return nil, err
	}

	if cfg.CozeLoop.Enabled && cfg.CozeLoop.WorkspaceID != "" && cfg.CozeLoop.APIToken != "" {
		client, err := cozeloopgo.NewClient(
			cozeloopgo.WithWorkspaceID(cfg.CozeLoop.WorkspaceID),
			cozeloopgo.WithAPIToken(cfg.CozeLoop.APIToken),
		)
		if err != nil {
			return nil, err
		}
		cozeloopgo.SetDefaultClient(client)
		// 全局注册后，eino 内所有模型/工具调用会自动生成 span 上报罗盘
		callbacks.AppendGlobalHandlers(cozeloop.NewLoopHandler(client))
		logger.L.Info("cozeloop enabled", "workspace", cfg.CozeLoop.WorkspaceID)
	} else {
		logger.L.Info("cozeloop disabled")
	}

	return &Agent{
		db:     db,
		runner: adk.NewRunner(ctx, adk.RunnerConfig{Agent: ag, EnableStreaming: true}),
		model:  cfg.OpenAI.Model,
	}, nil
}

// StreamChat 见 ChatRunner 接口注释
func (a *Agent) StreamChat(ctx context.Context, history []string, userText string) <-chan Chunk {
	ch := make(chan Chunk, 16)

	go func() {
		defer close(ch)
		// panic 兜底说明：这里不用 safe.Go，原因有二——
		// ① panic 需要定制善后（发 error chunk 给消费方），safe.Go 只会记日志；
		// ② defer 顺序依赖：close 必须最后执行，recover 先执行才能往还开着的
		//    channel 里发 error。若包进 safe.Go，close 会先执行，recover 里再发
		//    就是"向已关闭的 channel 发送"，二次 panic 直接崩进程。
		// 规则：panic 只需记日志 → safe.Go；需定制善后/有顺序依赖 → 手写 defer recover。
		defer func() {
			if r := recover(); r != nil {
				logger.From(ctx).Error("agent stream panic",
					"panic", r, "stack", string(debug.Stack()))
				ch <- Chunk{Kind: ChunkError, Text: "生成失败，请稍后重试"}
			}
		}()
		start := time.Now()
		log := logger.From(ctx) // 携带 request_id/user_id，与 HTTP 日志同链路

		var full strings.Builder
		iter := a.runner.Query(ctx, buildQueryText(history, userText))

		var finalErr error
		for {
			ev, ok := iter.Next()
			if !ok {
				break
			}
			if ev.Err != nil {
				finalErr = ev.Err
				break
			}
			if ev.Output == nil || ev.Output.MessageOutput == nil {
				continue
			}
			mv := ev.Output.MessageOutput
			if mv.MessageStream != nil {
				// 流式事件：逐 chunk 读取
				for {
					msg, err := mv.MessageStream.Recv()
					if errors.Is(err, io.EOF) {
						break
					}
					if err != nil {
						finalErr = err
						break
					}
					if msg == nil {
						continue
					}
					if msg.ReasoningContent != "" {
						ch <- Chunk{Kind: ChunkThinking, Text: msg.ReasoningContent}
					}
					if msg.Content != "" {
						full.WriteString(msg.Content)
						ch <- Chunk{Kind: ChunkDelta, Text: msg.Content}
					}
				}
				if finalErr != nil {
					break
				}
			} else if mv.Message != nil && mv.Role == schema.Assistant && full.Len() == 0 {
				// 非流式兜底：只在没有流式内容时采用
				full.WriteString(mv.Message.Content)
				ch <- Chunk{Kind: ChunkDelta, Text: mv.Message.Content}
			}
		}

		// 上游取消（超时/调用方断开）：静默结束，不发事件
		if ctx.Err() != nil {
			return
		}
		if finalErr != nil && full.Len() == 0 {
			log.Error("agent stream failed", "err", finalErr)
			ch <- Chunk{Kind: ChunkError, Text: "生成失败，请稍后重试"}
			return
		}
		ch <- Chunk{Kind: ChunkDone, Text: full.String(), Duration: time.Since(start).Milliseconds()}
	}()

	return ch
}

// buildQueryText 把历史消息 + 本轮输入拼成 agent 输入文本
func buildQueryText(history []string, userText string) string {
	var b strings.Builder
	if len(history) > 0 {
		b.WriteString("以下是之前的对话记录：\n")
		for _, h := range history {
			b.WriteString(h)
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("当前用户输入：")
	b.WriteString(userText)
	return b.String()
}
