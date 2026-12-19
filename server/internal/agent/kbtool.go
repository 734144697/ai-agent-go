package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/service"
)

/*
 * kbtool.go：知识检索 → eino 工具（agent 运行时消费知识库的落点，ARCHITECTURE.md §7）。
 * search_knowledge 覆盖：用户的个人知识库（个人空间上传）+ 当前 agent 挂载的知识库。
 * 检索编排由 service.KbService.RetrieveForAgent 完成（含跨库分数合并），
 * agent 包只做薄适配——与 mcptool.go 同样的自制 InvokableTool 路数。
 */

// KbSearcher 知识检索的窄接口（service.KbService 实现；窄化避免 agent 依赖整个服务）
type KbSearcher interface {
	RetrieveForAgent(ctx context.Context, orgID, userID, agentID model.ID, query string, topK int) ([]service.AgentSearchHit, error)
}

// kbSearchArgs search_knowledge 入参
type kbSearchArgs struct {
	Query string `json:"query" jsonschema:"检索关键词或问题（用自然语言描述想查什么）"`
}

// NewKbSearchTool 构造 search_knowledge 工具；searcher 为 nil 时返回 nil（未装配知识检索面）。
// orgID/userID/agentID 是本轮对话的身份（个人库 ∪ agent 挂载库由此决定）。
func NewKbSearchTool(searcher KbSearcher, orgID, userID, agentID model.ID) tool.BaseTool {
	if searcher == nil {
		return nil
	}
	info := &schema.ToolInfo{
		Name: "search_knowledge",
		Desc: "检索知识库：用户的个人知识（个人空间上传的私有文档）与当前助手挂载的知识库。" +
			"回答涉及用户私有资料、团队知识库、上传文档内容的问题前，先用本工具检索；" +
			"检索不到就明确说明没有找到，不要编造。",
		ParamsOneOf: schema.NewParamsOneOfByJSONSchema(jsonschema.Reflect(kbSearchArgs{})),
	}
	return &kbSearchTool{searcher: searcher, orgID: orgID, userID: userID, agentID: agentID, info: info}
}

type kbSearchTool struct {
	searcher KbSearcher
	orgID    model.ID
	userID   model.ID
	agentID  model.ID
	info     *schema.ToolInfo
}

func (t *kbSearchTool) Info(ctx context.Context) (*schema.ToolInfo, error) { return t.info, nil }

func (t *kbSearchTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	args := kbSearchArgs{}
	if argumentsInJSON != "" {
		if err := json.Unmarshal([]byte(argumentsInJSON), &args); err != nil {
			return "", fmt.Errorf("search_knowledge 入参解析失败: %w", err)
		}
	}
	if strings.TrimSpace(args.Query) == "" {
		return "", fmt.Errorf("search_knowledge 的 query 不能为空")
	}
	hits, err := t.searcher.RetrieveForAgent(ctx, t.orgID, t.userID, t.agentID, args.Query, 5)
	if err != nil {
		return "", fmt.Errorf("知识检索失败: %w", err)
	}
	if len(hits) == 0 {
		return "未检索到相关内容。", nil
	}
	var b strings.Builder
	for i, h := range hits {
		fmt.Fprintf(&b, "【%d】来源：%s（相关度 %.2f）\n%s\n\n", i+1, orDash(h.DocName), h.Score, h.Content)
	}
	return b.String(), nil
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "未命名文档"
	}
	return s
}
