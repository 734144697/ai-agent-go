package service

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * 智能体（数字员工）服务：组装者——prompt + 模型 + 挂载 kb/skill/mcp。
 * 挂载约束（权限链闭合点）：只能挂"自己角色 ≥ viewer"的资源；
 * admin_only 的 MCP 仅企业管理员可挂载。
 */

type AgentService struct {
	Agents    repository.AgentRepository
	Kbs       repository.KbRepository
	Skills    repository.SkillRepository
	Mcps      repository.McpRepository
	Providers repository.ModelProviderRepository
	Tx        repository.TxRunner
	Access    *AccessService
	Audit     *AuditService
}

type AgentReq struct {
	Name         string          `json:"name" binding:"required"`
	Description  string          `json:"description"`
	SystemPrompt string          `json:"systemPrompt"`
	ModelConfig  json.RawMessage `json:"modelConfig"` // {"providerId":"...","temperature":0.7}
	// BuiltinTools 启用的内置工具名列表（nil=不改动/不启用；空数组=清空）
	BuiltinTools []string `json:"builtinTools,omitempty"`
}

// builtinToolsJSON 内置工具清单 → jsonb（空清单存 NULL）
func builtinToolsJSON(list []string) model.JSONB {
	if len(list) == 0 {
		return ""
	}
	b, err := json.Marshal(list)
	if err != nil {
		return ""
	}
	return model.JSONB(b)
}

// AgentModelConfig model_config jsonb 结构（providerId 为模型配置表 ID 字符串）
type AgentModelConfig struct {
	ProviderID  string  `json:"providerId,omitempty"`
	Temperature float64 `json:"temperature,omitempty"`
	// Compression 历史压缩设置（长对话自动摘要，同 Codex auto-compact）
	Compression *AgentCompressionConfig `json:"compression,omitempty"`
}

// AgentCompressionConfig 历史压缩配置：
// 上下文 token 超过 TriggerTokens 时，把较早的消息压缩成摘要（完整记录保留在沙箱转录文件中可回读）。
type AgentCompressionConfig struct {
	Enabled       bool `json:"enabled"`
	TriggerTokens int  `json:"triggerTokens,omitempty"` // 触发阈值（tokens），0=用全局默认 100k
}

// ParseAgentModelConfig 解析 model_config jsonb（worker 运行时用；空串返回零值）
func ParseAgentModelConfig(raw model.JSONB) AgentModelConfig {
	var cfg AgentModelConfig
	if raw == "" {
		return cfg
	}
	_ = json.Unmarshal([]byte(raw), &cfg)
	return cfg
}

