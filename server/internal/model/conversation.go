package model

import (
	"time"

	"gorm.io/gorm"
)

/*
 * 会话域：项目 → 会话 → 消息 三层。
 * 会话可见性：仅本人（v1 不给 admin 看聊天内容——隐私边界），行为审计走 audit_logs。
 * 删除策略：会话软删（回收站，恢复需要消息在）；消息不单独软删，
 * 随"彻底删除会话"物理清除（回收站到期 GC 或用户主动清空）。
 */

// 消息角色（messages.role）
const (
	RoleUser      = "user"      // 用户输入
	RoleAssistant = "assistant" // 模型回复
	RoleSystem    = "system"    // 系统注入（上下文指令等，不展示）
	RoleTool      = "tool"      // 工具执行结果（agent 工具链路落这里）
)

// Conversation 会话表
type Conversation struct {
	Base
	OrgID     ID     `gorm:"index;not null;comment:所属企业ID（即租户，无外键）" json:"orgId,string"`
	UserID    ID     `gorm:"index;not null;comment:归属用户ID（无外键）" json:"userId,string"`
	ProjectID *ID    `gorm:"index;comment:所属项目ID，空=未分组的快速会话（无外键）" json:"projectId,string,omitempty"`
	AgentID   *ID    `gorm:"index;comment:使用的agentID，空=默认助手（无外键）" json:"agentId,string,omitempty"`
	Title     string `gorm:"size:128;comment:会话标题" json:"title"`
	// TitleGenerated 标题是否已自动生成：false=仍是默认名（"新会话"），首轮对话时由
	// AI 命名后置 true（worker 侧 chat 任务收尾，见 task/chat_title.go）；
	// 存量数据为 false，下次对话会补一次命名
	TitleGenerated bool `gorm:"not null;default:false;comment:标题已AI自动生成" json:"titleGenerated"`
	// Kind 会话类型：''=普通会话；'assistant'=助理会话（每用户一个，微信等通道的消息也进这里）
	Kind    string `gorm:"size:16;not null;default:'';comment:类型（空=普通/assistant=助理会话）" json:"kind,omitempty"`
	Summary string `gorm:"type:text;comment:会话摘要（长对话压缩/记忆提取用）" json:"summary,omitempty"`
	// SummaryUptoID 摘要已覆盖到的消息ID（含该条；之前的消息重建历史时跳过，
	// 由 summarization 中间件的 Finalize 回调写入）
	SummaryUptoID *ID            `gorm:"index;comment:摘要覆盖到的消息ID（含），空=无摘要" json:"summaryUptoId,string,omitempty"`
	Pinned        bool           `gorm:"not null;default:false;comment:是否置顶" json:"pinned"`
	LastMessageAt *time.Time     `gorm:"comment:最近消息时间（列表排序用）" json:"lastMessageAt"`
	ArchivedAt    *time.Time     `gorm:"comment:归档时间（NULL=未归档）" json:"archivedAt"`
	DeletedAt     gorm.DeletedAt `gorm:"index;comment:软删除时间（回收站；NULL=未删）" json:"-"`
	CreatedAt     time.Time      `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt     time.Time      `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Conversation) TableName() string { return "conversations" }

// Message 消息表（append-only：插入后不改写，重新生成=新行 + parent_id 关联）
type Message struct {
	Base
	OrgID            ID     `gorm:"index;not null;comment:所属企业ID（冗余，行级过滤用）" json:"orgId,string"`
	ConversationID   ID     `gorm:"index;not null;comment:所属会话ID（无外键）" json:"conversationId,string"`
	ParentID         *ID    `gorm:"index;comment:父消息ID（重新生成/多轮分支时指向被替代的消息，无外键）" json:"parentId,string,omitempty"`
	Role             string `gorm:"size:16;not null;comment:角色 user/assistant/system/tool" json:"role"`
	Content          string `gorm:"type:text;comment:消息内容（后续块化改jsonb）" json:"content"`
	Model            string `gorm:"size:64;comment:生成模型（assistant消息记录）" json:"model,omitempty"`
	PromptTokens     int    `gorm:"comment:输入token数（assistant消息记录，计费用）" json:"promptTokens"`
	CompletionTokens int    `gorm:"comment:输出token数（assistant消息记录，计费用）" json:"completionTokens"`
	ToolCalls        JSONB  `gorm:"type:jsonb;comment:工具调用记录（jsonb：调用名/参数/结果摘要，旧格式）" json:"toolCalls,omitempty"`
	// Process 中间过程完整记录（jsonb 有序段数组，前端刷新还原用）：
	//   [{"type":"thinking","content":"思考段"},{"type":"tool","name":"execute","args":"...","result":"...","status":"success|cancelled"}]
	// 与 SSE 事件时序一致：思考段与工具段交替；status=cancelled 表示用户取消时该步仍在执行。
	Process    JSONB     `gorm:"type:jsonb;comment:中间过程记录（jsonb：思考段+工具段有序数组，历史还原用）" json:"process,omitempty"`
	DurationMs int       `gorm:"comment:生成耗时（毫秒）" json:"durationMs"`
	CreatedAt  time.Time `gorm:"comment:创建时间" json:"createdAt"`
}

func (Message) TableName() string { return "messages" }

// MessageFile 消息附件表（多模态输入：图片/文件随消息发送）。
// file_name/size 为发送时刻快照（文件后续改名/删除不影响历史展示）。
// 删除策略：硬删——纯关系，随消息物理清除。
type MessageFile struct {
	MessageID ID        `gorm:"primaryKey;comment:消息ID（无外键）" json:"messageId,string"`
	FileID    ID        `gorm:"primaryKey;comment:文件ID（files表，无外键）" json:"fileId,string"`
	FileName  string    `gorm:"size:255;not null;comment:发送时刻文件名快照" json:"fileName"`
	FileSize  int64     `gorm:"comment:发送时刻文件大小快照（字节）" json:"fileSize"`
	CreatedAt time.Time `gorm:"comment:创建时间" json:"createdAt"`
}

func (MessageFile) TableName() string { return "message_files" }

// MessageFileView 消息附件展示视图（message_files 联 files 的元信息）。
// 物理文件经 files.storage_key 走对象存储；前端预览/下载用 fileId 调文件接口。
type MessageFileView struct {
	MessageID ID     `json:"-"`
	FileID    ID     `json:"fileId,string"`
	Name      string `json:"name"` // 发送时刻文件名快照（AI 产物=沙箱内文件名）
	Size      int64  `json:"size"`
	Mime      string `json:"mime,omitempty"`
}
