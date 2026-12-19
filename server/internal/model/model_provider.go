package model

import (
	"time"

	"gorm.io/gorm"
)

/*
 * 模型配置表：全平台可用的模型接入点（OpenAI 兼容 + 通用 rerank），管理员在
 * "模型配置"菜单维护。知识库（embedding/rerank/VLM OCR）、智能体（chat）都从这里选模型。
 *
 *   - chat / vlm / embedding：OpenAI 兼容格式，base_url 填到根（含 /v1），
 *     客户端拼 /chat/completions、/embeddings；
 *   - rerank：通用重排格式（Jina/Cohere/SiliconFlow 兼容），base_url 填完整 endpoint，
 *     请求体 {model, query, documents, top_n}；
 *   - api_key 由 service 层 AES-GCM 加密后落库（密钥 ENCRYPT_KEY，回退 JWT_SECRET）。
 *
 * 删除策略：软删（知识库/智能体配置引用其 ID；被引用时删除前置校验）。
 */

// 模型类型（model_providers.model_type）
const (
	ModelTypeChat      = "chat"      // 对话模型（智能体人设、切片规则决策）
	ModelTypeVLM       = "vlm"       // 多模态视觉模型（替代 OCR：图片/扫描页转 markdown）
	ModelTypeEmbedding = "embedding" // 向量模型（OpenAI /embeddings 兼容）
	ModelTypeRerank    = "rerank"    // 重排模型（通用 /rerank 格式）
)

// AllModelTypes 全部合法模型类型（界面下拉与服务端校验白名单）
var AllModelTypes = []string{ModelTypeChat, ModelTypeVLM, ModelTypeEmbedding, ModelTypeRerank}

// 模型状态
const (
	ProviderActive   = "active"
	ProviderDisabled = "disabled"
)

// ModelProvider 模型配置表
type ModelProvider struct {
	Base
	OrgID     ID             `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	Name      string         `gorm:"size:128;not null;comment:配置名称（展示用）" json:"name"`
	ModelType string         `gorm:"size:16;not null;comment:类型 chat对话/vlm多模态/embedding向量/rerank重排" json:"modelType"`
	BaseURL   string         `gorm:"size:512;not null;comment:接口地址（chat/vlm/embedding填到/v1根；rerank填完整endpoint）" json:"baseUrl"`
	APIKey    string         `gorm:"size:1024;not null;comment:密钥（AES-GCM加密后存储）" json:"-"`
	ModelName string         `gorm:"size:128;not null;comment:模型名（如 bge-m3 / GLM-5.3-Flash）" json:"modelName"`
	Params    JSONB          `gorm:"type:jsonb;comment:扩展参数（jsonb：维度dimensions/最大输入等）" json:"params,omitempty"`
	IsDefault bool           `gorm:"not null;default:false;comment:是否该类型默认模型（同类型唯一）" json:"isDefault"`
	Status    string         `gorm:"size:16;not null;default:active;comment:状态 active正常/disabled停用" json:"status"`
	DeletedAt gorm.DeletedAt `gorm:"index;comment:软删除时间（回收站；NULL=未删）" json:"-"`
	CreatedAt time.Time      `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt time.Time      `gorm:"comment:更新时间" json:"updatedAt"`
}

func (ModelProvider) TableName() string { return "model_providers" }
