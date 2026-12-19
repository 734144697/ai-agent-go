package service

import (
	"context"
	"fmt"
	"strings"

	"ai-agent-go/server/internal/cryptox"
	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * 系统连接服务：用户登记的外部系统登录入口（网址 + 账号密码）。
 *
 * 安全模型（照 model_provider 的 api_key 模式）：
 *   - 密码 AES-GCM 加密落库（PasswordEnc），json:"-" 永不出库；
 *   - 更新时密码留空 = 保留原密码（前端不回显）；DTO 只补 HasPassword；
 *   - 明文仅在 GetForAgent（worker 的 browser_* 工具调用栈）内解密，
 *     直传用户本人沙箱里的浏览器守护进程，不经过 LLM 上下文/聊天事件/日志。
 */

const (
	connMaxPerUser     = 50
	connMaxNameLen     = 128
	connMaxURLLen      = 512
	connMaxUsernameLen = 256
	connMaxPasswordLen = 256
	connMaxNoteLen     = 1024
)

type SystemConnectionService struct {
	Conns  *repository.SystemConnectionRepo
	Cipher *cryptox.Cipher
}

// ConnReq 创建/更新入参（web 管理端）
type ConnReq struct {
	Name     string `json:"name" binding:"required"`
	URL      string `json:"url" binding:"required"`
	LoginURL string `json:"loginUrl"`
	Username string `json:"username" binding:"required"`
	Password string `json:"password"` // 空=更新时保留原密码
	Note     string `json:"note"`
}

// validateConnURL http(s) 网址校验（登录地址直接进浏览器，收紧 scheme）
func validateConnURL(u string) error {
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return errs.BadRequest("网址必须以 http:// 或 https:// 开头")
	}
	return nil
}

func (s *SystemConnectionService) validateReq(req ConnReq, creating bool) error {
	req.Name = strings.TrimSpace(req.Name)
	req.URL = strings.TrimSpace(req.URL)
	req.LoginURL = strings.TrimSpace(req.LoginURL)
	req.Username = strings.TrimSpace(req.Username)
	if req.Name == "" {
		return errs.BadRequest("请填写系统名称")
	}
	if len(req.Name) > connMaxNameLen {
		return errs.BadRequest(fmt.Sprintf("系统名称过长（最多 %d 字）", connMaxNameLen))
	}
	if req.URL == "" {
		return errs.BadRequest("请填写系统网址")
	}
	if len(req.URL) > connMaxURLLen {
		return errs.BadRequest(fmt.Sprintf("网址过长（最多 %d 字符）", connMaxURLLen))
	}
	if err := validateConnURL(req.URL); err != nil {
		return err
	}
	if req.LoginURL != "" {
		if len(req.LoginURL) > connMaxURLLen {
			return errs.BadRequest(fmt.Sprintf("登录网址过长（最多 %d 字符）", connMaxURLLen))
		}
		if err := validateConnURL(req.LoginURL); err != nil {
			return err
		}
	}
	if req.Username == "" {
		return errs.BadRequest("请填写登录账号")
	}
	if len(req.Username) > connMaxUsernameLen {
		return errs.BadRequest(fmt.Sprintf("账号过长（最多 %d 字符）", connMaxUsernameLen))
	}
	if creating && req.Password == "" {
		return errs.BadRequest("请填写登录密码")
	}
	if len(req.Password) > connMaxPasswordLen {
		return errs.BadRequest(fmt.Sprintf("密码过长（最多 %d 字符）", connMaxPasswordLen))
	}
	if len(req.Note) > connMaxNoteLen {
		return errs.BadRequest(fmt.Sprintf("备注过长（最多 %d 字）", connMaxNoteLen))
	}
	return nil
}

// fillHasPassword DTO 补充（密码密文存在即已配置）
func fillConnHasPassword(list []model.SystemConnection) {
	for i := range list {
		list[i].HasPassword = list[i].PasswordEnc != ""
	}
}

func (s *SystemConnectionService) List(ctx context.Context, userID model.ID) ([]model.SystemConnection, error) {
	list, err := s.Conns.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	fillConnHasPassword(list)
	return list, nil
}

