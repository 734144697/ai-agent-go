package task

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"ai-agent-go/server/internal/aiclient"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/safe"
)

/*
 * 会话自动命名：首轮对话时由 AI 生成标题。
 *
 * 时机：ProcessChat 拆出本轮用户消息后立即在 goroutine 里并行生成（不阻塞回复流），
 * 终态事件发布前汇合（回复生成远长于标题生成，通常零额外等待）；
 * done/cancelled 事件携带 title 字段，前端据此即时更新侧边栏。
 *
 * 命名策略：org 默认 chat 供应商非流式生成 ≤12 字标题；任何失败（未配置/超时/输出为空）
 * 回退用户消息前 20 字截断——保证会话一定有名字。UpdateTitle 成功才置 title_generated，
 * 失败则下轮对话还会再试。
 */

const (
	titleLLMTimeout    = 12 * time.Second // LLM 生成超时
	titleJoinTimeout   = 15 * time.Second // ProcessChat 汇合等待上限（LLM 超时 + 落库余量）
	titleLLMPromptMax  = 600              // 送入 LLM 的用户消息截断（rune）
	titleMaxRunes      = 24               // 标题落库长度上限
	titleFallbackRunes = 20               // 回退标题（用户消息截断）长度
)

const titleSystemPrompt = "你是对话标题生成器。根据用户消息提炼对话主题，输出一个不超过12个字的简洁标题。" +
	"要求：中文；不加引号、书名号等任何包裹符号；不以标点结尾；不换行；只输出标题本身。"

// generateTitle 生成会话标题：优先 LLM，失败回退用户消息截断（保证非空）
func (h *ChatHandler) generateTitle(ctx context.Context, orgID model.ID, userText string) string {
	userText = strings.TrimSpace(userText)
	if userText == "" {
		return "新会话"
	}
	if client := h.titleClient(ctx, orgID); client != nil {
		cctx, cancel := context.WithTimeout(ctx, titleLLMTimeout)
		defer cancel()
		reply, err := client.Chat(cctx, []aiclient.Message{
			aiclient.TextMessage("system", titleSystemPrompt),
			aiclient.TextMessage("user", truncateRunes(userText, titleLLMPromptMax)),
		}, 0.3)
		if err != nil {
			logger.From(ctx).Warn("AI 生成会话标题失败（回退截断命名）", "err", err)
		} else if t := sanitizeTitle(reply); t != "" {
			return t
		}
	}
	return truncateRunes(userText, titleFallbackRunes)
}

// titleClient org 默认 chat 供应商客户端（未配置/解密失败返回 nil，走回退命名）
func (h *ChatHandler) titleClient(ctx context.Context, orgID model.ID) *aiclient.Client {
	if h.Providers == nil || h.Models == nil {
		return nil
	}
	p, err := h.Providers.GetDefault(ctx, orgID, model.ModelTypeChat)
	if err != nil {
		return nil
	}
	c, err := h.Models.BuildClient(ctx, p)
	if err != nil {
		return nil
	}
	return c
}

// titleWrappers 模型爱加的成对包裹符号（整段包裹时剥掉；不成对视为内容保留）
var titleWrappers = [][2]string{
	{"\"", "\""}, {"'", "'"}, {"“", "”"}, {"‘", "’"}, {"《", "》"}, {"「", "」"}, {"【", "】"},
}

// sanitizeTitle 清洗模型输出：取首行、剥掉成对包裹符号、去结尾标点、截断
func sanitizeTitle(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	for changed := true; changed; {
		changed = false
		for _, w := range titleWrappers {
			if len(s) >= 2 && strings.HasPrefix(s, w[0]) && strings.HasSuffix(s, w[1]) {
				s = strings.TrimSpace(s[len(w[0]) : len(s)-len(w[1])])
				changed = true
			}
		}
	}
	s = strings.TrimRight(s, "。，！？；、．!?.,;:")
	return truncateRunes(s, titleMaxRunes)
}

// startTitleGeneration 后台生成会话标题并落库（成功后把标题送进 ch，供终态事件携带）。
// 独立 WithoutCancel 超时上下文：用户取消回复不影响命名；UpdateTitle 成功才置
// title_generated（失败保持 false，下轮对话重试）。
func startTitleGeneration(ctx context.Context, h *ChatHandler, task *model.Task, conv *model.Conversation, userMsg *model.Message, ch chan string, log *slog.Logger) {
	orgID, convID, userText := task.OrgID, conv.ID, userMsg.Content
	safe.Go(log, "chat.title", func() {
		tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), titleLLMTimeout+5*time.Second)
		defer cancel()
		title := h.generateTitle(tctx, orgID, userText)
		if err := h.Convs.UpdateTitle(tctx, convID, title); err != nil {
			log.Warn("会话标题落库失败（下轮对话将重试命名）", "conversationId", convID, "err", err)
			return
		}
		ch <- title
	})
}

// waitTitle 汇合标题生成结果（超时返回空：终态事件不带 title，标题仍会自行落库）
func waitTitle(ch chan string) string {
	if ch == nil {
		return ""
	}
	select {
	case t := <-ch:
		return t
	case <-time.After(waitTitleTimeout):
		return ""
	}
}

// waitTitleTimeout 汇合超时（var 便于测试注入）
var waitTitleTimeout = titleJoinTimeout

// withTitle 终态事件附加标题字段（空标题原样返回）
func withTitle(ev map[string]any, title string) map[string]any {
	if title != "" {
		ev["title"] = title
	}
	return ev
}

// truncateRunes 按字符数截断（UTF-8 安全）
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
