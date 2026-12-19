package repository

import (
	"context"
	"encoding/json"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
)

// AgentRepo 智能体仓储（agents + 三张挂载关系表）
type AgentRepo struct{ db *gorm.DB }

func NewAgentRepo(db *gorm.DB) *AgentRepo { return &AgentRepo{db: db} }

var ErrAgentNotFound = errs.NotFound("智能体不存在")

func (r *AgentRepo) ListAccessible(ctx context.Context, orgID, userID model.ID, deptChain []model.ID, seeAll bool) ([]model.Agent, error) {
	cond, args := resourceVisibleCond("agents", model.ResourceAgent, orgID, userID, deptChain, seeAll)
	var list []model.Agent
	err := dbFrom(ctx, r.db).
		Where("org_id = ?", orgID).
		Where("personal = ?", false). // 专属助理不进数字员工列表
		Where(cond, args...).
		Order("updated_at DESC").Find(&list).Error
	return list, err
}

func (r *AgentRepo) ListPublished(ctx context.Context, orgID model.ID) ([]model.Agent, error) {
	var list []model.Agent
	err := dbFrom(ctx, r.db).
		Where("org_id = ? AND status = ? AND personal = ?", orgID, model.AgentPublished, false).
		Order("updated_at DESC").Find(&list).Error
	return list, err
}

// GetPersonalByOwner 取该用户的专属助理 Agent；无则返回 nil（懒创建由调用方决定）
func (r *AgentRepo) GetPersonalByOwner(ctx context.Context, orgID, userID model.ID) (*model.Agent, error) {
	var a model.Agent
	err := dbFrom(ctx, r.db).
		Where("org_id = ? AND owner_user_id = ? AND personal = ?", orgID, userID, true).
		First(&a).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &a, nil
}

func (r *AgentRepo) GetByID(ctx context.Context, id, orgID model.ID) (*model.Agent, error) {
	var a model.Agent
	err := dbFrom(ctx, r.db).Where("id = ? AND org_id = ?", id, orgID).First(&a).Error
	if err != nil {
		return nil, translateNotFound(err, ErrAgentNotFound)
	}
	return &a, nil
}

func (r *AgentRepo) Create(ctx context.Context, a *model.Agent) error {
	return dbFrom(ctx, r.db).Create(a).Error
}

func (r *AgentRepo) Update(ctx context.Context, a *model.Agent) error {
	return dbFrom(ctx, r.db).Model(&model.Agent{}).Where("id = ?", a.ID).Updates(map[string]any{
		"name":          a.Name,
		"description":   a.Description,
		"system_prompt": a.SystemPrompt,
		"model_config":  a.ModelConfig,
		"builtin_tools": a.BuiltinTools,
		"status":        a.Status,
	}).Error
}

// SetBuiltinTools 只更新内置工具启用清单（助理存量回填用）
func (r *AgentRepo) SetBuiltinTools(ctx context.Context, id model.ID, tools []string) error {
	b, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	return dbFrom(ctx, r.db).Model(&model.Agent{}).
		Where("id = ?", id).Update("builtin_tools", model.JSONB(b)).Error
}

func (r *AgentRepo) Delete(ctx context.Context, id model.ID) error {
	db := dbFrom(ctx, r.db)
	// 挂载关系纯硬删，随属主清除
	for _, table := range []string{"agent_kbs", "agent_skills", "agent_mcps"} {
		if err := db.Exec("DELETE FROM "+table+" WHERE agent_id = ?", id).Error; err != nil {
			return err
		}
	}
	return db.Delete(&model.Agent{}, id).Error
}

// ReplaceKbs 全量覆盖 agent-知识库挂载
func (r *AgentRepo) ReplaceKbs(ctx context.Context, agentID model.ID, kbIDs []model.ID) error {
	db := dbFrom(ctx, r.db)
	if err := db.Where("agent_id = ?", agentID).Delete(&model.AgentKb{}).Error; err != nil {
		return err
	}
	if len(kbIDs) == 0 {
		return nil
	}
	rows := make([]model.AgentKb, 0, len(kbIDs))
	for _, id := range kbIDs {
		rows = append(rows, model.AgentKb{AgentID: agentID, KbID: id})
	}
	return db.Create(&rows).Error
}

func (r *AgentRepo) ReplaceSkills(ctx context.Context, agentID model.ID, skillIDs []model.ID) error {
	db := dbFrom(ctx, r.db)
	if err := db.Where("agent_id = ?", agentID).Delete(&model.AgentSkill{}).Error; err != nil {
		return err
	}
	if len(skillIDs) == 0 {
		return nil
	}
	rows := make([]model.AgentSkill, 0, len(skillIDs))
	for _, id := range skillIDs {
		rows = append(rows, model.AgentSkill{AgentID: agentID, SkillID: id})
	}
	return db.Create(&rows).Error
}

func (r *AgentRepo) ReplaceMcps(ctx context.Context, agentID model.ID, items []model.AgentMcp) error {
	db := dbFrom(ctx, r.db)
	if err := db.Where("agent_id = ?", agentID).Delete(&model.AgentMcp{}).Error; err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	for i := range items {
		items[i].AgentID = agentID
	}
	return db.Create(&items).Error
}

func (r *AgentRepo) ListKbIDs(ctx context.Context, agentID model.ID) ([]model.ID, error) {
	var ids []model.ID
	err := dbFrom(ctx, r.db).Model(&model.AgentKb{}).Where("agent_id = ?", agentID).
		Order("kb_id").Pluck("kb_id", &ids).Error
	return ids, err
}

func (r *AgentRepo) ListSkillIDs(ctx context.Context, agentID model.ID) ([]model.ID, error) {
	var ids []model.ID
	err := dbFrom(ctx, r.db).Model(&model.AgentSkill{}).Where("agent_id = ?", agentID).
		Order("skill_id").Pluck("skill_id", &ids).Error
	return ids, err
}

func (r *AgentRepo) ListMcps(ctx context.Context, agentID model.ID) ([]model.AgentMcp, error) {
	var list []model.AgentMcp
	err := dbFrom(ctx, r.db).Where("agent_id = ?", agentID).Order("mcp_id").Find(&list).Error
	return list, err
}

// DeleteKbBindings 资源删除/撤权后清理失效的知识库挂载
func (r *AgentRepo) DeleteKbBindings(ctx context.Context, resourceID model.ID) error {
	return dbFrom(ctx, r.db).Where("kb_id = ?", resourceID).Delete(&model.AgentKb{}).Error
}

func (r *AgentRepo) DeleteSkillBindings(ctx context.Context, resourceID model.ID) error {
	return dbFrom(ctx, r.db).Where("skill_id = ?", resourceID).Delete(&model.AgentSkill{}).Error
}

func (r *AgentRepo) DeleteMcpBindings(ctx context.Context, resourceID model.ID) error {
	return dbFrom(ctx, r.db).Where("mcp_id = ?", resourceID).Delete(&model.AgentMcp{}).Error
}
