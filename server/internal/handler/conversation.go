package handler

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/resp"
)

type createReq struct {
	Title     string `json:"title"`
	ProjectID string `json:"projectId"`
	AgentID   string `json:"agentId"`
}

func (h *Handler) ListConversations(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	// ?projectId= 空缺=全部；"0"=仅快速会话（未分组）；其他=项目内
	var projectID *model.ID
	if v := c.Query("projectId"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			resp.Handle(c, errs.BadRequest("projectId 非法"))
			return
		}
		projectID = &id
	}
	list, err := h.Conversation.ListByProject(c.Request.Context(), userID, projectID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	type item struct {
		ID            string  `json:"id"`
		Title         string  `json:"title"`
		ProjectID     *string `json:"projectId,omitempty"`
		AgentID       *string `json:"agentId,omitempty"`
		Pinned        bool    `json:"pinned"`
		LastMessageAt int64   `json:"lastMessageAt"`
		UpdatedAt     int64   `json:"updatedAt"`
	}
	out := make([]item, 0, len(list))
	for _, conv := range list {
		out = append(out, item{
			ID:            idStr(conv.ID),
			Title:         conv.Title,
			ProjectID:     idPtrStr(conv.ProjectID),
			AgentID:       idPtrStr(conv.AgentID),
			Pinned:        conv.Pinned,
			LastMessageAt: timeMs(conv.LastMessageAt),
			UpdatedAt:     conv.UpdatedAt.UnixMilli(),
		})
	}
	resp.OK(c, out)
}

func (h *Handler) CreateConversation(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req createReq
	if err := c.ShouldBindJSON(&req); err != nil {
		req.Title = ""
	}
	if req.Title == "" {
		req.Title = "新会话"
	}
	var projectID, agentID *model.ID
	if v := req.ProjectID; v != "" && v != "0" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			resp.Handle(c, errs.BadRequest("projectId 非法"))
			return
		}
		projectID = &id
	}
	if req.AgentID != "" && req.AgentID != "0" {
		id, err := strconv.ParseInt(req.AgentID, 10, 64)
		if err != nil {
			resp.Handle(c, errs.BadRequest("agentId 非法"))
			return
		}
		agentID = &id
	}
	conv, err := h.Conversation.Create(c.Request.Context(), orgID, userID, req.Title, projectID, agentID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"id": idStr(conv.ID), "title": conv.Title, "projectId": idPtrStr(conv.ProjectID), "agentId": idPtrStr(conv.AgentID)})
}

type switchAgentReq struct {
	AgentID string `json:"agentId"` // 空/“0”=切回默认助手
}

// SwitchConversationAgent 切换会话的智能体（下一轮消息生效，历史保留）
func (h *Handler) SwitchConversationAgent(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var p idParam
	if err := c.ShouldBindUri(&p); err != nil {
		resp.Handle(c, errs.BadRequest("会话 ID 缺失"))
		return
	}
	var req switchAgentReq
	_ = c.ShouldBindJSON(&req) // 空 body 合法（切回默认助手）
	var agentID *model.ID
	if req.AgentID != "" && req.AgentID != "0" {
		id, err := strconv.ParseInt(req.AgentID, 10, 64)
		if err != nil {
			resp.Handle(c, errs.BadRequest("agentId 非法"))
			return
		}
		agentID = &id
	}
	if err := h.Conversation.SwitchAgent(c.Request.Context(), orgID, userID, p.ID, agentID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"agentId": idPtrStr(agentID)})
}

func (h *Handler) DeleteConversation(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req idParam
	if err := c.ShouldBindUri(&req); err != nil {
		resp.Handle(c, errs.BadRequest("会话 ID 缺失"))
		return
	}
	if err := h.Conversation.Delete(c.Request.Context(), userID, req.ID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

func (h *Handler) ListMessages(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req idParam
	if err := c.ShouldBindUri(&req); err != nil {
		resp.Handle(c, errs.BadRequest("会话 ID 缺失"))
		return
	}
	msgs, err := h.Conversation.Messages(c.Request.Context(), userID, req.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	// 附件批量联查（按消息分组）
	ids := make([]model.ID, 0, len(msgs))
	for _, m := range msgs {
		ids = append(ids, m.ID)
	}
	filesByMsg, err := h.Conversation.Msgs.ListFilesByMessages(c.Request.Context(), ids)
	if err != nil {
		filesByMsg = map[model.ID][]model.MessageFileView{} // 附件查失败不阻断列表
	}

	type item struct {
		ID        string                  `json:"id"`
		Role      string                  `json:"role"`
		Content   string                  `json:"content"`
		Process   json.RawMessage         `json:"process,omitempty"`   // 中间过程（思考段+工具段有序数组，还原完整过程）
		ToolCalls json.RawMessage         `json:"toolCalls,omitempty"` // 工具调用记录（旧格式，无 process 的历史消息回退用）
		Files     []model.MessageFileView `json:"files,omitempty"`     // 附件（用户上传 + AI 产物）
		CreatedAt int64                   `json:"createdAt"`
	}
	out := make([]item, 0, len(msgs))
	for _, m := range msgs {
		var tc, pc json.RawMessage
		if m.ToolCalls != "" {
			tc = json.RawMessage(m.ToolCalls)
		}
		if m.Process != "" {
			pc = json.RawMessage(m.Process)
		}
		files := filesByMsg[m.ID]
		if files == nil {
			files = []model.MessageFileView{}
		}
		out = append(out, item{
			ID: idStr(m.ID), Role: m.Role, Content: m.Content,
			Process: pc, ToolCalls: tc, Files: files, CreatedAt: m.CreatedAt.UnixMilli(),
		})
	}
	resp.OK(c, out)
}

func timeMs(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixMilli()
}
