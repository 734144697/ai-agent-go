package repository

import (
	"context"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
)

// bcryptHash 密码哈希（种子账号创建用）
func bcryptHash(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(b), err
}

// UserRepo 用户表仓储
type UserRepo struct{ db *gorm.DB }

func NewUserRepo(db *gorm.DB) *UserRepo { return &UserRepo{db: db} }

func (r *UserRepo) GetByUsername(ctx context.Context, username string) (*model.User, error) {
	var u model.User
	err := dbFrom(ctx, r.db).Where("username = ?", username).First(&u).Error
	if err != nil {
		return nil, translateNotFound(err, ErrUserNotFound)
	}
	return &u, nil
}

// GetByEmail 登录主路径：email 大小写归一查询（唯一性由 lower(email) 函数索引保证）
func (r *UserRepo) GetByEmail(ctx context.Context, email string) (*model.User, error) {
	var u model.User
	err := dbFrom(ctx, r.db).Where("lower(email) = ?", strings.ToLower(email)).First(&u).Error
	if err != nil {
		return nil, translateNotFound(err, ErrUserNotFound)
	}
	return &u, nil
}

func (r *UserRepo) GetByID(ctx context.Context, id model.ID) (*model.User, error) {
	var u model.User
	err := dbFrom(ctx, r.db).First(&u, id).Error
	if err != nil {
		return nil, translateNotFound(err, ErrUserNotFound)
	}
	return &u, nil
}

func (r *UserRepo) List(ctx context.Context, orgID model.ID, keyword string) ([]model.User, error) {
	q := dbFrom(ctx, r.db).Where("org_id = ?", orgID)
	if kw := strings.TrimSpace(keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("name ILIKE ? OR email ILIKE ? OR employee_no ILIKE ?", like, like, like)
	}
	var list []model.User
	err := q.Order("id").Find(&list).Error
	return list, err
}

func (r *UserRepo) Options(ctx context.Context, orgID model.ID) ([]model.User, error) {
	var list []model.User
	err := dbFrom(ctx, r.db).
		Select("id", "name", "email", "status").
		Where("org_id = ? AND status = ?", orgID, model.UserActive).
		Order("id").Find(&list).Error
	return list, err
}

// Create 创建用户；email/工号唯一冲突翻译为业务错误
func (r *UserRepo) Create(ctx context.Context, u *model.User) error {
	err := dbFrom(ctx, r.db).Create(u).Error
	if err != nil && isUniqueViolation(err) {
		return errs.BadRequest("邮箱/手机号/工号已存在")
	}
	return err
}

// Update 更新资料与归属（service 层保证 u 已带最新字段）
func (r *UserRepo) Update(ctx context.Context, u *model.User) error {
	err := dbFrom(ctx, r.db).Model(&model.User{}).Where("id = ?", u.ID).Updates(map[string]any{
		"dept_id":      u.DeptID,
		"name":         u.Name,
		"phone":        u.Phone,
		"job_title":    u.JobTitle,
		"employee_no":  u.EmployeeNo,
		"is_org_admin": u.IsOrgAdmin,
	}).Error
	if err != nil && isUniqueViolation(err) {
		return errs.BadRequest("手机号/工号已被占用")
	}
	return err
}

func (r *UserRepo) UpdatePassword(ctx context.Context, id model.ID, passwordHash string) error {
	return dbFrom(ctx, r.db).Model(&model.User{}).Where("id = ?", id).
		Update("password_hash", passwordHash).Error
}

func (r *UserRepo) UpdateStatus(ctx context.Context, id model.ID, status string) error {
	return dbFrom(ctx, r.db).Model(&model.User{}).Where("id = ?", id).
		Update("status", status).Error
}

func (r *UserRepo) UpdateLastLogin(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Model(&model.User{}).Where("id = ?", id).
		Update("last_login_at", time.Now()).Error
}

func (r *UserRepo) CountByDept(ctx context.Context, deptID model.ID) (int64, error) {
	var n int64
	err := dbFrom(ctx, r.db).Model(&model.User{}).Where("dept_id = ?", deptID).Count(&n).Error
	return n, err
}