// ParseMcpToolWhitelist 解析 agent_mcps.config 的工具白名单（{"tools":[...]}；空=全部）
func ParseMcpToolWhitelist(raw model.JSONB) map[string]bool {
	out := map[string]bool{}
	if raw == "" {
		return out
	}
	var cfg struct {
		Tools []string `json:"tools"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return out
	}
	for _, t := range cfg.Tools {
		out[t] = true
	}
	return out
}

func (s *AgentService) List(ctx context.Context, userID model.ID) ([]model.Agent, error) {
	orgID, deptChain, isAdmin, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.Agents.ListAccessible(ctx, orgID, userID, deptChain, isAdmin)
}

// ListPublished 已发布智能体（会话创建时的选择器）
func (s *AgentService) ListPublished(ctx context.Context, userID model.ID) ([]model.Agent, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.Agents.ListPublished(ctx, orgID)
}

// AgentDetail 详情 + 挂载回显
type AgentDetail struct {
	Agent    model.Agent    `json:"agent"`
	KbIDs    model.IDs      `json:"kbIds"`
	SkillIDs model.IDs      `json:"skillIds"`
	Mcps     []AgentMcpItem `json:"mcps"`
	MyRole   int            `json:"myRole"` // 当前用户角色等级 1viewer/2editor/3owner
}

type AgentMcpItem struct {
	McpID         model.ID `json:"mcpId,string"`
	ToolWhitelist []string `json:"toolWhitelist,omitempty"` // 空=该连接全部启用工具
}

func (s *AgentService) Get(ctx context.Context, userID, id model.ID) (*AgentDetail, error) {
	a, err := s.mustAgent(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	rank, err := s.Access.ResourceRole(ctx, model.ResourceAgent, a.ID, a.OrgID, a.OwnerUserID, userID)
	if err != nil {
		return nil, err
	}
	kbIDs, err := s.Agents.ListKbIDs(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	skillIDs, err := s.Agents.ListSkillIDs(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	mcpRows, err := s.Agents.ListMcps(ctx, a.ID)
	if err != nil {
		return nil, err
	}
	mcps := make([]AgentMcpItem, 0, len(mcpRows))
	for _, m := range mcpRows {
		item := AgentMcpItem{McpID: m.McpID}
		if m.Config != "" {
			var cfg struct {
				Tools []string `json:"tools"`
			}
			_ = json.Unmarshal([]byte(m.Config), &cfg)
			item.ToolWhitelist = cfg.Tools
		}
		mcps = append(mcps, item)
	}
	return &AgentDetail{Agent: *a, KbIDs: kbIDs, SkillIDs: skillIDs, Mcps: mcps, MyRole: rank}, nil
}

func (s *AgentService) Create(ctx context.Context, userID model.ID, req AgentReq) (*model.Agent, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	modelCfg, err := s.normalizeModelConfig(ctx, orgID, req.ModelConfig)
	if err != nil {
		return nil, err
	}
	a := &model.Agent{
		OrgID:        orgID,
		OwnerUserID:  userID,
		Name:         req.Name,
		Description:  req.Description,
		SystemPrompt: req.SystemPrompt,
		ModelConfig:  modelCfg,
		BuiltinTools: builtinToolsJSON(req.BuiltinTools),
		Status:       model.AgentDraft,
	}
	if err := s.Agents.Create(ctx, a); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "agent.create", "agent", a.ID, a.Name, nil)
	return a, nil
}

func (s *AgentService) Update(ctx context.Context, userID, id model.ID, req AgentReq) (*model.Agent, error) {
	a, err := s.mustAgent(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceAgent, a.ID, a.OrgID, a.OwnerUserID, userID, RankEditor); err != nil {
		return nil, err
	}
	modelCfg, err := s.normalizeModelConfig(ctx, a.OrgID, req.ModelConfig)
	if err != nil {
		return nil, err
	}
	a.Name = req.Name
	a.Description = req.Description
	a.SystemPrompt = req.SystemPrompt
	a.ModelConfig = modelCfg
	if req.BuiltinTools != nil {
		a.BuiltinTools = builtinToolsJSON(req.BuiltinTools)
	}
	if err := s.Agents.Update(ctx, a); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, a.OrgID, "agent.update", "agent", a.ID, a.Name, nil)
	return a, nil
}

func (s *AgentService) Delete(ctx context.Context, userID, id model.ID) error {
	a, err := s.mustAgent(ctx, userID, id)
	if err != nil {
		return err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceAgent, a.ID, a.OrgID, a.OwnerUserID, userID, rankOwner); err != nil {
		return err
	}
	if err := s.Agents.Delete(ctx, a.ID); err != nil {
		return err
	}
	s.Audit.Record(ctx, a.OrgID, "agent.delete", "agent", a.ID, a.Name, nil)
	return nil
}

// SetStatus 发布/下线（editor 即可发布）
func (s *AgentService) SetStatus(ctx context.Context, userID, id model.ID, status string) error {
	if status != model.AgentDraft && status != model.AgentPublished {
		return errs.BadRequest("非法状态")
	}
	a, err := s.mustAgent(ctx, userID, id)
	if err != nil {
		return err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceAgent, a.ID, a.OrgID, a.OwnerUserID, userID, RankEditor); err != nil {
		return err
	}
	a.Status = status
	if err := s.Agents.Update(ctx, a); err != nil {
		return err
	}
	s.Audit.Record(ctx, a.OrgID, "agent.status", "agent", a.ID, a.Name, map[string]string{"status": status})
	return nil
}

type BindingsReq struct {
	KbIDs    model.IDs      `json:"kbIds"`
	SkillIDs model.IDs      `json:"skillIds"`
	Mcps     []AgentMcpItem `json:"mcps"`
}

// UpdateBindings 全量覆盖挂载（逐个校验权限链闭合点；事务内替换）
func (s *AgentService) UpdateBindings(ctx context.Context, userID, id model.ID, req BindingsReq) error {
	a, err := s.mustAgent(ctx, userID, id)
	if err != nil {
		return err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceAgent, a.ID, a.OrgID, a.OwnerUserID, userID, RankEditor); err != nil {
		return err
	}
	_, _, isAdmin, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return err
	}

	// 校验：只能挂自己角色 ≥ viewer 的资源（权限链闭合点）
	for _, kbID := range req.KbIDs {
		kb, err := s.Kbs.GetByID(ctx, kbID, a.OrgID)
		if err != nil {
			return errs.BadRequest("知识库不存在: " + strconv.FormatInt(kbID, 10))
		}
		if err := s.Access.RequireRole(ctx, model.ResourceKb, kb.ID, kb.OrgID, kb.OwnerUserID, userID, RankViewer); err != nil {
			return errs.Forbidden("无权挂载知识库：" + kb.Name)
		}
	}
	for _, skID := range req.SkillIDs {
		sk, err := s.Skills.GetByID(ctx, skID, a.OrgID)
		if err != nil {
			return errs.BadRequest("技能不存在: " + strconv.FormatInt(skID, 10))
		}
		if err := s.Access.RequireRole(ctx, model.ResourceSkill, sk.ID, sk.OrgID, sk.OwnerUserID, userID, RankViewer); err != nil {
			return errs.Forbidden("无权挂载技能：" + sk.Name)
		}
	}
	mcpItems := make([]model.AgentMcp, 0, len(req.Mcps))
	for _, m := range req.Mcps {
		mc, err := s.Mcps.GetByID(ctx, m.McpID, a.OrgID)
		if err != nil {
			return errs.BadRequest("MCP 连接不存在: " + strconv.FormatInt(m.McpID, 10))
		}
		if mc.AdminOnly && !isAdmin {
			return errs.Forbidden("敏感 MCP 连接仅企业管理员可挂载：" + mc.Name)
		}
		if err := s.Access.RequireRole(ctx, model.ResourceMcp, mc.ID, mc.OrgID, mc.OwnerUserID, userID, RankViewer); err != nil {
			return errs.Forbidden("无权挂载 MCP：" + mc.Name)
		}
		cfg := ""
		if len(m.ToolWhitelist) > 0 {
			cfg = mustJSONString(map[string]any{"tools": m.ToolWhitelist})
		}
		mcpItems = append(mcpItems, model.AgentMcp{McpID: m.McpID, Config: model.JSONB(cfg)})
	}

	err = s.Tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.Agents.ReplaceKbs(ctx, a.ID, req.KbIDs); err != nil {
			return err
		}
		if err := s.Agents.ReplaceSkills(ctx, a.ID, req.SkillIDs); err != nil {
			return err
		}
		return s.Agents.ReplaceMcps(ctx, a.ID, mcpItems)
	})
	if err != nil {
		return err
	}
	s.Audit.Record(ctx, a.OrgID, "agent.bindings", "agent", a.ID, a.Name, map[string]int{
		"kbs": len(req.KbIDs), "skills": len(req.SkillIDs), "mcps": len(req.Mcps),
	})
	return nil
}

func (s *AgentService) mustAgent(ctx context.Context, userID, id model.ID) (*model.Agent, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	a, err := s.Agents.GetByID(ctx, id, orgID)
	if err != nil {
		return nil, err
	}
	if err := s.Access.RequireRole(ctx, model.ResourceAgent, a.ID, a.OrgID, a.OwnerUserID, userID, RankViewer); err != nil {
		return nil, err
	}
	return a, nil
}

// normalizeModelConfig 模型配置归一化 + 校验：
// 兼容对象形态 {"providerId":...} 与字符串形态 "{\"providerId\":...}"（前端 JSON.stringify 习惯），
// 统一归一化为对象落库；providerId 存在时校验为 chat 类型（空=用平台默认）。
// 返回空串表示无配置。
func (s *AgentService) normalizeModelConfig(ctx context.Context, orgID model.ID, raw json.RawMessage) (model.JSONB, error) {
	if len(raw) == 0 || string(raw) == "null" || strings.TrimSpace(string(raw)) == `""` {
		return "", nil
	}
	var cfg AgentModelConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		// 尝试字符串形态（内容再解一次）
		var strForm string
		if err2 := json.Unmarshal(raw, &strForm); err2 != nil {
			return "", errs.BadRequest("模型配置格式非法")
		}
		if strings.TrimSpace(strForm) == "" {
			return "", nil
		}
		if err3 := json.Unmarshal([]byte(strForm), &cfg); err3 != nil {
			return "", errs.BadRequest("模型配置格式非法")
		}
	}
	if cfg.ProviderID == "" && cfg.Temperature == 0 && cfg.Compression == nil {
		return "", nil
	}
	if cfg.ProviderID != "" {
		pid, err := strconv.ParseInt(cfg.ProviderID, 10, 64)
		if err != nil {
			return "", errs.BadRequest("模型配置 ID 非法")
		}
		p, err := s.Providers.GetByID(ctx, pid, orgID)
		if err != nil {
			return "", errs.BadRequest("所选模型配置不存在")
		}
		if p.ModelType != model.ModelTypeChat {
			return "", errs.BadRequest("智能体只能挂载 chat 类型模型")
		}
	}
	b, _ := json.Marshal(cfg)
	return model.JSONB(b), nil
}
