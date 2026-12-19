package handler

import (
	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/resp"
	"ai-agent-go/server/internal/service"
)

// ---------- 技能 ----------

func (h *Handler) ListSkills(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	list, err := h.Skill.List(c.Request.Context(), userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	type item struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		HasZip      bool   `json:"hasZip"`
		EntryDir    string `json:"entryDir"`
		FileCount   int    `json:"fileCount"`
		Status      string `json:"status"`
		OwnerID     string `json:"ownerId"`
		UpdatedAt   int64  `json:"updatedAt"`
	}
	out := make([]item, 0, len(list))
	for _, s := range list {
		out = append(out, item{
			ID: idStr(s.ID), Name: s.Name, Description: s.Description,
			HasZip: s.FileID != nil, EntryDir: s.EntryDir, FileCount: s.FileCount,
			Status: s.Status, OwnerID: idStr(s.OwnerUserID), UpdatedAt: s.UpdatedAt.UnixMilli(),
		})
	}
	resp.OK(c, out)
}

func (h *Handler) GetSkill(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("技能 ID 缺失"))
		return
	}
	s, err := h.Skill.Get(c.Request.Context(), userID, id.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, s)
}

func (h *Handler) CreateSkill(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.SkillReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("技能名称不能为空"))
		return
	}
	s, err := h.Skill.Create(c.Request.Context(), userID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"id": idStr(s.ID)})
}

func (h *Handler) UpdateSkill(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("技能 ID 缺失"))
		return
	}
	var req service.SkillReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	if _, err := h.Skill.Update(c.Request.Context(), userID, id.ID, req); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// UploadSkill 上传技能 zip（解析 SKILL.md → 入库 → 解压到沙箱目录）
func (h *Handler) UploadSkill(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	fh, err := c.FormFile("file")
	if err != nil {
		resp.Handle(c, errs.BadRequest("缺少 zip 文件"))
		return
	}
	src, err := fh.Open()
	if err != nil {
		resp.Handle(c, errs.BadRequest("读取文件失败"))
		return
	}
	defer src.Close()
	s, err := h.Skill.Upload(c.Request.Context(), userID, fh.Filename, fh.Size, src)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{
		"id": idStr(s.ID), "name": s.Name, "description": s.Description,
		"entryDir": s.EntryDir, "fileCount": s.FileCount,
	})
}

func (h *Handler) DeleteSkill(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("技能 ID 缺失"))
		return
	}
	if err := h.Skill.Delete(c.Request.Context(), userID, id.ID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// ---------- MCP ----------

func (h *Handler) ListMcps(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	list, err := h.Mcp.List(c.Request.Context(), userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	type item struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		AdminOnly   bool   `json:"adminOnly"`
		Status      string `json:"status"`
		OwnerID     string `json:"ownerId"`
		UpdatedAt   int64  `json:"updatedAt"`
	}
	out := make([]item, 0, len(list))
	for _, m := range list {
		out = append(out, item{
			ID: idStr(m.ID), Name: m.Name, Description: m.Description,
			AdminOnly: m.AdminOnly, Status: m.Status, OwnerID: idStr(m.OwnerUserID),
			UpdatedAt: m.UpdatedAt.UnixMilli(),
		})
	}
	resp.OK(c, out)
}

func (h *Handler) GetMcp(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("MCP ID 缺失"))
		return
	}
	m, err := h.Mcp.GetSafe(c.Request.Context(), userID, id.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, m)
}

func (h *Handler) CreateMcp(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.McpReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	m, err := h.Mcp.Create(c.Request.Context(), userID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"id": idStr(m.ID)})
}

func (h *Handler) UpdateMcp(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("MCP ID 缺失"))
		return
	}
	var req service.McpReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	if _, err := h.Mcp.Update(c.Request.Context(), userID, id.ID, req); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

func (h *Handler) DeleteMcp(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("MCP ID 缺失"))
		return
	}
	if err := h.Mcp.Delete(c.Request.Context(), userID, id.ID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

func (h *Handler) TestMcp(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("MCP ID 缺失"))
		return
	}
	msg, err := h.Mcp.Test(c.Request.Context(), userID, id.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"message": msg})
}

func (h *Handler) SyncMcpTools(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("MCP ID 缺失"))
		return
	}
	tools, err := h.Mcp.SyncTools(c.Request.Context(), userID, id.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, tools)
}

func (h *Handler) ListMcpTools(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("MCP ID 缺失"))
		return
	}
	tools, err := h.Mcp.ListTools(c.Request.Context(), userID, id.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, tools)
}

type toolEnabledReq struct {
	Enabled bool `json:"enabled"`
}

func (h *Handler) SetMcpToolEnabled(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("MCP ID 缺失"))
		return
	}
	toolID, err := parseIDParam(c, "toolId")
	if err != nil {
		resp.Handle(c, errs.BadRequest("工具 ID 缺失"))
		return
	}
	var req toolEnabledReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数缺失"))
		return
	}
	if err := h.Mcp.SetToolEnabled(c.Request.Context(), userID, id.ID, toolID, req.Enabled); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}
