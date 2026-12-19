package handler

import (
	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/resp"
)

type loginReq struct {
	Username string `json:"username" binding:"required"` // 账号：email 或存量用户名
	Password string `json:"password" binding:"required"`
}

func (h *Handler) Login(c *gin.Context) {
	var req loginReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("账号或密码不能为空"))
		return
	}
	token, user, err := h.Auth.Login(c.Request.Context(), req.Username, req.Password)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{
		"token": token,
		"user": gin.H{
			"id":    idStr(user.ID),
			"name":  user.Name,
			"email": user.Email,
		},
	})
}

func (h *Handler) Profile(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	info, err := h.Auth.Profile(c.Request.Context(), userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, info)
}

// Logout 无状态 JWT：客户端丢弃 token 即完成登出，这里只做确认响应
func (h *Handler) Logout(c *gin.Context) {
	resp.OK(c, nil)
}
