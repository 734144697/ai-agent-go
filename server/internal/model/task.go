package model

import "time"

// 任务状态
const (
	TaskQueued    = "queued"    // 已入队待处理
	TaskRunning   = "running"   // worker 执行中
	TaskDone      = "done"      // 成功完成
	TaskFailed    = "failed"    // 失败
	TaskCancelled = "cancelled" // 用户取消（终态，已落库部分结果）
)

// 任务类型（tasks.type）
const (
	TaskTypeChat     = "chat"      // 对话生成（同会话互斥：部分唯一索引限定本类型）
	TaskTypeDocParse = "doc_parse" // 知识库文档解析（可并发，不受会话互斥约束）
	TaskTypeSched    = "scheduled" // 定时任务执行（走 chat 执行链路，全新隐藏会话）
)

/*
 * Task 异步任务表：api 入队建记录，worker 领取执行。
 * 对话生成（chat）之外，文档解析等长任务也落这里——payload 携带任务参数，
 * conversation_id 仅 chat 类任务有值。
 * 删除策略：硬删——运营流水，终态任务按 TTL（30天）定期清理。
 */
type Task struct {
	Base
	OrgID          ID         `gorm:"index;not null;comment:所属企业ID（即租户，无外键）" json:"orgId,string"`
	UserID         ID         `gorm:"index;not null;comment:发起用户ID（无外键）" json:"userId,string"`
	ConversationID *ID        `gorm:"index;comment:所属会话ID（chat任务必填，其他类型可空，无外键）" json:"conversationId,string,omitempty"`
	Type           string     `gorm:"size:32;not null;comment:任务类型 chat/doc_parse等" json:"type"`
	Status         string     `gorm:"size:16;not null;comment:状态 queued/running/done/failed/cancelled" json:"status"`
	Payload        JSONB      `gorm:"type:jsonb;comment:任务参数（jsonb，worker按type解析）" json:"payload,omitempty"`
	Result         JSONB      `gorm:"type:jsonb;comment:执行结果摘要（jsonb）" json:"result,omitempty"`
	Progress       int        `gorm:"not null;default:0;comment:进度百分比 0~100" json:"progress"`
	Error          string     `gorm:"size:512;comment:失败原因" json:"error,omitempty"`
	FinishedAt     *time.Time `gorm:"comment:终态时间（done/failed/cancelled）" json:"finishedAt"`
	CreatedAt      time.Time  `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt      time.Time  `gorm:"comment:更新时间" json:"updatedAt"`
}

func (Task) TableName() string { return "tasks" }

/*
 * TaskEvent 任务事件日志：worker 每条 SSE 事件先落库再发布（seq 任务内递增），
 * 前端刷新/重连时按 seq 回放 + 续传，保证"刷新前所见 = 刷新后所见"。
 * 正确性依赖 worker 侧不变式：任何已发布到 pubsub 的事件必然已在本表（见 task/chat_events.go）。
 * 删除策略：硬删——任务终态后延迟清理（保留回放窗口）；worker 崩溃残留由定期清扫兜底
 * （任务最长 15 分钟 + 清理延迟，1 小时前的事件行必是垃圾）。
 */
type TaskEvent struct {
	Base
	TaskID    ID        `gorm:"uniqueIndex:uq_task_events_task_seq,priority:1;not null;comment:任务ID（无外键）" json:"taskId,string"`
	Seq       int       `gorm:"uniqueIndex:uq_task_events_task_seq,priority:2;not null;comment:任务内递增序号（回放顺序与去重）" json:"seq"`
	Event     JSONB     `gorm:"type:jsonb;not null;comment:事件payload（与SSE协议一致的JSON，含seq字段）" json:"event"`
	CreatedAt time.Time `gorm:"comment:创建时间" json:"createdAt"`
}

func (TaskEvent) TableName() string { return "task_events" }
