package handler

import (
	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/resp"
	"ai-agent-go/server/internal/service"
)

// ---------- 部门 ----------

func (h *Handler) DeptTree(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	tree, err := h.Dept.Tree(c.Request.Context(), orgID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, tree)
}

func (h *Handler) CreateDept(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.DeptReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("部门名称不能为空"))
		return
	}
	d, err := h.Dept.Create(c.Request.Context(), orgID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, d)
}

func (h *Handler) UpdateDept(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.DeptReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("部门名称不能为空"))
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("部门 ID 缺失"))
		return
	}
	d, err := h.Dept.Update(c.Request.Context(), orgID, id.ID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, d)
}

type setStatusReq struct {
	Status string `json:"status" binding:"required"`
}

func (h *Handler) DeleteDept(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("部门 ID 缺失"))
		return
	}
	if err := h.Dept.Delete(c.Request.Context(), orgID, id.ID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// ---------- 角色 ----------

func (h *Handler) ListRoles(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	list, err := h.Role.List(c.Request.Context(), orgID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, list)
}

func (h *Handler) CreateRole(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.RoleReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	r, err := h.Role.Create(c.Request.Context(), orgID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, r)
}

func (h *Handler) UpdateRole(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.RoleReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("角色 ID 缺失"))
		return
	}
	r, err := h.Role.Update(c.Request.Context(), orgID, id.ID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, r)
}

func (h *Handler) DeleteRole(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("角色 ID 缺失"))
		return
	}
	if err := h.Role.Delete(c.Request.Context(), orgID, id.ID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// ListUserRoles 用户绑定的角色（编辑回显）
func (h *Handler) ListUserRoles(c *gin.Context) {
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("用户 ID 缺失"))
		return
	}
	ids, err := h.Role.ListUserRoles(c.Request.Context(), id.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	out := make([]string, 0, len(ids))
	for _, r := range ids {
		out = append(out, idStr(r))
	}
	resp.OK(c, out)
}

// ---------- 用户 ----------

func (h *Handler) ListUsers(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	list, err := h.User.List(c.Request.Context(), orgID, c.Query("keyword"))
	if err != nil {
		resp.Handle(c, err)
		return
	}
	type item struct {
		ID         string  `json:"id"`
		Email      string  `json:"email"`
		Name       string  `json:"name"`
		Phone      string  `json:"phone"`
		JobTitle   string  `json:"jobTitle"`
		EmployeeNo string  `json:"employeeNo"`
		DeptID     *string `json:"deptId,omitempty"`
		IsOrgAdmin bool    `json:"isOrgAdmin"`
		Status     string  `json:"status"`
		LastLogin  int64   `json:"lastLoginAt"`
	}
	out := make([]item, 0, len(list))
	for _, u := range list {
		out = append(out, item{
			ID:         idStr(u.ID),
			Email:      u.Email,
			Name:       u.Name,
			Phone:      u.Phone,
			JobTitle:   u.JobTitle,
			EmployeeNo: u.EmployeeNo,
			DeptID:     idPtrStr(u.DeptID),
			IsOrgAdmin: u.IsOrgAdmin,
			Status:     u.Status,
			LastLogin:  timeMs(u.LastLoginAt),
		})
	}
	resp.OK(c, out)
}

// UserOptions 轻量选项（部门负责人/授权对象选择器）
func (h *Handler) UserOptions(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	list, err := h.User.Options(c.Request.Context(), orgID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	type item struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	out := make([]item, 0, len(list))
	for _, u := range list {
		out = append(out, item{ID: idStr(u.ID), Name: u.Name, Email: u.Email})
	}
	resp.OK(c, out)
}

func (h *Handler) CreateUser(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.UserReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整（邮箱/姓名必填）"))
		return
	}
	u, err := h.User.Create(c.Request.Context(), orgID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"id": idStr(u.ID), "email": u.Email, "name": u.Name})
}

func (h *Handler) GetUser(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("用户 ID 缺失"))
		return
	}
	u, roleIDs, err := h.User.GetByID(c.Request.Context(), orgID, id.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	roles := make([]string, 0, len(roleIDs))
	for _, r := range roleIDs {
		roles = append(roles, idStr(r))
	}
	resp.OK(c, gin.H{
		"id": idStr(u.ID), "email": u.Email, "name": u.Name, "phone": u.Phone,
		"jobTitle": u.JobTitle, "employeeNo": u.EmployeeNo, "deptId": idPtrStr(u.DeptID),
		"isOrgAdmin": u.IsOrgAdmin, "status": u.Status, "roleIds": roles,
	})
}

func (h *Handler) UpdateUser(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("用户 ID 缺失"))
		return
	}
	var req service.UserReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	if _, err := h.User.Update(c.Request.Context(), orgID, id.ID, req); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

func (h *Handler) SetUserStatus(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("用户 ID 缺失"))
		return
	}
	var req setStatusReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("状态缺失"))
		return
	}
	if err := h.User.SetStatus(c.Request.Context(), orgID, id.ID, req.Status); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

type resetPasswordReq struct {
	Password string `json:"password" binding:"required"`
}

func (h *Handler) ResetUserPassword(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("用户 ID 缺失"))
		return
	}
	var req resetPasswordReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("密码不能为空"))
		return
	}
	if err := h.User.ResetPassword(c.Request.Context(), orgID, id.ID, req.Password); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}
