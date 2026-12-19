package model

import "time"

/*
 * 定时任务域：用户让 AI（助理/数字员工）按 cron 周期执行的事。
 *
 * 形态：scheduled_tasks 一行 = 一个周期任务（绑定创建它的 agent：助理或数字员工，
 * 用其模型/技能/提示词执行）；每次执行（cron 到期或手动试运行）产生一个
 * scheduled_task_runs 记录 + 一个隐藏会话（conversations.kind='scheduled'）。
 *
 * 上下文隔离：每次执行都是全新隐藏会话（内含本轮 prompt 一条消息），
 * 不携带任何历史聊天记录；完整过程（输出/思考/工具/产物）都留在该会话里，
 * 执行记录详情可直接回看。
 *
 * 调度：worker 进程内单例循环（30s 对账），乐观锁认领到期任务后
 * 复用 chat 队列执行（queue.ChatPayload.ScheduledRunID 标记来源）。
 */

// 定时任务状态（scheduled_tasks.status）
const (
	SchedActive = "active" // 启用（到期即执行）
	SchedPaused = "paused" // 暂停（保留配置，不触发）
)

// 执行记录状态（scheduled_task_runs.status / scheduled_tasks.last_status）
const (
	SchedRunRunning = "running"
	SchedRunSuccess = "success"
	SchedRunFailed  = "failed"
)

// 执行触发方式（scheduled_task_runs.trigger）
const (
	SchedTriggerCron   = "cron"   // 定时到期
	SchedTriggerManual = "manual" // 手动试运行
)

// 任务来源（scheduled_tasks.created_via）
const (
	SchedViaChat = "chat" // 聊天中由 AI 用内置工具创建
	SchedViaWeb  = "web"  // 网页管理端创建
)

// ScheduledTask 定时任务：按 cron 周期用指定 agent 执行一段指令。
// 删除策略：硬删（连同执行记录一起删——派生流水数据，可重建）。
type ScheduledTask struct {
	Base
	OrgID  ID `gorm:"index;not null;comment:所属企业ID（租户隔离，无外键）" json:"orgId,string"`
	UserID ID `gorm:"index;not null;comment:归属用户ID（无外键）" json:"userId,string"`
	// AgentID 执行用的 agent；nil=助理（运行时解析该用户的 personal agent）
	AgentID  *ID    `gorm:"comment:执行agent ID（空=助理）" json:"agentId,omitempty"`
	Name     string `gorm:"size:128;not null;comment:任务名称" json:"name"`
	Prompt   string `gorm:"type:text;not null;comment:每次执行的任务指令（全新上下文运行）" json:"prompt"`
	CronExpr string `gorm:"size:64;not null;comment:cron 表达式（5 字段，分钟粒度）" json:"cronExpr"`
	Timezone string `gorm:"size:64;not null;default:Asia/Shanghai;comment:时区（IANA 名）" json:"timezone"`
	Status   string `gorm:"size:16;not null;default:active;comment:状态 active/paused" json:"status"`
	// Notify 执行完成后推送到该用户所有已连接的外部通道（微信等，Replier 注册表）
	Notify     bool       `gorm:"not null;default:true;comment:完成后推送已连接通道" json:"notify"`
	CreatedVia string     `gorm:"size:8;not null;default:web;comment:来源 chat/web" json:"createdVia"`
	NextRunAt  *time.Time `gorm:"index;comment:下次执行时间（认领即前移）" json:"nextRunAt"`
	LastRunAt  *time.Time `gorm:"comment:最近一次执行时间" json:"lastRunAt"`
	LastStatus string     `gorm:"size:16;comment:最近一次执行结果 success/failed/running" json:"lastStatus"`
	LastError  string     `gorm:"size:512;comment:最近一次执行错误" json:"lastError,omitempty"`
	CreatedAt  time.Time  `gorm:"comment:创建时间" json:"createdAt"`
	UpdatedAt  time.Time  `gorm:"comment:更新时间" json:"updatedAt"`
}

func (ScheduledTask) TableName() string { return "scheduled_tasks" }

// ScheduledTaskRun 定时任务执行记录：一次执行一行。
// Output 冗余存 assistant 正文（列表摘要直接可读）；完整过程经 ConversationID 回看。
type ScheduledTaskRun struct {
	Base
	TaskID ID `gorm:"index;not null;comment:定时任务ID（无外键）" json:"taskId,string"`
	OrgID  ID `gorm:"index;not null;comment:所属企业ID（冗余，查询免join）" json:"orgId,string"`
	UserID ID `gorm:"index;not null;comment:归属用户ID（冗余）" json:"userId,string"`
	Trigger string `gorm:"size:8;not null;comment:触发方式 cron/manual" json:"trigger"`
	Status  string `gorm:"size:16;not null;default:running;comment:状态 running/success/failed" json:"status"`
	Output  string `gorm:"type:text;comment:执行输出（assistant 正文）" json:"output"`
	Error   string `gorm:"type:text;comment:失败原因" json:"error,omitempty"`
	// ConversationID 本次执行的隐藏会话（kind=scheduled，含完整过程与产物关联）
	ConversationID *ID       `gorm:"comment:执行会话ID（完整过程回看）" json:"conversationId,omitempty"`
	DurationMs     int       `gorm:"comment:执行耗时（毫秒）" json:"durationMs"`
	StartedAt      time.Time `gorm:"comment:开始时间" json:"startedAt"`
	FinishedAt     *time.Time `gorm:"comment:结束时间" json:"finishedAt"`
	CreatedAt      time.Time `gorm:"comment:创建时间" json:"createdAt"`
}

func (ScheduledTaskRun) TableName() string { return "scheduled_task_runs" }
