package agent

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/bytedance/sonic"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"
	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"

	"ai-agent-go/server/internal/logger"
)

/*
 * mcptool.go：mark3labs/mcp-go 客户端 → eino 工具的薄适配。
 * 不用 eino-ext/components/tool/mcp：它锁定旧版 mcp-go（CallToolRequest 结构不兼容），
 * 自己适配 60 行且完全受控。工具调用走长连接 client（service.McpService.DialRuntime）。
 */

// MCPTools 把一条已握手的 MCP 连接转换为一批 eino 工具。
// whitelist 非空时只保留白名单内的工具（对应 agent_mcps.config.tools）。
// disabled 非空时跳过连接级停用的工具（对应 mcp_tools.enabled=false）。
func MCPTools(ctx context.Context, cli *mcpclient.Client, whitelist map[string]bool, disabled map[string]bool) ([]tool.BaseTool, error) {
	res, err := cli.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		return nil, fmt.Errorf("列出 MCP 工具失败: %w", err)
	}
	tools := make([]tool.BaseTool, 0, len(res.Tools))
	for _, t := range res.Tools {
		if len(whitelist) > 0 && !whitelist[t.Name] {
			continue
		}
		if disabled != nil && disabled[t.Name] {
			continue
		}
		et, err := mcpToolToEino(cli, t)
		if err != nil {
			logger.From(ctx).Warn("跳过无法转换的 MCP 工具", "tool", t.Name, "err", err)
			continue
		}
		tools = append(tools, et)
	}
	return tools, nil
}

// mcpToolToEino 单个 MCP 工具 → eino InvokableTool
func mcpToolToEino(cli *mcpclient.Client, t mcp.Tool) (tool.InvokableTool, error) {
	// InputSchema（JSON Schema）→ eino jsonschema → 参数定义
	raw, err := sonic.Marshal(t.InputSchema)
	if err != nil {
		return nil, err
	}
	js := &jsonschema.Schema{}
	if err := js.UnmarshalJSON(raw); err != nil {
		return nil, fmt.Errorf("工具 %s 的入参 Schema 解析失败: %w", t.Name, err)
	}

	info := &schema.ToolInfo{
		Name:        t.Name,
		Desc:        t.Description,
		ParamsOneOf: schema.NewParamsOneOfByJSONSchema(js),
	}
	return &mcpInvokableTool{cli: cli, name: t.Name, info: info}, nil
}

type mcpInvokableTool struct {
	cli  *mcpclient.Client
	name string
	info *schema.ToolInfo
}

func (t *mcpInvokableTool) Info(ctx context.Context) (*schema.ToolInfo, error) { return t.info, nil }

func (t *mcpInvokableTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	args := map[string]any{}
	if argumentsInJSON != "" {
		if err := json.Unmarshal([]byte(argumentsInJSON), &args); err != nil {
			return "", fmt.Errorf("工具 %s 入参解析失败: %w", t.name, err)
		}
	}
	req := mcp.CallToolRequest{}
	req.Params.Name = t.name
	req.Params.Arguments = args
	result, err := t.cli.CallTool(ctx, req)
	if err != nil {
		return "", fmt.Errorf("调用 MCP 工具 %s 失败: %w", t.name, err)
	}
	out, err := sonic.MarshalString(result)
	if err != nil {
		return "", err
	}
	if result.IsError {
		return "", fmt.Errorf("MCP 工具 %s 返回错误: %s", t.name, truncate(out, 2000))
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
