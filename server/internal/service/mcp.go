package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"

	"ai-agent-go/server/internal/cryptox"
	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * MCP 服务：连接配置（transport/endpoint/凭证）+ 工具同步。
 * 凭证（headers/env）AES-GCM 加密后存 config.secret，出库只回脱敏视图；
 * 连接测试与工具同步走 mark3labs/mcp-go 客户端（http/sse/stdio 三种 transport）。
 */

type McpService struct {
	Mcps   repository.McpRepository
	Agents repository.AgentRepository
	Grants repository.GrantRepository
	Tx     repository.TxRunner
	Cipher *cryptox.Cipher
	Access *AccessService
	Audit  *AuditService
}

// McpConfig mcps.config jsonb 的结构（secret 字段为加密后的 JSON 字符串）
type McpConfig struct {
	Transport string   `json:"transport"` // http（streamable） | sse | stdio
	Endpoint  string   `json:"endpoint,omitempty"`
	Command   string   `json:"command,omitempty"` // stdio
	Args      []string `json:"args,omitempty"`    // stdio
	Secret    string   `json:"secret,omitempty"`  // 加密后的 {"headers":{},"env":{}}
}

type mcpSecret struct {
	Headers map[string]string `json:"headers,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

type McpReq struct {
	Name        string            `json:"name" binding:"required"`
	Description string            `json:"description"`
	Transport   string            `json:"transport" binding:"required"`
	Endpoint    string            `json:"endpoint"`
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	Headers     map[string]string `json:"headers"`
	Env         map[string]string `json:"env"`
	AdminOnly   bool              `json:"adminOnly"`
	Status      string            `json:"status"`
}

func (s *McpService) List(ctx context.Context, userID model.ID) ([]model.Mcp, error) {
	orgID, deptChain, isAdmin, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.Mcps.ListAccessible(ctx, orgID, userID, deptChain, isAdmin)
}

// GetSafe 详情（config 只回脱敏视图，不回密钥）
func (s *McpService) GetSafe(ctx context.Context, userID, id model.ID) (*McpSafeView, error) {
	m, err := s.mustMcp(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	cfg := parseMcpConfig(m.Config)
	secret := s.decryptSecret(cfg.Secret)
	return &McpSafeView{
		ID: m.ID, Name: m.Name, Description: m.Description,
		Transport: cfg.Transport, Endpoint: cfg.Endpoint, Command: cfg.Command, Args: cfg.Args,
		HeaderKeys: keysOf(secret.Headers), EnvKeys: keysOf(secret.Env),
		AdminOnly: m.AdminOnly, Status: m.Status, UpdatedAt: m.UpdatedAt.UnixMilli(),
	}, nil
}

// McpSafeView 对外展示视图（凭证只给键名，不给值）
type McpSafeView struct {
	ID          model.ID `json:"id,string"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Transport   string   `json:"transport"`
	Endpoint    string   `json:"endpoint"`
	Command     string   `json:"command,omitempty"`
	Args        []string `json:"args,omitempty"`
	HeaderKeys  []string `json:"headerKeys"`
	EnvKeys     []string `json:"envKeys"`
	AdminOnly   bool     `json:"adminOnly"`
	Status      string   `json:"status"`
	UpdatedAt   int64    `json:"updatedAt"`
}

func (s *McpService) Create(ctx context.Context, userID model.ID, req McpReq) (*model.Mcp, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	cfg, err := s.buildConfig(req)
	if err != nil {
		return nil, err
	}
	m := &model.Mcp{
		OrgID:       orgID,
		OwnerUserID: userID,
		Name:        req.Name,
		Description: req.Description,
		Config:      mustJSON(cfg),
		AdminOnly:   req.AdminOnly,
		Status:      "active",
	}
	if err := s.Mcps.Create(ctx, m); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "mcp.create", "mcp", m.ID, m.Name, map[string]string{"transport": cfg.Transport})
	return m, nil
}