func (s *SystemConnectionService) Create(ctx context.Context, orgID, userID model.ID, req ConnReq) (*model.SystemConnection, error) {
	if err := s.validateReq(req, true); err != nil {
		return nil, err
	}
	if n, err := s.Conns.CountByUser(ctx, userID); err != nil {
		return nil, err
	} else if n >= connMaxPerUser {
		return nil, errs.BadRequest(fmt.Sprintf("系统连接最多 %d 个，请先删除不用的", connMaxPerUser))
	}
	enc, err := s.Cipher.Encrypt(req.Password)
	if err != nil {
		return nil, err
	}
	c := &model.SystemConnection{
		OrgID:       orgID,
		UserID:      userID,
		Name:        strings.TrimSpace(req.Name),
		URL:         strings.TrimSpace(req.URL),
		LoginURL:    strings.TrimSpace(req.LoginURL),
		Username:    strings.TrimSpace(req.Username),
		PasswordEnc: enc,
		Note:        strings.TrimSpace(req.Note),
	}
	if err := s.Conns.Create(ctx, c); err != nil {
		return nil, err
	}
	c.HasPassword = true
	return c, nil
}

func (s *SystemConnectionService) Update(ctx context.Context, orgID, userID, id model.ID, req ConnReq) (*model.SystemConnection, error) {
	if err := s.validateReq(req, false); err != nil {
		return nil, err
	}
	c, err := s.Conns.GetOwned(ctx, id, userID)
	if err != nil {
		return nil, err
	}
	c.Name = strings.TrimSpace(req.Name)
	c.URL = strings.TrimSpace(req.URL)
	c.LoginURL = strings.TrimSpace(req.LoginURL)
	c.Username = strings.TrimSpace(req.Username)
	c.Note = strings.TrimSpace(req.Note)
	if req.Password != "" { // 空密码=保留原密码（前端不回显）
		enc, err := s.Cipher.Encrypt(req.Password)
		if err != nil {
			return nil, err
		}
		c.PasswordEnc = enc
	}
	if err := s.Conns.Update(ctx, c); err != nil {
		return nil, err
	}
	c.HasPassword = true
	return c, nil
}

func (s *SystemConnectionService) Delete(ctx context.Context, userID, id model.ID) error {
	if _, err := s.Conns.GetOwned(ctx, id, userID); err != nil {
		return err
	}
	return s.Conns.Delete(ctx, id)
}

// ----- agent 侧（browser_* 工具） -----

// ConnectionBrief AI 可见的连接摘要（不含密码；browser_list_connections 用）
type ConnectionBrief struct {
	ID       model.ID
	Name     string
	URL      string
	Username string
	Note     string
}

// AgentConnection 登录凭据（含明文密码）。
// 仅在 worker 的工具调用栈内存活，直传用户本人沙箱；严禁写日志/序列化进消息事件。
type AgentConnection struct {
	Name     string
	LoginURL string // 登录页（空=用 URL）
	Username string
	Password string
	Note     string
}

// ListForAgent 用户的连接清单（AI 识别有哪些系统可登）
func (s *SystemConnectionService) ListForAgent(ctx context.Context, userID model.ID) ([]ConnectionBrief, error) {
	list, err := s.Conns.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]ConnectionBrief, 0, len(list))
	for _, c := range list {
		out = append(out, ConnectionBrief{ID: c.ID, Name: c.Name, URL: c.URL, Username: c.Username, Note: c.Note})
	}
	return out, nil
}

// GetForAgent 取登录凭据（解密密码；仅 worker 工具调用栈内使用）
func (s *SystemConnectionService) GetForAgent(ctx context.Context, userID, id model.ID) (*AgentConnection, error) {
	c, err := s.Conns.GetOwned(ctx, id, userID)
	if err != nil {
		return nil, err
	}
	password, err := s.Cipher.Decrypt(c.PasswordEnc)
	if err != nil {
		return nil, fmt.Errorf("密码解密失败: %w", err)
	}
	loginURL := c.LoginURL
	if loginURL == "" {
		loginURL = c.URL
	}
	return &AgentConnection{
		Name:     c.Name,
		LoginURL: loginURL,
		Username: c.Username,
		Password: password,
		Note:     c.Note,
	}, nil
}
