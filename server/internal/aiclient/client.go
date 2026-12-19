package aiclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

/*
 * aiclient：平台统一的模型 HTTP 客户端（管理域使用；对话流式仍走 internal/agent 的 eino）。
 *
 *   - chat / vlm / embedding：OpenAI 兼容格式。BaseURL 填到根（含 /v1），
 *     内部拼 /chat/completions、/embeddings；
 *   - rerank：通用重排格式（Jina/Cohere/SiliconFlow 兼容），BaseURL 填完整 endpoint，
 *     请求体 {model, query, documents: [string...], top_n}，
 *     响应 {results: [{index, relevance_score}]}；
 *   - vlm：chat 的多模态用法（content 里混排 text 与 image_url，图片用 data:URL 内联）。
 *
 * 每个实例对应一条 model_providers 配置；网络错误/限流做简单重试。
 */

const requestTimeout = 3 * time.Minute // 单请求上限（大文档 VLM OCR 可能较慢），可被 ctx 进一步收紧

// Config 一条模型配置的连接参数（service 层从 model_providers 解密后构造）
type Config struct {
	BaseURL string // chat/vlm/embedding：到 /v1 根；rerank：完整 endpoint
	APIKey  string
	Model   string
	Type    string // chat / vlm / embedding / rerank（取值同 model.ModelType*）
}

// Client OpenAI 兼容客户端
type Client struct {
	cfg  Config
	http *http.Client
}

// New 构造客户端
func New(cfg Config) *Client {
	return &Client{cfg: cfg, http: &http.Client{Timeout: requestTimeout}}
}

// ---------- 消息模型 ----------

// Part 一段内容：文本或图片（图片传 data:URL 或 https URL）
type Part struct {
	Type     string `json:"type"` // "text" | "image_url"
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"` // image_url 类型的值（data:URL 或远程 URL）
}

// Message 一条消息（多模态）。纯文本时 Content 只有一个 text Part。
type Message struct {
	Role    string `json:"role"`
	Content []Part `json:"content"`
}

// TextMessage 构造纯文本消息的快捷方式
func TextMessage(role, text string) Message {
	return Message{Role: role, Content: []Part{{Type: "text", Text: text}}}
}

// ImageMessage 构造"图片+提示词"消息（VLM OCR 用）
func ImageMessage(role, prompt, imageDataURL string) Message {
	return Message{Role: role, Content: []Part{
		{Type: "text", Text: prompt},
		{Type: "image_url", ImageURL: imageDataURL},
	}}
}

// ---------- chat / vlm ----------

// Chat 非流式对话，返回首个 choice 的文本。vlm 与 chat 同一接口（消息里带图即可）。
func (c *Client) Chat(ctx context.Context, messages []Message, temperature float64) (string, error) {
	body := map[string]any{
		"model":       c.cfg.Model,
		"messages":    messages,
		"temperature": temperature,
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error *apiError `json:"error"`
	}
	if err := c.post(ctx, c.cfg.BaseURL+"/chat/completions", body, &out); err != nil {
		return "", err
	}
	if out.Error != nil {
		return "", out.Error
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("aiclient: 模型未返回内容（%s）", c.cfg.Model)
	}
	return out.Choices[0].Message.Content, nil
}

// ChatJSON 要求模型返回 JSON 并解析到 out。兼容 ```json 代码围栏。
func (c *Client) ChatJSON(ctx context.Context, system, user string, out any) error {
	reply, err := c.Chat(ctx, []Message{
		TextMessage("system", system+"\n只输出 JSON，不要输出任何其他文字或代码围栏。"),
		TextMessage("user", user),
	}, 0.1)
	if err != nil {
		return err
	}
	return ParseJSONReply(reply, out)
}

// ---------- embedding ----------

// Embed 批量向量化。调用方负责控制批量大小（建议 ≤32 条，兼顾供应商限制与吞吐）。
func (c *Client) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	body := map[string]any{"model": c.cfg.Model, "input": texts}
	var out struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Error *apiError `json:"error"`
	}
	if err := c.post(ctx, c.cfg.BaseURL+"/embeddings", body, &out); err != nil {
		return nil, err
	}
	if out.Error != nil {
		return nil, out.Error
	}
	if len(out.Data) != len(texts) {
		return nil, fmt.Errorf("aiclient: embedding 返回数量不匹配（want %d got %d）", len(texts), len(out.Data))
	}
	vecs := make([][]float32, len(out.Data))
	for i, d := range out.Data {
		if len(d.Embedding) == 0 {
			return nil, fmt.Errorf("aiclient: embedding 返回空向量（第 %d 条）", i)
		}
		vecs[i] = d.Embedding
	}
	return vecs, nil
}

