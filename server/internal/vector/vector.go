package vector

import (
	"context"
	"errors"

	"ai-agent-go/server/internal/config"
)

/*
 * 向量库抽象：知识库检索（P3）只依赖 VectorStore 接口。
 * 当前实现 pgvector（复用 Postgres）；换 Milvus / Qdrant 时
 * 新增一个实现文件 + New() 里加一个 case，检索逻辑零改动。
 *
 * 集合（collection）≈ 向量库里的表：同一业务域一个集合，如 "kb_docs"。
 */

// Point 待写入的向量点
type Point struct {
	ID       string         // 业务侧生成的唯一 ID（如 uuid）
	Vector   []float32      // 嵌入向量
	Content  string         // 原文（切片文本）
	Metadata map[string]any // 过滤与展示用元数据（如 docId、orgId、source）
}

// Hit 检索命中
type Hit struct {
	ID       string
	Score    float32 // 相似度分数，越大越相似
	Content  string
	Metadata map[string]any
}

type VectorStore interface {
	// EnsureCollection 确保集合存在（幂等），dim 为向量维度（如 1024）
	EnsureCollection(ctx context.Context, collection string, dim int) error
	// Upsert 写入/更新向量点
	Upsert(ctx context.Context, collection string, points []Point) error
	// Search 向量检索；filter 为 metadata 精确匹配（如 orgId/userId，权限过滤靠它）
	Search(ctx context.Context, collection string, vec []float32, topK int, filter map[string]string) ([]Hit, error)
	// Delete 删除指定 ID 的点（幂等）
	Delete(ctx context.Context, collection string, ids []string) error
	// DeleteByFilter 按 metadata 精确匹配批量删除（如删除某文档的全部切片）
	DeleteByFilter(ctx context.Context, collection string, filter map[string]string) error
}

var (
	ErrNotFound = errors.New("vector: collection not found")
)

// New 工厂：按配置选择实现。新增 provider 时在此加 case。
func New(ctx context.Context, cfg config.VectorConfig, db DB) (VectorStore, error) {
	switch cfg.Provider {
	case "pgvector":
		return newPgvector(db)
	default:
		return nil, errors.New("vector: 未知 provider: " + cfg.Provider)
	}
}

// DB 仅暴露执行 SQL 的最小接口，避免实现直接依赖 *gorm.DB，
// pgvector 数据操作走原生 SQL（嵌入向量 + 距离运算符是 gorm 不擅长的场景）。
type DB interface {
	Exec(sql string, values ...any) error
	Query(sql string, dest any, values ...any) error
}
