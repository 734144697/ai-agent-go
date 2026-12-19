package service

import (
	"context"

	"ai-agent-go/server/internal/aiclient"
	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * nestedllm.go：工具后端共用的嵌套 LLM 解析（标书/软著/合同审查）。
 *
 * 纯逻辑包（biddoc/legal/softdoc）各自定义自己的 Llm 窄接口（同形 Chat/ChatJSON），
 * nestedLlm 的方法集同时满足全部；各 service 一行封装 chatLlm(ctx) 接入。
 * 解析顺序：org 默认 chat 供应商 → .env 全局兜底。
 */

// nestedLlm aiclient → 各纯逻辑包 Llm 接口的适配
type nestedLlm struct {
	c *aiclient.Client
}

func (l nestedLlm) Chat(ctx context.Context, system, user string, temperature float64) (string, error) {
	return l.c.Chat(ctx, []aiclient.Message{
		aiclient.TextMessage("system", system),
		aiclient.TextMessage("user", user),
	}, temperature)
}

func (l nestedLlm) ChatJSON(ctx context.Context, system, user string, out any) error {
	return l.c.ChatJSON(ctx, system, user, out)
}

// nestedChatClient 解析可用的嵌套 LLM（org 默认 chat → .env 兜底）
func nestedChatClient(ctx context.Context, orgID model.ID, providers repository.ModelProviderRepository, models *ModelProviderService, cfg config.Config) (nestedLlm, error) {
	if p, err := providers.GetDefault(ctx, orgID, model.ModelTypeChat); err == nil && p != nil {
		if c, err := models.BuildClient(ctx, p); err == nil {
			return nestedLlm{c: c}, nil
		}
	}
	if cfg.OpenAI.BaseURL != "" && cfg.OpenAI.Model != "" {
		return nestedLlm{c: aiclient.New(aiclient.Config{
			BaseURL: cfg.OpenAI.BaseURL,
			APIKey:  cfg.OpenAI.APIKey,
			Model:   cfg.OpenAI.Model,
			Type:    model.ModelTypeChat,
		})}, nil
	}
	return nestedLlm{}, errNoChatModel
}

// errNoChatModel 未配置任何可用对话模型
var errNoChatModel = errorStr("未配置默认对话模型（请在模型管理中设置默认 chat 供应商）")

type errorStr string

func (e errorStr) Error() string { return string(e) }
