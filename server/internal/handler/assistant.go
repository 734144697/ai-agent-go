package handler

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/resp"
	"ai-agent-go/server/internal/service"
)

/*
 * 助理接口：跨通道常驻助手的入口。
 * 连接流程（微信）：POST connect 置 connecting → worker 对账（≤2s）发起扫码并把二维码写库 →
 * 前端轮询 GET status 展示二维码 → 扫码确认后 worker 置 connected（token 持久化，重启免扫码）。
 */

// GetAssistantProfile 助理档案：agentId（设置弹窗复用 /agents/:id 系列接口）+ 微信通道状态
func (h *Handler) GetAssistantProfile(c *gin.Context) {
	userID, orgID, err := currentUserAndOrg(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	a, err := h.Assistant.EnsureAgent(c.Request.Context(), orgID, userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	wechat := gin.H{"status": model.ChannelDisconnected}
	if row, err := h.Assistant.Channels.GetByUserType(c.Request.Context(), userID, model.ChannelTypeWeChat); err == nil && row != nil {
		wechat = gin.H{"status": row.Status, "wxId": row.WxID, "error": row.Error}
	}
	resp.OK(c, gin.H{
		"agentId": idStr(a.ID),
		"name":    a.Name,
		"wechat":  wechat,
	})
}

// GetAssistantConversation 取（懒建）助理会话 id（前端 /chat?assistant=1 用）
func (h *Handler) GetAssistantConversation(c *gin.Context) {
	userID, orgID, err := currentUserAndOrg(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	conv, err := h.Assistant.EnsureConversation(c.Request.Context(), orgID, userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"id": idStr(conv.ID), "agentId": idPtrStr(conv.AgentID)})
}

// ResetAssistant 清空助理会话上下文（按钮入口；聊天指令走 ChatStream 内的识别）
func (h *Handler) ResetAssistant(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	if err := h.Assistant.Reset(c.Request.Context(), userID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// ConnectAssistantWeChat 发起微信扫码连接：置 connecting，worker 对账后写二维码（前端轮询 status）
func (h *Handler) ConnectAssistantWeChat(c *gin.Context) {
	userID, orgID, err := currentUserAndOrg(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	// 无绑定行则建（user_id+type 唯一，重复连接幂等覆盖）
	row, err := h.Assistant.Channels.GetByUserType(c.Request.Context(), userID, model.ChannelTypeWeChat)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	// 已连接：幂等直接成功（避免把 connecting 写回去，让 worker 误判为重新绑定）
	if row != nil && row.Status == model.ChannelConnected {
		resp.OK(c, nil)
		return
	}
	if row == nil {
		row = &model.AssistantChannel{OrgID: orgID, UserID: userID, Type: model.ChannelTypeWeChat}
	}
	row.Status = model.ChannelConnecting
	row.QRData = ""
	row.Error = ""
	if err := h.Assistant.Channels.Upsert(c.Request.Context(), row); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// AssistantWeChatStatus 微信通道状态（前端轮询：connecting 时带二维码）
func (h *Handler) AssistantWeChatStatus(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	row, err := h.Assistant.Channels.GetByUserType(c.Request.Context(), userID, model.ChannelTypeWeChat)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	if row == nil {
		resp.OK(c, gin.H{"status": model.ChannelDisconnected})
		return
	}
	resp.OK(c, gin.H{"status": row.Status, "qrData": row.QRData, "wxId": row.WxID, "error": row.Error})
}

// DisconnectAssistantWeChat 断开微信连接（worker 对账后停 bot + 清 token）
func (h *Handler) DisconnectAssistantWeChat(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	if err := h.Assistant.Channels.UpdateStatus(c.Request.Context(), userID, model.ChannelTypeWeChat,
		model.ChannelDisconnected, "", ""); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// ----- 企业默认绑定（org admin） -----

type assistantDefaultsReq struct {
	SkillIDs []string   `json:"skillIds"`
	Mcps     []mcpInput `json:"mcps"`
}

// mcpInput MCP 绑定输入（ID 对外字符串；service.AgentMcpItem 的 McpID 是雪花 string 序列化）
type mcpInput struct {
	McpID         string   `json:"mcpId"`
	ToolWhitelist []string `json:"toolWhitelist"`
}

// GetAssistantDefaults 读企业助理默认绑定
func (h *Handler) GetAssistantDefaults(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	d, err := h.Assistant.GetDefaults(c.Request.Context(), orgID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, d)
}

// SetAssistantDefaults 写企业助理默认绑定（新用户的助理懒建时继承）
func (h *Handler) SetAssistantDefaults(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req assistantDefaultsReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	d := &service.AssistantDefaults{Mcps: []service.AgentMcpItem{}}
	for _, s := range req.SkillIDs {
		if id, e := strconv.ParseInt(s, 10, 64); e == nil {
			d.SkillIDs = append(d.SkillIDs, id)
		}
	}
	for _, m := range req.Mcps {
		id, e := strconv.ParseInt(m.McpID, 10, 64)
		if e != nil {
			continue
		}
		d.Mcps = append(d.Mcps, service.AgentMcpItem{McpID: id, ToolWhitelist: m.ToolWhitelist})
	}
	if err := h.Assistant.SetDefaults(c.Request.Context(), orgID, d); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}