// Update 更新连接配置（headers/env 未传时保留原值——键名保留语义，值不可回显）
func (s *McpService) Update(ctx context.Context, userID, id model.ID, req McpReq) (*model.Mcp, error) {
	m, err := s.mustMcp(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	oldCfg := parseMcpConfig(m.Config)
	if err := s.Access.RequireRole(ctx, model.ResourceMcp, m.ID, m.OrgID, m.OwnerUserID, userID, RankEditor); err != nil {
		return nil, err
	}
	cfg, err := s.buildConfig(req)
	if err != nil {
		return nil, err
	}
	if len(req.Headers) == 0 && len(req.Env) == 0 {
		cfg.Secret = oldCfg.Secret // 未提供则保留原凭证
	}
	m.Name = req.Name
	m.Description = req.Description
	m.Config = mustJSON(cfg)
	m.AdminOnly = req.AdminOnly
	if req.Status != "" {
		m.Status = req.Status
	}
	if err := s.Mcps.Update(ctx, m); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, m.OrgID, "mcp.update", "mcp", m.ID, m.Name, nil)
	return m, nil
}

func (s *McpService) Delete(ctx context.Context, userID, id model.ID) error {
	m, err := s.mustMcp(ctx, userID, id)
	if err != nil {
		return err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceMcp, m.ID, m.OrgID, m.OwnerUserID, userID, rankOwner); err != nil {
		return err
	}
	if err := s.Mcps.Delete(ctx, m.ID); err != nil {
		return err
	}
	cleanupCtx := context.WithoutCancel(ctx)
	_ = s.Agents.DeleteMcpBindings(cleanupCtx, m.ID)
	s.Audit.Record(ctx, m.OrgID, "mcp.delete", "mcp", m.ID, m.Name, nil)
	return nil
}

// Test 测试连接：握手并列出工具
func (s *McpService) Test(ctx context.Context, userID, id model.ID) (string, error) {
	m, err := s.mustMcp(ctx, userID, id)
	if err != nil {
		return "", err
	}
	cfg := parseMcpConfig(m.Config)
	secret := s.decryptSecret(cfg.Secret)
	ctx2, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	n, err := listToolsCount(ctx2, cfg, secret)
	if err != nil {
		return "", errs.BadRequest("连接失败: " + err.Error())
	}
	return fmt.Sprintf("连接成功，发现 %d 个工具", n), nil
}

// SyncTools 同步工具列表：整组硬删重建缓存（默认全部启用）
func (s *McpService) SyncTools(ctx context.Context, userID, id model.ID) ([]model.McpTool, error) {
	m, err := s.mustMcp(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceMcp, m.ID, m.OrgID, m.OwnerUserID, userID, RankEditor); err != nil {
		return nil, err
	}
	cfg := parseMcpConfig(m.Config)
	secret := s.decryptSecret(cfg.Secret)
	ctx2, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	tools, err := listTools(ctx2, cfg, secret)
	if err != nil {
		return nil, errs.BadRequest("同步失败: " + err.Error())
	}
	rows := make([]model.McpTool, 0, len(tools))
	now := time.Now()
	for _, t := range tools {
		schema, _ := json.Marshal(t.InputSchema)
		rows = append(rows, model.McpTool{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: model.JSONB(schema),
			Enabled:     true,
			SyncedAt:    now,
		})
	}
	if err := s.Mcps.ReplaceTools(ctx, m.ID, m.OrgID, rows); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, m.OrgID, "mcp.sync", "mcp", m.ID, m.Name, map[string]int{"tools": len(rows)})
	return s.Mcps.ListTools(ctx, m.ID)
}

// ListTools 列出缓存的工具
func (s *McpService) ListTools(ctx context.Context, userID, id model.ID) ([]model.McpTool, error) {
	m, err := s.mustMcp(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceMcp, m.ID, m.OrgID, m.OwnerUserID, userID, RankViewer); err != nil {
		return nil, err
	}
	return s.Mcps.ListTools(ctx, m.ID)
}

func (s *McpService) SetToolEnabled(ctx context.Context, userID, mcpID, toolID model.ID, enabled bool) error {
	m, err := s.mustMcp(ctx, userID, mcpID)
	if err != nil {
		return err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceMcp, m.ID, m.OrgID, m.OwnerUserID, userID, RankEditor); err != nil {
		return err
	}
	return s.Mcps.SetToolEnabled(ctx, toolID, m.OrgID, enabled)
}

// ----- 内部 -----

