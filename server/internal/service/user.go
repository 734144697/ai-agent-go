package service

import (
	"context"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * 用户服务：账号 CRUD 与生命周期。
 * 删除策略（identity-design.md）：用户不删除——离职=status=suspended 禁用。
 * 角色绑定经 RoleService（ReplaceUserRoles），本服务负责资料/归属/密码/状态。
 */

type UserService struct {
	Users repository.UserRepository
	Roles *RoleService
	Tx    repository.TxRunner
	Audit *AuditService
}

const defaultUserPassword = "123456" // 未显式指定初始密码时的默认值（企业内部工具的常规做法）

type UserReq struct {
	Email      string    `json:"email" binding:"required,email"`
	Name       string    `json:"name" binding:"required"`
	Phone      string    `json:"phone"`
	JobTitle   string    `json:"jobTitle"`
	EmployeeNo string    `json:"employeeNo"`
	DeptID     *model.ID `json:"deptId,string,omitempty"`
	IsOrgAdmin bool      `json:"isOrgAdmin"`
	RoleIDs    model.IDs `json:"roleIds"`
	Password   string    `json:"password"` // 仅创建/重置时使用
}

func (s *UserService) List(ctx context.Context, orgID model.ID, keyword string) ([]model.User, error) {
	return s.Users.List(ctx, orgID, keyword)
}

// Options 轻量选项（部门负责人/授权对象选择器）
func (s *UserService) Options(ctx context.Context, orgID model.ID) ([]model.User, error) {
	return s.Users.Options(ctx, orgID)
}

// GetByID 详情（含角色回显）
func (s *UserService) GetByID(ctx context.Context, orgID, id model.ID) (*model.User, []model.ID, error) {
	u, err := s.Users.GetByID(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if u.OrgID != orgID {
		return nil, nil, errs.NotFound("用户不存在")
	}
	roleIDs, err := s.Roles.ListUserRoles(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return u, roleIDs, nil
}

func (s *UserService) Create(ctx context.Context, orgID model.ID, req UserReq) (*model.User, error) {
	password := strings.TrimSpace(req.Password)
	if password == "" {
		password = defaultUserPassword
	}
	if len(password) < 6 {
		return nil, errs.BadRequest("密码至少 6 位")
	}
	hash, err := bcryptHash(password)
	if err != nil {
		return nil, err
	}
	u := &model.User{
		OrgID:        orgID,
		DeptID:       normalizeID(req.DeptID),
		Email:        strings.ToLower(strings.TrimSpace(req.Email)),
		Phone:        strings.TrimSpace(req.Phone),
		PasswordHash: hash,
		Name:         req.Name,
		JobTitle:     req.JobTitle,
		EmployeeNo:   strings.TrimSpace(req.EmployeeNo),
		IsOrgAdmin:   req.IsOrgAdmin,
		Status:       model.UserActive,
	}
	err = s.Tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.Users.Create(ctx, u); err != nil {
			return err
		}
		if len(req.RoleIDs) > 0 {
			return s.Roles.SetUserRoles(ctx, orgID, u.ID, req.RoleIDs)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "user.create", "user", u.ID, u.Name, map[string]bool{"isOrgAdmin": u.IsOrgAdmin})
	return u, nil
}

func (s *UserService) Update(ctx context.Context, orgID, id model.ID, req UserReq) (*model.User, error) {
	u, err := s.Users.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if u.OrgID != orgID {
		return nil, errs.NotFound("用户不存在")
	}
	u.DeptID = normalizeID(req.DeptID)
	u.Name = req.Name
	u.Phone = strings.TrimSpace(req.Phone)
	u.JobTitle = req.JobTitle
	u.EmployeeNo = strings.TrimSpace(req.EmployeeNo)
	u.IsOrgAdmin = req.IsOrgAdmin
	err = s.Tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.Users.Update(ctx, u); err != nil {
			return err
		}
		return s.Roles.SetUserRoles(ctx, orgID, u.ID, req.RoleIDs)
	})
	if err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "user.update", "user", u.ID, u.Name, nil)
	return u, nil
}

// SetStatus 启用/禁用（离职=禁用，不删除）
func (s *UserService) SetStatus(ctx context.Context, orgID, id model.ID, status string) error {
	if status != model.UserActive && status != model.UserSuspended {
		return errs.BadRequest("非法状态")
	}
	u, err := s.Users.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if u.OrgID != orgID {
		return errs.NotFound("用户不存在")
	}
	if u.IsOrgAdmin && status == model.UserSuspended {
		return errs.BadRequest("不能禁用企业管理员")
	}
	if err := s.Users.UpdateStatus(ctx, id, status); err != nil {
		return err
	}
	s.Audit.Record(ctx, orgID, "user.status", "user", u.ID, u.Name, map[string]string{"status": status})
	return nil
}

// ResetPassword 重置密码
func (s *UserService) ResetPassword(ctx context.Context, orgID, id model.ID, password string) error {
	if len(password) < 6 {
		return errs.BadRequest("密码至少 6 位")
	}
	u, err := s.Users.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if u.OrgID != orgID {
		return errs.NotFound("用户不存在")
	}
	hash, err := bcryptHash(password)
	if err != nil {
		return err
	}
	if err := s.Users.UpdatePassword(ctx, id, hash); err != nil {
		return err
	}
	s.Audit.Record(ctx, orgID, "user.reset_password", "user", u.ID, u.Name, nil)
	return nil
}

func bcryptHash(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(b), err
}
