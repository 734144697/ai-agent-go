package repository

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
)

// resourceVisibleCond 各资源列表的可见性条件（owner=me ∨ 授权命中，identity-design.md §3.4）。
// 返回 SQL 条件片段与参数；seeAll=true（org admin）放开本企业全部资源。
// 表名用于 EXISTS 子查询里的列限定（外层单表无歧义，直接限定主键列）。
func resourceVisibleCond(table, resourceType string, orgID, userID model.ID, deptChain []model.ID, seeAll bool) (string, []any) {
	var args []any
	cond := "(1=1)" // org admin：本企业全部可见
	if !seeAll {
		cond = fmt.Sprintf(`(%s.owner_user_id = ? OR EXISTS (
SELECT 1 FROM resource_grants g
WHERE g.resource_type = ? AND g.resource_id = %s.id
  AND ((g.grantee_type = 'user' AND g.grantee_id = ?)
    OR (g.grantee_type = 'org' AND g.grantee_id = ?)
    OR (g.grantee_type = 'dept' AND g.grantee_id IN (?)))) )`,
			table, table)
		args = append(args, userID, resourceType, userID, orgID)
		if len(deptChain) > 0 {
			// gorm 支持 slice 展开为 IN 列表
			args = append(args, deptChain)
		} else {
			args = append(args, []model.ID{0}) // 空链：不可能命中部门授权
		}
	}
	return cond, args
}

// ----- 知识库容器 -----

// KbRepo 知识库仓储
type KbRepo struct{ db *gorm.DB }

func NewKbRepo(db *gorm.DB) *KbRepo { return &KbRepo{db: db} }

var (
	ErrKbNotFound    = errs.NotFound("知识库不存在")
	ErrKbDocNotFound = errs.NotFound("文档不存在")
)

func (r *KbRepo) ListAccessible(ctx context.Context, orgID, userID model.ID, deptChain []model.ID, seeAll bool) ([]model.Kb, error) {
	cond, args := resourceVisibleCond("kbs", model.ResourceKb, orgID, userID, deptChain, seeAll)
	var list []model.Kb
	err := dbFrom(ctx, r.db).
		Where("org_id = ?", orgID).
		Where("personal = ?", false). // 个人知识库只在个人空间出现，不进团队知识库列表
		Where(cond, args...).
		Order("updated_at DESC").Find(&list).Error
	return list, err
}

// GetPersonalByOwner 取该用户的个人知识库；无则返回 nil（懒创建由 service 决定）
func (r *KbRepo) GetPersonalByOwner(ctx context.Context, orgID, userID model.ID) (*model.Kb, error) {
	var k model.Kb
	err := dbFrom(ctx, r.db).
		Where("org_id = ? AND owner_user_id = ? AND personal = ?", orgID, userID, true).
		First(&k).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &k, nil
}

func (r *KbRepo) GetByID(ctx context.Context, id, orgID model.ID) (*model.Kb, error) {
	var k model.Kb
	err := dbFrom(ctx, r.db).Where("id = ? AND org_id = ?", id, orgID).First(&k).Error
	if err != nil {
		return nil, translateNotFound(err, ErrKbNotFound)
	}
	return &k, nil
}

func (r *KbRepo) Create(ctx context.Context, k *model.Kb) error {
	return dbFrom(ctx, r.db).Create(k).Error
}

func (r *KbRepo) Update(ctx context.Context, k *model.Kb) error {
	return dbFrom(ctx, r.db).Model(&model.Kb{}).Where("id = ?", k.ID).Updates(map[string]any{
		"name":        k.Name,
		"description": k.Description,
		"config":      k.Config,
		"status":      k.Status,
	}).Error
}

func (r *KbRepo) Delete(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Delete(&model.Kb{}, id).Error
}

func (r *KbRepo) CountDocs(ctx context.Context, kbID model.ID) (int64, error) {
	var n int64
	err := dbFrom(ctx, r.db).Model(&model.KbDoc{}).Where("kb_id = ?", kbID).Count(&n).Error
	return n, err
}

// ----- 文档 -----

// KbDocRepo 知识库文档仓储
type KbDocRepo struct{ db *gorm.DB }

func NewKbDocRepo(db *gorm.DB) *KbDocRepo { return &KbDocRepo{db: db} }

func (r *KbDocRepo) Create(ctx context.Context, d *model.KbDoc) error {
	return dbFrom(ctx, r.db).Create(d).Error
}

func (r *KbDocRepo) ListByKb(ctx context.Context, kbID model.ID) ([]model.KbDoc, error) {
	var list []model.KbDoc
	err := dbFrom(ctx, r.db).Where("kb_id = ?", kbID).Order("id DESC").Find(&list).Error
	return list, err
}

func (r *KbDocRepo) GetByID(ctx context.Context, id model.ID) (*model.KbDoc, error) {
	var d model.KbDoc
	err := dbFrom(ctx, r.db).Where("id = ?", id).First(&d).Error
	if err != nil {
		return nil, translateNotFound(err, ErrKbDocNotFound)
	}
	return &d, nil
}

func (r *KbDocRepo) Update(ctx context.Context, d *model.KbDoc) error {
	return dbFrom(ctx, r.db).Model(&model.KbDoc{}).Where("id = ?", d.ID).Updates(map[string]any{
		"status":      d.Status,
		"error":       d.Error,
		"token_count": d.TokenCount,
		"chunk_count": d.ChunkCount,
		"parse_meta":  d.ParseMeta,
	}).Error
}

func (r *KbDocRepo) SetStatus(ctx context.Context, id model.ID, status, errMsg string) error {
	return dbFrom(ctx, r.db).Model(&model.KbDoc{}).Where("id = ?", id).
		Updates(map[string]any{"status": status, "error": errMsg}).Error
}

func (r *KbDocRepo) Delete(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Delete(&model.KbDoc{}, id).Error
}

// ----- 切片 -----

// KbChunkRepo 知识库切片仓储
type KbChunkRepo struct{ db *gorm.DB }

func NewKbChunkRepo(db *gorm.DB) *KbChunkRepo { return &KbChunkRepo{db: db} }

func (r *KbChunkRepo) BatchCreate(ctx context.Context, chunks []model.KbChunk) error {
	if len(chunks) == 0 {
		return nil
	}
	return dbFrom(ctx, r.db).CreateInBatches(chunks, 200).Error
}

func (r *KbChunkRepo) DeleteByDoc(ctx context.Context, docID model.ID) error {
	return dbFrom(ctx, r.db).Where("doc_id = ?", docID).Delete(&model.KbChunk{}).Error
}

func (r *KbChunkRepo) DeleteByKb(ctx context.Context, kbID model.ID) error {
	return dbFrom(ctx, r.db).Where("kb_id = ?", kbID).Delete(&model.KbChunk{}).Error
}

func (r *KbChunkRepo) ListByDoc(ctx context.Context, docID model.ID, limit int) ([]model.KbChunk, error) {
	if limit <= 0 {
		limit = 1000
	}
	var list []model.KbChunk
	err := dbFrom(ctx, r.db).Where("doc_id = ?", docID).Order("seq").Limit(limit).Find(&list).Error
	return list, err
}

// ListByIDs 按 ID 批量取切片（检索命中后回表）
func (r *KbChunkRepo) ListByIDs(ctx context.Context, ids []model.ID) ([]model.KbChunk, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var list []model.KbChunk
	err := dbFrom(ctx, r.db).Where("id IN ?", ids).Find(&list).Error
	return list, err
}
