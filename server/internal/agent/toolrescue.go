package agent

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"ai-agent-go/server/internal/logger"
)

/*
 * toolrescue.go：工具失败兜底中间件（Codex 式健壮性）。
 *
 * 命令非零退出、文件/路径不存在、编辑内容不匹配……都是 agent 执行过程中的
 * 正常现象，正确行为是把失败信息作为工具结果回传给模型，让它自纠（改命令、
 * 换路径、修参数）继续干活——而不是把错误上抛打断整个运行。
 * （eino 工具节点会把工具错误直接变成整个 agent 运行的失败，没有错误转
 * 消息的配置，所以在中间件层统一拦截。）
 *
 * 唯一例外：ctx 取消/超时（用户停止生成、任务超时）原样透传，保留取消语义。
 */

// toolRescueMiddleware 挂在 deep.Config.Handlers 上，包住所有工具调用
type toolRescueMiddleware struct {
	adk.BaseChatModelAgentMiddleware
}

func newToolRescueMiddleware() adk.ChatModelAgentMiddleware {
	return &toolRescueMiddleware{}
}

// WrapInvokableToolCall 同步工具（read_file/write_file/edit_file/ls/glob/grep/
// write_todos/MCP 工具…）：错误 → 文本结果，模型看到后自行调整重试。
func (m *toolRescueMiddleware) WrapInvokableToolCall(
	_ context.Context, endpoint adk.InvokableToolCallEndpoint, tCtx *adk.ToolContext,
) (adk.InvokableToolCallEndpoint, error) {
	toolName := tCtx.Name
	return func(ctx context.Context, argumentsInJSON string, opts ...tool.Option) (string, error) {
		out, err := endpoint(ctx, argumentsInJSON, opts...)
		if err == nil {
			return out, nil
		}
		if isFatalToolErr(err) {
			return "", err
		}
		logger.From(ctx).Warn("工具执行失败（已转结果回传模型）", "tool", toolName, "err", err)
		return fmt.Sprintf(
			"工具执行失败：%s\n请根据错误信息调整后重试（检查路径是否存在、修正命令或参数）。", err), nil
	}, nil
}

// WrapStreamableToolCall 流式工具（execute/MCP 流式工具）：流终端错误转最后
// 一段文本；工具启动即失败的也转单条错误文本流。
func (m *toolRescueMiddleware) WrapStreamableToolCall(
	_ context.Context, endpoint adk.StreamableToolCallEndpoint, tCtx *adk.ToolContext,
) (adk.StreamableToolCallEndpoint, error) {
	toolName := tCtx.Name
	return func(ctx context.Context, argumentsInJSON string, opts ...tool.Option) (*schema.StreamReader[string], error) {
		sr, err := endpoint(ctx, argumentsInJSON, opts...)
		if err != nil {
			if isFatalToolErr(err) {
				return nil, err
			}
			logger.From(ctx).Warn("流式工具启动失败（已转结果回传模型）", "tool", toolName, "err", err)
			return errTextStream(fmt.Sprintf(
				"工具执行失败：%s\n请根据错误信息调整后重试。", err)), nil
		}
		return rescueStream(ctx, toolName, sr), nil
	}, nil
}

// rescueStream 转发流内容；读到错误时把错误作为最后一段文本发出（EOF 正常收尾）
func rescueStream(ctx context.Context, toolName string, sr *schema.StreamReader[string]) *schema.StreamReader[string] {
	outR, outW := schema.Pipe[string](1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				outW.Send("", fmt.Errorf("工具 panic: %v", r))
				outW.Close()
			}
		}()
		defer sr.Close()
		for {
			chunk, err := sr.Recv()
			if err == io.EOF {
				outW.Close()
				return
			}
			if err != nil {
				if isFatalToolErr(err) {
					outW.Send("", err) // 取消/超时：透传，保留终止语义
					outW.Close()
					return
				}
				logger.From(ctx).Warn("流式工具失败（已转结果回传模型）", "tool", toolName, "err", err)
				outW.Send(fmt.Sprintf("\n工具执行失败：%s\n请根据错误信息调整后重试。", err), nil)
				outW.Close()
				return
			}
			outW.Send(chunk, nil)
		}
	}()
	return outR
}

// errTextStream 构造只含一条错误文本的流
func errTextStream(text string) *schema.StreamReader[string] {
	r, w := schema.Pipe[string](1)
	w.Send(text, nil)
	w.Close()
	return r
}

// isFatalToolErr 取消/超时类错误不打转文本（用户停止生成、任务超时要能终止运行）
func isFatalToolErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
