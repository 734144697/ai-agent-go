package repository

import (
	"context"
	"time"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
)

// FileRepo 文件表仓储（统一物理文件事实源）
type FileRepo struct{ db *gorm.DB }

func NewFileRepo(db *gorm.DB) *FileRepo { return &FileRepo{db: db} }

var ErrFileNotFound = errs.NotFound("文件不存在")

func (r *FileRepo) Create(ctx context.Context, f *model.File) error {
	return dbFrom(ctx, r.db).Create(f).Error
}

func (r *FileRepo) GetByID(ctx context.Context, id model.ID) (*model.File, error) {
	var f model.File
	err := dbFrom(ctx, r.db).Where("id = ?", id).First(&f).Error
	if err != nil {
		return nil, translateNotFound(err, ErrFileNotFound)
	}
	return &f, nil
}

func (r *FileRepo) GetFirstBySha(ctx context.Context, sha string, out *model.File) error {
	err := dbFrom(ctx, r.db).Where("sha256 = ?", sha).First(out).Error
	return translateNotFound(err, ErrFileNotFound)
}

// ListByOwner 个人空间文件列表：属主 + 用途过滤（空=全部个人文件）+ 分页，按时间倒序。
// 第二返回值为分页总数。
func (r *FileRepo) ListByOwner(ctx context.Context, userID model.ID, purposes []string, page, size int) ([]model.File, int64, error) {
	db := dbFrom(ctx, r.db).Where("owner_user_id = ?", userID)
	if len(purposes) > 0 {
		db = db.Where("purpose IN ?", purposes)
	}
	var total int64
	if err := db.Model(&model.File{}).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 20
	}
	var list []model.File
	err := db.Order("created_at DESC, id DESC").
		Limit(size).Offset((page - 1) * size).Find(&list).Error
	return list, total, err
}

// GetOwned 按 id 取本人文件（个人空间操作前的归属校验）；不属于返回 ErrFileNotFound
func (r *FileRepo) GetOwned(ctx context.Context, id, userID model.ID) (*model.File, error) {
	var f model.File
	err := dbFrom(ctx, r.db).Where("id = ? AND owner_user_id = ?", id, userID).First(&f).Error
	if err != nil {
		return nil, translateNotFound(err, ErrFileNotFound)
	}
	return &f, nil
}

// Rename 重命名（仅本人）
func (r *FileRepo) Rename(ctx context.Context, id, userID model.ID, name string) error {
	return dbFrom(ctx, r.db).Model(&model.File{}).
		Where("id = ? AND owner_user_id = ?", id, userID).
		Update("name", name).Error
}

// SoftDelete 软删（回收站语义；blob 内容寻址共享，物理清理由 GC 兜底）
func (r *FileRepo) SoftDelete(ctx context.Context, id, userID model.ID) error {
	return dbFrom(ctx, r.db).Where("id = ? AND owner_user_id = ?", id, userID).
		Delete(&model.File{}).Error
}

// ProjectRepo 项目仓储
type ProjectRepo struct{ db *gorm.DB }

func NewProjectRepo(db *gorm.DB) *ProjectRepo { return &ProjectRepo{db: db} }

var ErrProjectNotFound = errs.NotFound("项目不存在")

func (r *ProjectRepo) ListByUser(ctx context.Context, userID model.ID) ([]model.Project, error) {
	var list []model.Project
	err := dbFrom(ctx, r.db).
		Where("owner_user_id = ?", userID).
		Order("sort_order, last_active_at DESC NULLS LAST, id").Find(&list).Error
	return list, err
}

func (r *ProjectRepo) Create(ctx context.Context, p *model.Project) error {
	return dbFrom(ctx, r.db).Create(p).Error
}

func (r *ProjectRepo) GetOwned(ctx context.Context, id, userID model.ID) (*model.Project, error) {
	var p model.Project
	err := dbFrom(ctx, r.db).Where("id = ? AND owner_user_id = ?", id, userID).First(&p).Error
	if err != nil {
		return nil, translateNotFound(err, ErrProjectNotFound)
	}
	return &p, nil
}

func (r *ProjectRepo) Update(ctx context.Context, p *model.Project) error {
	return dbFrom(ctx, r.db).Model(&model.Project{}).Where("id = ?", p.ID).Updates(map[string]any{
		"name":        p.Name,
		"description": p.Description,
		"sort_order":  p.SortOrder,
		"archived_at": p.ArchivedAt,
	}).Error
}

func (r *ProjectRepo) Delete(ctx context.Context, id model.ID) error {
	return dbFrom(ctx, r.db).Delete(&model.Project{}, id).Error
}

func (r *ProjectRepo) Touch(ctx context.Context, id model.ID, at time.Time) error {
	return dbFrom(ctx, r.db).Model(&model.Project{}).Where("id = ?", id).
		Update("last_active_at", at).Error
}

// AuditRepo 审计仓储（只追加）
type AuditRepo struct{ db *gorm.DB }

func NewAuditRepo(db *gorm.DB) *AuditRepo { return &AuditRepo{db: db} }

func (r *AuditRepo) Append(ctx context.Context, a *model.AuditLog) error {
	return dbFrom(ctx, r.db).Create(a).Error
}