// ---------- rerank（通用格式） ----------

// RerankResult 单条重排结果
type RerankResult struct {
	Index int     `json:"index"` // 命中在入参 documents 中的下标
	Score float64 `json:"relevance_score"`
}

// Rerank 通用重排：POST {BaseURL}（完整 endpoint）。
// documents 传原文切片，返回按下标引用的重排结果（最多 topN 条）。
func (c *Client) Rerank(ctx context.Context, query string, documents []string, topN int) ([]RerankResult, error) {
	if len(documents) == 0 {
		return nil, nil
	}
	body := map[string]any{
		"model":     c.cfg.Model,
		"query":     query,
		"documents": documents,
		"top_n":     topN,
	}
	var out struct {
		Results []RerankResult `json:"results"`
		Error   *apiError      `json:"error"`
	}
	if err := c.post(ctx, c.cfg.BaseURL, body, &out); err != nil {
		return nil, err
	}
	if out.Error != nil {
		return nil, out.Error
	}
	return out.Results, nil
}

// ---------- 连通性测试 ----------

// Test 按类型做最小连通性测试，返回人类可读的结果描述（如 "向量维度 1024"）。
func (c *Client) Test(ctx context.Context) (string, error) {
	switch c.cfg.Type {
	case "embedding":
		vecs, err := c.Embed(ctx, []string{"ping"})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("连接成功，向量维度 %d", len(vecs[0])), nil
	case "rerank":
		res, err := c.Rerank(ctx, "ping", []string{"pong", "hello"}, 2)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("连接成功，返回 %d 条重排结果", len(res)), nil
	default: // chat / vlm
		reply, err := c.Chat(ctx, []Message{TextMessage("user", "回复：ok")}, 0)
		if err != nil {
			return "", err
		}
		if len(reply) > 50 {
			reply = reply[:50] + "…"
		}
		return "连接成功，模型回复：" + strings.TrimSpace(reply), nil
	}
}

// ---------- 内部 ----------

type apiError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

func (e *apiError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = e.Type
	}
	return fmt.Sprintf("aiclient: 模型接口错误: %s", msg)
}

// post 带鉴权与重试的 POST（429/5xx 重试一次）
func (c *Client) post(ctx context.Context, url string, body any, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if c.cfg.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("aiclient: 请求失败: %w", err)
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		_ = resp.Body.Close()
		if err != nil {
			lastErr = fmt.Errorf("aiclient: 读取响应失败: %w", err)
			continue
		}
		if resp.StatusCode >= 400 {
			// 供应商错误体里通常有 message，透传给排障
			var e struct {
				Error   *apiError `json:"error"`
				Message string    `json:"message"`
			}
			_ = json.Unmarshal(data, &e)
			msg := e.Message
			if e.Error != nil && e.Error.Message != "" {
				msg = e.Error.Message
			}
			if msg == "" {
				msg = string(data)
				if len(msg) > 200 {
					msg = msg[:200]
				}
			}
			lastErr = fmt.Errorf("aiclient: HTTP %d: %s", resp.StatusCode, msg)
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
				continue // 可重试错误
			}
			return lastErr
		}
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("aiclient: 响应解析失败: %w（前200字符: %s）", err, prefix(data, 200))
		}
		return nil
	}
	return lastErr
}

func prefix(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "…"
	}
	return string(b)
}

// ParseJSONReply 解析模型返回的 JSON（容忍 ```json 围栏与首尾杂字符）
func ParseJSONReply(reply string, out any) error {
	s := strings.TrimSpace(reply)
	if i := strings.Index(s, "```"); i >= 0 {
		rest := s[i+3:]
		if j := strings.Index(rest, "```"); j >= 0 {
			s = strings.TrimSpace(rest[:j])
			s = strings.TrimPrefix(s, "json")
		}
	}
	if i := strings.IndexByte(s, '{'); i > 0 {
		s = s[i:]
	}
	if j := strings.LastIndexByte(s, '}'); j >= 0 {
		s = s[:j+1]
	}
	if err := json.Unmarshal([]byte(s), out); err != nil {
		return fmt.Errorf("aiclient: 模型返回的不是合法 JSON: %w（前200字符: %s）", err, prefix([]byte(reply), 200))
	}
	return nil
}
