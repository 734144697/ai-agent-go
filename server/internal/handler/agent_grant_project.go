package handler

import (
	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/resp"
	"ai-agent-go/server/internal/service"
)

// ---------- 智能体（数字员工） ----------

func (h *Handler) ListAgents(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	list, err := h.Agent.List(c.Request.Context(), userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	type item struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Description  string `json:"description"`
		SystemPrompt string `json:"systemPrompt"`
		ModelConfig  string `json:"modelConfig"`
		Status       string `json:"status"`
		OwnerID      string `json:"ownerId"`
		UpdatedAt    int64  `json:"updatedAt"`
	}
	out := make([]item, 0, len(list))
	for _, a := range list {
		out = append(out, item{
			ID: idStr(a.ID), Name: a.Name, Description: a.Description, SystemPrompt: a.SystemPrompt,
			ModelConfig: string(a.ModelConfig), Status: a.Status, OwnerID: idStr(a.OwnerUserID),
			UpdatedAt: a.UpdatedAt.UnixMilli(),
		})
	}
	resp.OK(c, out)
}

// ListPublishedAgents 已发布智能体（聊天页 agent 选择器数据源；不含 draft）
func (h *Handler) ListPublishedAgents(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	list, err := h.Agent.ListPublished(c.Request.Context(), userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	type item struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		UpdatedAt   int64  `json:"updatedAt"`
	}
	out := make([]item, 0, len(list))
	for _, a := range list {
		out = append(out, item{ID: idStr(a.ID), Name: a.Name, Description: a.Description, UpdatedAt: a.UpdatedAt.UnixMilli()})
	}
	resp.OK(c, out)
}

func (h *Handler) GetAgent(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("智能体 ID 缺失"))
		return
	}
	detail, err := h.Agent.Get(c.Request.Context(), userID, id.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	kbIDs := make([]string, 0, len(detail.KbIDs))
	for _, k := range detail.KbIDs {
		kbIDs = append(kbIDs, idStr(k))
	}
	skillIDs := make([]string, 0, len(detail.SkillIDs))
	for _, s := range detail.SkillIDs {
		skillIDs = append(skillIDs, idStr(s))
	}
	mcps := make([]gin.H, 0, len(detail.Mcps))
	for _, m := range detail.Mcps {
		mcps = append(mcps, gin.H{"mcpId": idStr(m.McpID), "toolWhitelist": m.ToolWhitelist})
	}
	resp.OK(c, gin.H{
		"agent":    detail.Agent,
		"kbIds":    kbIDs,
		"skillIds": skillIDs,
		"mcps":     mcps,
		"myRole":   detail.MyRole,
	})
}

func (h *Handler) CreateAgent(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.AgentReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("智能体名称不能为空"))
		return
	}
	a, err := h.Agent.Create(c.Request.Context(), userID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"id": idStr(a.ID)})
}

func (h *Handler) UpdateAgent(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("智能体 ID 缺失"))
		return
	}
	var req service.AgentReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	if _, err := h.Agent.Update(c.Request.Context(), userID, id.ID, req); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

func (h *Handler) DeleteAgent(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("智能体 ID 缺失"))
		return
	}
	if err := h.Agent.Delete(c.Request.Context(), userID, id.ID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

type setStatusBody struct {
	Status string `json:"status" binding:"required"`
}

func (h *Handler) SetAgentStatus(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("智能体 ID 缺失"))
		return
	}
	var req setStatusBody
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("状态缺失"))
		return
	}
	if err := h.Agent.SetStatus(c.Request.Context(), userID, id.ID, req.Status); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

func (h *Handler) UpdateAgentBindings(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("智能体 ID 缺失"))
		return
	}
	var req service.BindingsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	if err := h.Agent.UpdateBindings(c.Request.Context(), userID, id.ID, req); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// ---------- 资源协作授权 ----------

func (h *Handler) AddGrant(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.GrantReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	g, err := h.Grant.Add(c.Request.Context(), userID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"id": idStr(g.ID)})
}

type listGrantsReq struct {
	ResourceType string `form:"resourceType" binding:"required"`
	ResourceID   string `form:"resourceId" binding:"required"`
}

func (h *Handler) ListGrants(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req listGrantsReq
	if err := c.ShouldBindQuery(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	rid, err := parseID(req.ResourceID)
	if err != nil {
		resp.Handle(c, errs.BadRequest("资源 ID 非法"))
		return
	}
	list, err := h.Grant.List(c.Request.Context(), userID, req.ResourceType, rid)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, list)
}

func (h *Handler) RemoveGrant(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("授权 ID 缺失"))
		return
	}
	if err := h.Grant.Remove(c.Request.Context(), userID, id.ID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// ---------- 项目 ----------

func (h *Handler) ListProjects(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	list, err := h.Proj.List(c.Request.Context(), userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	type item struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		SortOrder   int    `json:"sortOrder"`
		LastActive  int64  `json:"lastActiveAt"`
		Archived    bool   `json:"archived"`
	}
	out := make([]item, 0, len(list))
	for _, p := range list {
		out = append(out, item{
			ID: idStr(p.ID), Name: p.Name, Description: p.Description, SortOrder: p.SortOrder,
			LastActive: timeMs(p.LastActiveAt), Archived: p.ArchivedAt != nil,
		})
	}
	resp.OK(c, out)
}

func (h *Handler) CreateProject(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.ProjectReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("项目名称不能为空"))
		return
	}
	p, err := h.Proj.Create(c.Request.Context(), userID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"id": idStr(p.ID), "name": p.Name})
}

func (h *Handler) UpdateProject(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("项目 ID 缺失"))
		return
	}
	var req service.ProjectReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	if _, err := h.Proj.Update(c.Request.Context(), userID, id.ID, req); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

func (h *Handler) DeleteProject(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("项目 ID 缺失"))
		return
	}
	if err := h.Proj.Delete(c.Request.Context(), userID, id.ID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}
