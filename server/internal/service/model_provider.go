package service

import (
	"context"
	"encoding/json"
	"time"

	"ai-agent-go/server/internal/aiclient"
	"ai-agent-go/server/internal/cryptox"
	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * 模型配置服务：chat / vlm / embedding / rerank 四类模型接入点的管理。
 * api_key 落库前 AES-GCM 加密、出库解密只在构造 aiclient 时进行，DTO 永不回明文。
 */

type ModelProviderService struct {
	Providers repository.ModelProviderRepository
	Tx        repository.TxRunner
	Cipher    *cryptox.Cipher
	Audit     *AuditService
}

type ProviderReq struct {
	Name      string `json:"name" binding:"required"`
	ModelType string `json:"modelType" binding:"required"`
	BaseURL   string `json:"baseUrl" binding:"required,url"`
	APIKey    string `json:"apiKey"` // 空=更新时保留原密钥
	ModelName string `json:"modelName" binding:"required"`
	Params    string `json:"params"` // jsonb 原文（可选）
	IsDefault bool   `json:"isDefault"`
	Status    string `json:"status"`
}

func (s *ModelProviderService) List(ctx context.Context, orgID model.ID) ([]model.ModelProvider, error) {
	list, err := s.Providers.List(ctx, orgID)
	if err != nil {
		return nil, err
	}
	// 密钥永不外发（json:"-" 已挡），补 hasKey 供前端展示
	return list, nil
}

func (s *ModelProviderService) Create(ctx context.Context, orgID model.ID, req ProviderReq) (*model.ModelProvider, error) {
	if err := s.validateReq(req); err != nil {
		return nil, err
	}
	enc, err := s.Cipher.Encrypt(req.APIKey)
	if err != nil {
		return nil, err
	}
	p := &model.ModelProvider{
		OrgID:     orgID,
		Name:      req.Name,
		ModelType: req.ModelType,
		BaseURL:   trimSlash(req.BaseURL),
		APIKey:    enc,
		ModelName: req.ModelName,
		Params:    model.JSONB(req.Params),
		IsDefault: req.IsDefault,
		Status:    model.ProviderActive,
	}
	err = s.Tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.Providers.Create(ctx, p); err != nil {
			return err
		}
		if p.IsDefault {
			return s.Providers.ClearDefault(ctx, orgID, p.ModelType, p.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "model.create", "model", p.ID, p.Name, map[string]string{"type": p.ModelType, "model": p.ModelName})
	return p, nil
}

func (s *ModelProviderService) Update(ctx context.Context, orgID, id model.ID, req ProviderReq) (*model.ModelProvider, error) {
	if err := s.validateReq(req); err != nil {
		return nil, err
	}
	p, err := s.Providers.GetByID(ctx, id, orgID)
	if err != nil {
		return nil, err
	}
	p.Name = req.Name
	p.ModelType = req.ModelType
	p.BaseURL = trimSlash(req.BaseURL)
	if req.APIKey != "" { // 空密钥=保留原密钥（前端不回显）
		enc, err := s.Cipher.Encrypt(req.APIKey)
		if err != nil {
			return nil, err
		}
		p.APIKey = enc
	}
	p.ModelName = req.ModelName
	p.Params = model.JSONB(req.Params)
	p.IsDefault = req.IsDefault
	if req.Status != "" {
		p.Status = req.Status
	}
	err = s.Tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.Providers.Update(ctx, p); err != nil {
			return err
		}
		if p.IsDefault {
			return s.Providers.ClearDefault(ctx, orgID, p.ModelType, p.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "model.update", "model", p.ID, p.Name, nil)
	return p, nil
}

func (s *ModelProviderService) Delete(ctx context.Context, orgID, id model.ID) error {
	p, err := s.Providers.GetByID(ctx, id, orgID)
	if err != nil {
		return err
	}
	if err := s.Providers.Delete(ctx, id); err != nil {
		return err
	}
	s.Audit.Record(ctx, orgID, "model.delete", "model", p.ID, p.Name, nil)
	return nil
}

// Test 连通性测试（不落库）
func (s *ModelProviderService) Test(ctx context.Context, orgID, id model.ID) (string, error) {
	p, err := s.Providers.GetByID(ctx, id, orgID)
	if err != nil {
		return "", err
	}
	c, err := s.BuildClient(ctx, p)
	if err != nil {
		return "", err
	}
	testCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return c.Test(testCtx)
}

// SetDefault 设为该类型默认（同类型其他配置自动取消默认）
func (s *ModelProviderService) SetDefault(ctx context.Context, orgID, id model.ID, isDefault bool) error {
	p, err := s.Providers.GetByID(ctx, id, orgID)
	if err != nil {
		return err
	}
	p.IsDefault = isDefault
	if err := s.Providers.Update(ctx, p); err != nil {
		return err
	}
	if isDefault {
		return s.Providers.ClearDefault(ctx, orgID, p.ModelType, p.ID)
	}
	return nil
}

// BuildClient 按配置构造 aiclient（解密密钥；失败=配置损坏）
func (s *ModelProviderService) BuildClient(ctx context.Context, p *model.ModelProvider) (*aiclient.Client, error) {
	key, err := s.Cipher.Decrypt(p.APIKey)
	if err != nil {
		return nil, errs.BadRequest("模型密钥解密失败，请重新配置")
	}
	return aiclient.New(aiclient.Config{
		BaseURL: p.BaseURL,
		APIKey:  key,
		Model:   p.ModelName,
		Type:    p.ModelType,
	}), nil
}

// GetDefault 某类型默认配置（知识库/智能体的兜底选择）
func (s *ModelProviderService) GetDefault(ctx context.Context, orgID model.ID, modelType string) (*model.ModelProvider, error) {
	return s.Providers.GetDefault(ctx, orgID, modelType)
}

func (s *ModelProviderService) validateReq(req ProviderReq) error {
	valid := false
	for _, t := range model.AllModelTypes {
		if req.ModelType == t {
			valid = true
			break
		}
	}
	if !valid {
		return errs.BadRequest("模型类型非法（chat/vlm/embedding/rerank）")
	}
	if req.Params != "" && !isValidJSON(req.Params) {
		return errs.BadRequest("扩展参数不是合法 JSON")
	}
	if req.Status != "" && req.Status != model.ProviderActive && req.Status != model.ProviderDisabled {
		return errs.BadRequest("非法状态")
	}
	if req.ModelType == model.ModelTypeRerank && req.BaseURL == "" {
		return errs.BadRequest("rerank 需要完整的接口地址")
	}
	return nil
}

func isValidJSON(str string) bool {
	var v any
	return json.Unmarshal([]byte(str), &v) == nil
}

func trimSlash(u string) string {
	for len(u) > 0 && u[len(u)-1] == '/' {
		u = u[:len(u)-1]
	}
	return u
}
