package handler

import (
	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/resp"
)

/*
 * 个人记忆接口：每用户一份 markdown 记忆文档 + 自动记忆开关。
 * AI 自动沉淀在 worker 侧对话收尾触发（service/memory.go Extract），此处只有读取/编辑/开关。
 */

type saveMemoryReq struct {
	Content string `json:"content"`
}

type memoryEnabledReq struct {
	Enabled bool `json:"enabled"`
}

// GetMemory 取记忆文档 {enabled, content}
func (h *Handler) GetMemory(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	doc, err := h.Memory.GetDoc(c.Request.Context(), userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, doc)
}

// SaveMemory 用户编辑保存记忆文档（全量覆盖），后台重建向量
func (h *Handler) SaveMemory(c *gin.Context) {
	userID, orgID, err := currentUserAndOrg(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req saveMemoryReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	if err := h.Memory.SaveDoc(c.Request.Context(), orgID, userID, req.Content); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// SetMemoryEnabled 切换自动记忆开关
func (h *Handler) SetMemoryEnabled(c *gin.Context) {
	userID, orgID, err := currentUserAndOrg(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req memoryEnabledReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, err)
		return
	}
	if err := h.Memory.SetEnabled(c.Request.Context(), orgID, userID, req.Enabled); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// currentUserAndOrg 当前用户与所属企业（个人空间接口几乎都要这两个身份）
func currentUserAndOrg(c *gin.Context) (userID, orgID int64, err error) {
	userID, err = middleware.CurrentUserID(c)
	if err != nil {
		return 0, 0, err
	}
	orgID, err = middleware.CurrentOrgID(c)
	if err != nil {
		return 0, 0, err
	}
	return userID, orgID, nil
}
