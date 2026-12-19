package vector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/pgvector/pgvector-go"
)

/*
 * pgvector 实现：复用业务 Postgres，数据存 vector_chunks 表。
 *
 *   - embedding 列使用无维度限制的 vector 类型：不同集合可以有不同维度。
 *     代价是无法建 HNSW/IVFFlat 索引（需固定维度），当前规模全表扫足够；
 *     P3 知识库落地时若确定单一 embedding 模型，再改为按集合建带维度的表 + 索引。
 *   - 向量距离用余弦（<=>），score = 1 - distance，越大越相似。
 *   - 权限过滤（org_id / user_id）通过 metadata 精确匹配实现，检索层面保证隔离。
 */

type pgvectorStore struct {
	db DB
}

func newPgvector(db DB) (VectorStore, error) {
	return &pgvectorStore{db: db}, nil
}

// EnsureCollection 建扩展 + 建表 + 登记集合维度（幂等）
func (s *pgvectorStore) EnsureCollection(ctx context.Context, collection string, dim int) error {
	if collection == "" || dim <= 0 {
		return errors.New("vector: collection/dim 不能为空")
	}
	stmts := []string{
		`CREATE EXTENSION IF NOT EXISTS vector`,
		`CREATE TABLE IF NOT EXISTS vector_chunks (
			id         text NOT NULL,
			collection text NOT NULL,
			content    text NOT NULL DEFAULT '',
			metadata   jsonb NOT NULL DEFAULT '{}',
			embedding  vector,
			created_at timestamptz NOT NULL DEFAULT now(),
			PRIMARY KEY (collection, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_vector_chunks_collection ON vector_chunks (collection)`,
		`CREATE TABLE IF NOT EXISTS vector_collections (
			collection text PRIMARY KEY,
			dim        int NOT NULL,
			created_at timestamptz NOT NULL DEFAULT now()
		)`,
	}
	for _, stmt := range stmts {
		if err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("vector: 初始化失败: %w", err)
		}
	}
	return s.db.Exec(
		`INSERT INTO vector_collections (collection, dim) VALUES ($1, $2)
		 ON CONFLICT (collection) DO NOTHING`, collection, dim)
}

// Upsert 逐条 upsert。P3 批量摄取时再优化为批量插入。
func (s *pgvectorStore) Upsert(ctx context.Context, collection string, points []Point) error {
	if len(points) == 0 {
		return nil
	}
	for _, p := range points {
		if len(p.Vector) == 0 {
			return errors.New("vector: point 向量为空")
		}
		meta, err := json.Marshal(p.Metadata)
		if err != nil {
			return fmt.Errorf("vector: metadata 序列化失败: %w", err)
		}
		err = s.db.Exec(
			`INSERT INTO vector_chunks (id, collection, content, metadata, embedding)
			 VALUES ($1, $2, $3, $4::jsonb, $5)
			 ON CONFLICT (collection, id) DO UPDATE
			 SET content = $3, metadata = $4::jsonb, embedding = $5`,
			p.ID, collection, p.Content, string(meta), pgvector.NewVector(p.Vector))
		if err != nil {
			return fmt.Errorf("vector: upsert 失败: %w", err)
		}
	}
	return nil
}

// filterClause 把 {"orgId":"1"} 拼成 AND metadata->>'orgId' = $n（参数化，无注入）。
// fixed 是 SQL 中已有的固定参数个数（占 $1..$fixed），filter 参数从 $fixed+1 开始编号。
func filterClause(filter map[string]string, fixed int, args *[]any) string {
	keys := make([]string, 0, len(filter))
	for k := range filter {
		keys = append(keys, k)
	}
	sortStrings(keys) // 固定顺序，占位符编号稳定
	var b strings.Builder
	idx := fixed
	for _, k := range keys {
		idx++
		fmt.Fprintf(&b, " AND metadata->>'%s' = $%d", k, idx)
		*args = append(*args, filter[k])
	}
	return b.String()
}

func sortStrings(s []string) { sort.Strings(s) }

type hitRow struct {
	ID       string          `gorm:"column:id"`
	Score    float32         `gorm:"column:score"`
	Content  string          `gorm:"column:content"`
	Metadata json.RawMessage `gorm:"column:metadata"`
}

func (s *pgvectorStore) Search(ctx context.Context, collection string, vec []float32, topK int, filter map[string]string) ([]Hit, error) {
	if len(vec) == 0 || topK <= 0 {
		return nil, errors.New("vector: vec/topK 参数非法")
	}
	args := []any{pgvector.NewVector(vec), collection, topK} // $1 $2 $3
	where := filterClause(filter, 3, &args)                  // filter 从 $4 起
	sql := fmt.Sprintf(
		`SELECT id, 1 - (embedding <=> $1) AS score, content, metadata
		 FROM vector_chunks
		 WHERE collection = $2%s
		 ORDER BY embedding <=> $1
		 LIMIT $3`, where)

	var rows []hitRow
	if err := s.db.Query(sql, &rows, args...); err != nil {
		return nil, fmt.Errorf("vector: 检索失败: %w", err)
	}
	hits := make([]Hit, 0, len(rows))
	for _, r := range rows {
		var meta map[string]any
		_ = json.Unmarshal(r.Metadata, &meta) // 元数据损坏不致命，降级为空
		hits = append(hits, Hit{ID: r.ID, Score: r.Score, Content: r.Content, Metadata: meta})
	}
	return hits, nil
}

func (s *pgvectorStore) Delete(ctx context.Context, collection string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.db.Exec(
		`DELETE FROM vector_chunks WHERE collection = $1 AND id = ANY($2)`,
		collection, ids)
}

func (s *pgvectorStore) DeleteByFilter(ctx context.Context, collection string, filter map[string]string) error {
	args := []any{collection}               // $1
	where := filterClause(filter, 1, &args) // filter 从 $2 起
	sql := fmt.Sprintf(`DELETE FROM vector_chunks WHERE collection = $1%s`, where)
	return s.db.Exec(sql, args...)
}
