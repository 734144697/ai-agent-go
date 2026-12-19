package service

import (
	"context"
	"encoding/json"
	"strings"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * 助理服务：跨通道（网页 + 微信等）的常驻智能助手，每用户一份。
 *
 *   助理 = 隐藏 Agent（agents.personal=true，绑定技能/MCP/模型复用 agent 体系，
 *          ModelConfig 默认开启历史压缩=「记录快满自动压缩」）
 *        + 固定会话（conversations.kind='assistant'，网页与通道消息共汇于此）
 *        + 通道绑定（assistant_channels，扫码连接微信等外部 IM）
 *
 * 懒创建：首次访问（网页进助理页/微信首条消息）时建 agent + 会话，
 * 绑定继承 org_settings.assistant_defaults（管理员配的默认绑定）。
 * 用户后续调整：助理设置弹窗直接复用 PUT /agents/:id + /bindings（owner=本人）。
 */

// assistantDefaultPrompt 助理默认人设（用户可在设置里改 systemPrompt）
const assistantDefaultPrompt = "你是用户的智能助理，通过网页和微信等聊天工具与用户交流。" +
	"回答要简洁、直接解决用户的问题；需要查资料、写代码、处理文件时主动使用工具完成并给出结果。" +
	"通过微信等外部通道对话时，注意消息以纯文本送达，输出避免过长的表格与复杂排版。" +
	"用户需要定时/周期执行的事（如每天早上汇总、每周提醒），用 create_scheduled_task 等内置工具创建定时任务" +
	"（创建前先向用户复述执行计划确认）。"

// assistantDefaultBuiltinTools 助理默认启用的内置工具（agents.builtin_tools）
var assistantDefaultBuiltinTools = []string{
	"schedule_task", "browser_rpa", "web_search", "bid_writer",
	"copyright_docs", "contract_review",
}

// AssistantService 助理服务
type AssistantService struct {
	Agents   repository.AgentRepository
	Convs    repository.ConversationRepository
	Msgs     repository.MessageRepository
	Channels repository.AssistantChannelRepository
	Settings repository.OrgSettingRepository
	Skills   repository.SkillRepository
	Mcps     repository.McpRepository
}

// AssistantDefaults org 级助理默认绑定（org_settings.assistant_defaults 的 value）
type AssistantDefaults struct {
	SkillIDs model.IDs      `json:"skillIds"`
	Mcps     []AgentMcpItem `json:"mcps"`
}

// GetDefaults 读企业默认绑定（未配置返回空）
func (s *AssistantService) GetDefaults(ctx context.Context, orgID model.ID) (*AssistantDefaults, error) {
	row, err := s.Settings.Get(ctx, orgID, model.OrgSettingAssistantDefaults)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return &AssistantDefaults{}, nil
	}
	var d AssistantDefaults
	if err := json.Unmarshal([]byte(row.Value), &d); err != nil {
		return &AssistantDefaults{}, nil // 容错：坏数据当空配置
	}
	return &d, nil
}

// SetDefaults 写企业默认绑定（org admin 调用）
func (s *AssistantService) SetDefaults(ctx context.Context, orgID model.ID, d *AssistantDefaults) error {
	b, err := json.Marshal(d)
	if err != nil {
		return errs.BadRequest("默认绑定格式非法")
	}
	return s.Settings.Upsert(ctx, &model.OrgSetting{
		OrgID: orgID, Key: model.OrgSettingAssistantDefaults, Value: model.JSONB(b),
	})
}

