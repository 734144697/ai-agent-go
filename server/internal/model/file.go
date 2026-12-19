package model

import (
	"time"

	"gorm.io/gorm"
)

/*
 * 文件域：个人文件空间 + 全平台统一物理文件事实源。
 *
 * 个人空间 = files WHERE owner_user_id = me（folder_id 建目录树）；
 * kb_docs.file_id（知识库源文件）、message_files.file_id（聊天附件）都指向本表，
 * 物理存储按内容寻址（storage_key=blobs/{sha256}，同内容只存一份，上传即去重）。
 * 删除策略：软删（回收站，保留 30 天）——到期的行物理删除；
 * 物理 blob 由 GC 任务在无未删除引用后清理（引用 = 未软删的 files 行）。
 */

// 文件用途（files.purpose）
const (
	FilePurposeChat     = "chat"     // 聊天附件（用户随消息上传）
	FilePurposeArtifact = "artifact" // AI 产物（沙箱回收的输出文件）
	FilePurposeKb       = "kb"       // 知识库源文件（kb_docs 引用）
	FilePurposeKbImg    = "kb_img"   // 知识库解析出的图片原件（kb_chunks.image_file_id 引用）
	FilePurposeAvatar   = "avatar"   // 头像
	FilePurposeSkill    = "skill"    // 技能 zip 包（skills 引用）
	FilePurposeOther    = "other"    // 其他（个人空间散存）
)

// File 文件表（逻辑文件；物理对象在对象存储，键 = blobs/{sha256}）
type File struct {
	Base
	OrgID       ID             `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	OwnerUserID ID             `gorm:"index;not null;comment:属主用户ID（个人空间归属，无外键）" json:"ownerUserId,string"`
	FolderID    *ID            `gorm:"index;comment:所在文件夹ID，空=根目录（无外键）" json:"folderId,string,omitempty"`
	Name        string         `gorm:"size:255;not null;comment:文件名（用户视角的原始文件名）" json:"name"`
	Size        int64          `gorm:"comment:文件大小（字节）" json:"size"`
	Mime        string         `gorm:"size:128;comment:MIME类型" json:"mime"`
	Sha256      string         `gorm:"column:sha256;size:64;index;comment:内容哈希（上传去重/完整性校验/GC依据）" json:"-"`
	StorageKey  string         `gorm:"size:512;not null;comment:对象存储key（内容寻址 blobs/{sha256}）" json:"-"`
	Purpose     string         `gorm:"size:16;not null;default:other;comment:用途 chat聊天附件/kb知识库/avatar头像/other其他" json:"purpose"`
	DeletedAt   gorm.DeletedAt `gorm:"index;comment:软删除时间（回收站；30天后物理清除）" json:"-"`
	CreatedAt   time.Time      `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt   time.Time      `gorm:"comment:更新时间" json:"updatedAt"`
}

func (File) TableName() string { return "files" }

// FileFolder 个人空间的文件夹（树形，邻接表；只属于创建用户，无协作语义）。
// 删除策略：软删；删除文件夹时其下文件自动移到根目录（folder_id 置空，service 层处理）。
type FileFolder struct {
	Base
	OrgID       ID             `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	OwnerUserID ID             `gorm:"index;not null;comment:属主用户ID（无外键）" json:"ownerUserId,string"`
	ParentID    *ID            `gorm:"index;comment:上级文件夹ID，空=根目录（无外键）" json:"parentId,string,omitempty"`
	Name        string         `gorm:"size:64;not null;comment:文件夹名（同级不重名，部分唯一索引保证）" json:"name"`
	SortOrder   int            `gorm:"comment:同级排序号，小的在前" json:"sortOrder"`
	DeletedAt   gorm.DeletedAt `gorm:"index;comment:软删除时间（NULL=未删）" json:"-"`
	CreatedAt   time.Time      `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt   time.Time      `gorm:"comment:更新时间" json:"updatedAt"`
}

func (FileFolder) TableName() string { return "file_folders" }
