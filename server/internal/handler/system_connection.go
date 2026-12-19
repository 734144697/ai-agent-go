package handler

import (
	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/resp"
	"ai-agent-go/server/internal/service"
)

/*
 * 系统连接接口：用户登记外部系统的登录入口（网址 + 账号密码），
 * 聊天中 AI 经 browser_* 内置工具用它登录目标系统取数/操作。
 * 密码密文落库、DTO 永不回明文（service 层保证）。
 */

// ListSystemConnections 用户的全部系统连接
func (h *Handler) ListSystemConnections(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	list, err := h.Connections.List(c.Request.Context(), userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"items": list})
}

// CreateSystemConnection 新建
func (h *Handler) CreateSystemConnection(c *gin.Context) {
	orgID, userID, err := currentUserAndOrg(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.ConnReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	conn, err := h.Connections.Create(c.Request.Context(), orgID, userID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"connection": conn})
}

// UpdateSystemConnection 编辑（密码留空=保留原密码）
func (h *Handler) UpdateSystemConnection(c *gin.Context) {
	orgID, userID, err := currentUserAndOrg(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	id, ok := parseSchedID(c) // 同样的雪花 ID 解析逻辑
	if !ok {
		return
	}
	var req service.ConnReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	conn, err := h.Connections.Update(c.Request.Context(), orgID, userID, id, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"connection": conn})
}

// DeleteSystemConnection 删除（软删）
func (h *Handler) DeleteSystemConnection(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	id, ok := parseSchedID(c)
	if !ok {
		return
	}
	if err := h.Connections.Delete(c.Request.Context(), userID, id); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{})
}
