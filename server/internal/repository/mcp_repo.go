package repository

import (
	"context"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
)

// McpRepo MCP 连接仓储（mcps + mcp_tools）
type McpRepo struct{ db *gorm.DB }

func NewMcpRepo(db *gorm.DB) *McpRepo { return &McpRepo{db: db} }

var ErrMcpNotFound = errs.NotFound("MCP 连接不存在")

func (r *McpRepo) ListAccessible(ctx context.Context, orgID, userID model.ID, deptChain []model.ID, seeAll bool) ([]model.Mcp, error) {
	cond, args := resourceVisibleCond("mcps", model.ResourceMcp, orgID, userID, deptChain, seeAll)
	var list []model.Mcp
	err := dbFrom(ctx, r.db).
		Where("org_id = ?", orgID).
		Where(cond, args...).
		Order("updated_at DESC").Find(&list).Error
	return list, err
}

func (r *McpRepo) GetByID(ctx context.Context, id, orgID model.ID) (*model.Mcp, error) {
	var m model.Mcp
	err := dbFrom(ctx, r.db).Where("id = ? AND org_id = ?", id, orgID).First(&m).Error
	if err != nil {
		return nil, translateNotFound(err, ErrMcpNotFound)
	}
	return &m, nil
}

func (r *McpRepo) Create(ctx context.Context, m *model.Mcp) error {
	return dbFrom(ctx, r.db).Create(m).Error
}

func (r *McpRepo) Update(ctx context.Context, m *model.Mcp) error {
	return dbFrom(ctx, r.db).Model(&model.Mcp{}).Where("id = ?", m.ID).Updates(map[string]any{
		"name":        m.Name,
		"description": m.Description,
		"config":      m.Config,
		"admin_only":  m.AdminOnly,
		"status":      m.Status,
	}).Error
}

func (r *McpRepo) Delete(ctx context.Context, id model.ID) error {
	// 连接删除时工具缓存一并清掉
	if err := dbFrom(ctx, r.db).Where("mcp_id = ?", id).Delete(&model.McpTool{}).Error; err != nil {
		return err
	}
	return dbFrom(ctx, r.db).Delete(&model.Mcp{}, id).Error
}

// ReplaceTools 重同步：整组硬删重建（工具缓存可再生，见删除策略矩阵）
func (r *McpRepo) ReplaceTools(ctx context.Context, mcpID, orgID model.ID, tools []model.McpTool) error {
	db := dbFrom(ctx, r.db)
	if err := db.Where("mcp_id = ?", mcpID).Delete(&model.McpTool{}).Error; err != nil {
		return err
	}
	for i := range tools {
		tools[i].OrgID = orgID
		tools[i].McpID = mcpID
	}
	if len(tools) == 0 {
		return nil
	}
	return db.Create(&tools).Error
}

func (r *McpRepo) ListTools(ctx context.Context, mcpID model.ID) ([]model.McpTool, error) {
	var list []model.McpTool
	err := dbFrom(ctx, r.db).Where("mcp_id = ?", mcpID).Order("name").Find(&list).Error
	return list, err
}

func (r *McpRepo) SetToolEnabled(ctx context.Context, toolID, orgID model.ID, enabled bool) error {
	res := dbFrom(ctx, r.db).Model(&model.McpTool{}).
		Where("id = ? AND org_id = ?", toolID, orgID).
		Update("enabled", enabled)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errs.NotFound("工具不存在")
	}
	return nil
}
