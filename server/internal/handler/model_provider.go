package handler

import (
	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/resp"
	"ai-agent-go/server/internal/service"
)

// ---------- 模型配置 ----------

func (h *Handler) ListModelProviders(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	list, err := h.Model.List(c.Request.Context(), orgID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	// api_key 永不出库（json:"-"），补 hasKey 与 hasParams 供前端
	type item struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		ModelType string `json:"modelType"`
		BaseURL   string `json:"baseUrl"`
		ModelName string `json:"modelName"`
		Params    string `json:"params"`
		IsDefault bool   `json:"isDefault"`
		Status    string `json:"status"`
		HasKey    bool   `json:"hasKey"`
	}
	out := make([]item, 0, len(list))
	for _, p := range list {
		out = append(out, item{
			ID: idStr(p.ID), Name: p.Name, ModelType: p.ModelType, BaseURL: p.BaseURL,
			ModelName: p.ModelName, Params: string(p.Params), IsDefault: p.IsDefault,
			Status: p.Status, HasKey: p.APIKey != "",
		})
	}
	resp.OK(c, out)
}

func (h *Handler) CreateModelProvider(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.ProviderReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	p, err := h.Model.Create(c.Request.Context(), orgID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"id": idStr(p.ID)})
}

func (h *Handler) UpdateModelProvider(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("配置 ID 缺失"))
		return
	}
	var req service.ProviderReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	if _, err := h.Model.Update(c.Request.Context(), orgID, id.ID, req); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

func (h *Handler) DeleteModelProvider(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("配置 ID 缺失"))
		return
	}
	if err := h.Model.Delete(c.Request.Context(), orgID, id.ID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

type setDefaultReq struct {
	IsDefault bool `json:"isDefault"`
}

func (h *Handler) SetDefaultModelProvider(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("配置 ID 缺失"))
		return
	}
	var req setDefaultReq
	_ = c.ShouldBindJSON(&req)
	if err := h.Model.SetDefault(c.Request.Context(), orgID, id.ID, req.IsDefault); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

func (h *Handler) TestModelProvider(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("配置 ID 缺失"))
		return
	}
	msg, err := h.Model.Test(c.Request.Context(), orgID, id.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"message": msg})
}
