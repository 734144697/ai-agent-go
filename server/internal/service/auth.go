package service

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * service：业务逻辑层。只依赖 repository 接口（可 mock），不知道 HTTP/SQL 细节。
 * 一个领域一个文件：auth.go / conversation.go / chat.go。
 */

// ----- 身份 -----

type AuthService struct {
	Users     repository.UserRepository
	Roles     repository.RoleRepository
	Access    *AccessService
	JWTSecret string
}

// Login 校验账号密码，成功返回 JWT。
// 账号 = email（主路径，大小写归一）或存量 username（兼容回退）。
// 用户不存在与密码错误统一提示，避免账号枚举；禁用账号拦截登录。
// token 载荷：Subject=userID（字符串）+ orgId（租户），middleware.JWTAuth 解析。
func (s *AuthService) Login(ctx context.Context, account, password string) (token string, user *model.User, err error) {
	account = strings.TrimSpace(account)
	u, err := s.Users.GetByEmail(ctx, account)
	if err != nil {
		u, err = s.Users.GetByUsername(ctx, account) // 存量过渡
		if err != nil {
			return "", nil, errs.New(400, "账号或密码错误")
		}
	}
	if u.Status != model.UserActive {
		return "", nil, errs.New(403, "账号已禁用，请联系管理员")
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(password)) != nil {
		return "", nil, errs.New(400, "账号或密码错误")
	}
	claims := struct {
		jwt.RegisteredClaims
		OrgID int64 `json:"orgId"`
	}{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   strconv.FormatInt(u.ID, 10),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(24 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
		OrgID: u.OrgID,
	}
	token, err = jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(s.JWTSecret))
	if err != nil {
		return "", nil, err
	}
	_ = s.Users.UpdateLastLogin(ctx, u.ID)
	return token, u, nil
}

// ProfileInfo 当前用户信息（前端菜单显隐依据）
type ProfileInfo struct {
	ID          model.ID `json:"id,string"`
	Name        string   `json:"name"`
	Email       string   `json:"email"`
	AvatarURL   string   `json:"avatarUrl"`
	IsOrgAdmin  bool     `json:"isOrgAdmin"`
	Permissions []string `json:"permissions"` // 功能权限码（org admin 为全量）
}

// Profile 查询当前用户信息 + 功能权限
func (s *AuthService) Profile(ctx context.Context, userID model.ID) (*ProfileInfo, error) {
	u, err := s.Users.GetByID(ctx, userID)
	if err != nil {
		return nil, errs.Unauthorized("用户不存在")
	}
	if u.Status != model.UserActive {
		return nil, errs.Unauthorized("账号已禁用")
	}
	perms := []string{}
	if s.Access != nil {
		if _, _, isAdmin, err := s.Access.ViewerInfo(ctx, userID); err == nil && isAdmin {
			perms = model.AllPermissions
		} else if roles, err := s.Roles.ListByUser(ctx, userID); err == nil {
			set := map[string]struct{}{}
			for _, r := range roles {
				for _, p := range parsePermissions(r.Permissions) {
					set[p] = struct{}{}
				}
			}
			for p := range set {
				perms = append(perms, p)
			}
		}
	}
	return &ProfileInfo{
		ID:          u.ID,
		Name:        u.Name,
		Email:       u.Email,
		AvatarURL:   u.AvatarURL,
		IsOrgAdmin:  u.IsOrgAdmin,
		Permissions: perms,
	}, nil
}