// EnsureAgent 取（无则懒建）用户的专属助理 Agent
func (s *AssistantService) EnsureAgent(ctx context.Context, orgID, userID model.ID) (*model.Agent, error) {
	a, err := s.Agents.GetPersonalByOwner(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	if a != nil {
		// 存量回填：内置工具开关是后加的列，老助理行补上默认清单（幂等）
		if len(a.BuiltinToolList()) == 0 {
			if err := s.Agents.SetBuiltinTools(ctx, a.ID, assistantDefaultBuiltinTools); err != nil {
				logger.From(ctx).Warn("助理内置工具回填失败", "agentId", a.ID, "err", err)
			} else {
				a.BuiltinTools = builtinToolsJSON(assistantDefaultBuiltinTools)
			}
		}
		return a, nil
	}
	// 默认模型配置：开历史压缩（记录快满自动压缩），模型回退 org 默认
	cfg := AgentModelConfig{Compression: &AgentCompressionConfig{Enabled: true}}
	cfgJSON, _ := json.Marshal(cfg)
	a = &model.Agent{
		OrgID:        orgID,
		OwnerUserID:  userID,
		Name:         "助理",
		Description:  "跨网页与微信的常驻智能助理",
		SystemPrompt: assistantDefaultPrompt,
		ModelConfig:  model.JSONB(cfgJSON),
		BuiltinTools: builtinToolsJSON(assistantDefaultBuiltinTools),
		Status:       model.AgentPublished, // 运行时直接可用（不进选择器列表，personal 已过滤）
		Personal:     true,
	}
	if err := s.Agents.Create(ctx, a); err != nil {
		// 并发懒建撞唯一索引：重查拿已建的那份
		if existing, e := s.Agents.GetPersonalByOwner(ctx, orgID, userID); e == nil && existing != nil {
			return existing, nil
		}
		return nil, err
	}

	// 继承企业默认绑定（best-effort：逐项校验存在性，失败仅记日志不阻断）
	if d, e := s.GetDefaults(ctx, orgID); e == nil && (len(d.SkillIDs) > 0 || len(d.Mcps) > 0) {
		var skillIDs []model.ID
		for _, id := range d.SkillIDs {
			if _, err := s.Skills.GetByID(ctx, id, orgID); err == nil {
				skillIDs = append(skillIDs, id)
			}
		}
		var mcps []model.AgentMcp
		for _, m := range d.Mcps {
			if _, err := s.Mcps.GetByID(ctx, m.McpID, orgID); err == nil {
				mcps = append(mcps, model.AgentMcp{AgentID: a.ID, McpID: m.McpID})
			}
		}
		if len(skillIDs) > 0 {
			if err := s.Agents.ReplaceSkills(ctx, a.ID, skillIDs); err != nil {
				logger.From(ctx).Warn("助理默认技能绑定失败", "agentId", a.ID, "err", err)
			}
		}
		if len(mcps) > 0 {
			if err := s.Agents.ReplaceMcps(ctx, a.ID, mcps); err != nil {
				logger.From(ctx).Warn("助理默认 MCP 绑定失败", "agentId", a.ID, "err", err)
			}
		}
	}
	return a, nil
}

// EnsureConversation 取（无则懒建）用户的助理会话
func (s *AssistantService) EnsureConversation(ctx context.Context, orgID, userID model.ID) (*model.Conversation, error) {
	if conv, err := s.Convs.GetAssistantByUser(ctx, userID); err != nil {
		return nil, err
	} else if conv != nil {
		return conv, nil
	}
	a, err := s.EnsureAgent(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	conv := &model.Conversation{
		OrgID:          orgID,
		UserID:         userID,
		AgentID:        &a.ID,
		Title:          "助理",
		TitleGenerated: true, // 固定名，不走 AI 命名
		Kind:           model.ConvKindAssistant,
	}
	if err := s.Convs.Create(ctx, conv); err != nil {
		if existing, e := s.Convs.GetAssistantByUser(ctx, userID); e == nil && existing != nil {
			return existing, nil
		}
		return nil, err
	}
	return conv, nil
}

// Reset 清空助理会话上下文：物理清消息 + 清摘要（网页「清空上下文」按钮与聊天指令共用）
func (s *AssistantService) Reset(ctx context.Context, userID model.ID) error {
	conv, err := s.Convs.GetAssistantByUser(ctx, userID)
	if err != nil {
		return err
	}
	if conv == nil {
		return nil // 还没有助理会话：无事可清
	}
	if err := s.Msgs.DeleteByConversation(ctx, conv.ID); err != nil {
		return err
	}
	return s.Convs.SaveSummary(ctx, conv.ID, "", 0)
}

// TryReset 聊天入口的"清空上下文"指令识别与执行（ChatStream 调用）。
// 仅助理会话生效（普通会话照常走生成）；返回 true=已处理，调用方直接合成 done 结束流。
func (s *AssistantService) TryReset(ctx context.Context, userID, conversationID model.ID, content string) (bool, error) {
	if !IsResetCommand(content) {
		return false, nil
	}
	conv, err := s.Convs.GetOwned(ctx, conversationID, userID)
	if err != nil {
		return false, err
	}
	if conv.Kind != model.ConvKindAssistant {
		return false, nil
	}
	if err := s.Reset(ctx, userID); err != nil {
		return false, err
	}
	return true, nil
}

// IsResetCommand 是否"清空上下文"指令（网页与微信通道共用的识别逻辑）
func IsResetCommand(text string) bool {
	t := strings.TrimSpace(text)
	t = strings.Trim(t, "。，,！!？?/、")
	if len([]rune(t)) > 16 {
		return false // 指令很短；长文本必是正常聊天
	}
	if strings.HasPrefix(t, "/") {
		t = t[1:]
	}
	switch t {
	case "清空上下文", "清除上下文", "清空对话", "清除对话", "重置对话", "重置上下文", "重新开始", "新对话", "重置", "清空":
		return true
	}
	return false
}