func (s *McpService) mustMcp(ctx context.Context, userID, id model.ID) (*model.Mcp, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	m, err := s.Mcps.GetByID(ctx, id, orgID)
	if err != nil {
		return nil, err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceMcp, m.ID, m.OrgID, m.OwnerUserID, userID, RankViewer); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *McpService) buildConfig(req McpReq) (McpConfig, error) {
	cfg := McpConfig{
		Transport: req.Transport,
		Endpoint:  strings.TrimSpace(req.Endpoint),
		Command:   strings.TrimSpace(req.Command),
		Args:      req.Args,
	}
	switch req.Transport {
	case "http", "sse":
		if cfg.Endpoint == "" {
			return cfg, errs.BadRequest("该类型需要填写接口地址")
		}
	case "stdio":
		if cfg.Command == "" {
			return cfg, errs.BadRequest("stdio 类型需要填写启动命令")
		}
	default:
		return cfg, errs.BadRequest("transport 仅支持 http / sse / stdio")
	}
	secret, err := s.Cipher.Encrypt(mustJSONString(mcpSecret{Headers: req.Headers, Env: req.Env}))
	if err != nil {
		return cfg, err
	}
	cfg.Secret = secret
	return cfg, nil
}

func (s *McpService) decryptSecret(enc string) mcpSecret {
	var out mcpSecret
	if enc == "" {
		return out
	}
	plain, err := s.Cipher.Decrypt(enc)
	if err != nil {
		return out
	}
	_ = json.Unmarshal([]byte(plain), &out)
	return out
}

func parseMcpConfig(raw model.JSONB) McpConfig {
	var cfg McpConfig
	if raw == "" {
		return cfg
	}
	_ = json.Unmarshal([]byte(raw), &cfg)
	if cfg.Transport == "" {
		cfg.Transport = "http"
	}
	return cfg
}

// ----- mcp-go 客户端封装 -----

// dial 建立连接并完成 MCP 握手（调用方负责 Close）
func dial(ctx context.Context, cfg McpConfig, secret mcpSecret) (*mcpclient.Client, error) {
	var c *mcpclient.Client
	var err error
	switch cfg.Transport {
	case "http":
		c, err = mcpclient.NewStreamableHttpClient(cfg.Endpoint, transport.WithHTTPHeaders(secret.Headers))
	case "sse":
		c, err = mcpclient.NewSSEMCPClient(cfg.Endpoint, mcpclient.WithHeaders(secret.Headers))
	case "stdio":
		envList := make([]string, 0, len(secret.Env))
		for k, v := range secret.Env {
			envList = append(envList, k+"="+v)
		}
		c, err = mcpclient.NewStdioMCPClient(cfg.Command, envList, cfg.Args...)
	default:
		return nil, fmt.Errorf("未知 transport: %s", cfg.Transport)
	}
	if err != nil {
		return nil, err
	}
	if err := c.Start(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	// MCP 协议握手（新协议 server/discover，旧服务器回退 initialize）
	initReq := mcp.InitializeRequest{}
	initReq.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initReq.Params.ClientInfo = mcp.Implementation{Name: "ai-agent-go", Version: "1.0.0"}
	if _, err := c.Initialize(ctx, initReq); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

/*
 * DialRuntime 运行时拨号：agent 执行时建立到 MCP server 的长连接
 * （区别于 Test/SyncTools 的短连接，由调用方持有并 Close）。
 * 供 worker 侧的 agent 运行时消费挂载的 MCP 工具。
 */
func (s *McpService) DialRuntime(ctx context.Context, m *model.Mcp) (*mcpclient.Client, error) {
	cfg := parseMcpConfig(m.Config)
	if cfg.Transport == "" {
		return nil, fmt.Errorf("MCP[%s] 缺少连接配置", m.Name)
	}
	if m.Status != "active" {
		return nil, fmt.Errorf("MCP[%s] 已停用", m.Name)
	}
	return dial(ctx, cfg, s.decryptSecret(cfg.Secret))
}

// listTools 连接并列出全部工具
func listTools(ctx context.Context, cfg McpConfig, secret mcpSecret) ([]mcp.Tool, error) {
	c, err := dial(ctx, cfg, secret)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	res, err := c.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		return nil, err
	}
	return res.Tools, nil
}

func listToolsCount(ctx context.Context, cfg McpConfig, secret mcpSecret) (int, error) {
	tools, err := listTools(ctx, cfg, secret)
	if err != nil {
		return 0, err
	}
	return len(tools), nil
}

func keysOf(m map[string]string) []string {
	if len(m) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func mustJSONString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
