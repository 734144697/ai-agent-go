package repository

/*
 * repository：数据库访问层。
 *   - interfaces.go  —— 全部仓储接口（按领域分组），service 层只依赖这里；
 *   - 各领域实现文件 —— gorm 实现 + 表迁移 + 错误翻译。
 *
 * 约定：
 *   1. 每个方法第一个参数是 ctx：事务（tx-in-context）与日志追踪经它传递；
 *   2. 仓储不开事务，事务边界在 service 层（TxRunner）；
 *   3. gorm.ErrRecordNotFound 在实现层翻译为业务错误。
 */

import (
	"context"
	"time"

	"ai-agent-go/server/internal/model"
)

// ----- 用户 -----

type UserRepository interface {
	GetByUsername(ctx context.Context, username string) (*model.User, error)
	GetByEmail(ctx context.Context, email string) (*model.User, error)
	GetByID(ctx context.Context, id model.ID) (*model.User, error)
	// List 用户管理列表（keyword 匹配 姓名/邮箱/工号；空=全部）
	List(ctx context.Context, orgID model.ID, keyword string) ([]model.User, error)
	// Options 轻量选项列表（id+name+email，选择器用）
	Options(ctx context.Context, orgID model.ID) ([]model.User, error)
	Create(ctx context.Context, u *model.User) error
	// Update 更新资料与归属（不含密码/状态）
	Update(ctx context.Context, u *model.User) error
	UpdatePassword(ctx context.Context, id model.ID, passwordHash string) error
	UpdateStatus(ctx context.Context, id model.ID, status string) error
	UpdateLastLogin(ctx context.Context, id model.ID) error
	// CountByDept 部门下用户数（删除部门前的空校验）
	CountByDept(ctx context.Context, deptID model.ID) (int64, error)
}

// ----- 部门 -----

type DepartmentRepository interface {
	List(ctx context.Context, orgID model.ID) ([]model.Department, error)
	GetByID(ctx context.Context, id, orgID model.ID) (*model.Department, error)
	Create(ctx context.Context, d *model.Department) error
	Update(ctx context.Context, d *model.Department) error
	Delete(ctx context.Context, id model.ID) error
	// CountChildren 直接子部门数
	CountChildren(ctx context.Context, id model.ID) (int64, error)
	// GetDeptChain 部门自身及其全部祖先的 ID 链（递归 CTE；资源授权 dept 覆盖语义用）
	GetDeptChain(ctx context.Context, orgID, deptID model.ID) ([]model.ID, error)
	// IsDescendant child 是否 parent 的子孙（含相等）
	IsDescendant(ctx context.Context, orgID, parent, child model.ID) (bool, error)
}

// ----- 功能角色（RBAC） -----

type RoleRepository interface {
	List(ctx context.Context, orgID model.ID) ([]model.Role, error)
	GetByID(ctx context.Context, id, orgID model.ID) (*model.Role, error)
	Create(ctx context.Context, r *model.Role) error
	Update(ctx context.Context, r *model.Role) error
	Delete(ctx context.Context, id model.ID) error
	// CountUsers 绑定该角色的用户数（删除前置校验）
	CountUsers(ctx context.Context, roleID model.ID) (int64, error)
	// ReplaceUserRoles 全量覆盖某用户的角色绑定
	ReplaceUserRoles(ctx context.Context, userID model.ID, orgID model.ID, roleIDs []model.ID) error
	// ListByUser 用户绑定的有效角色（disabled 角色跳过）
	ListByUser(ctx context.Context, userID model.ID) ([]model.Role, error)
}

// ----- 资源协作授权 -----

type GrantRepository interface {
	Create(ctx context.Context, g *model.ResourceGrant) error
	ListByResource(ctx context.Context, resourceType string, resourceID model.ID) ([]model.ResourceGrant, error)
	GetByID(ctx context.Context, id, orgID model.ID) (*model.ResourceGrant, error)
	Delete(ctx context.Context, id model.ID) error
	// FindByResource 查同对象的已有授权行（upsert 判定；无则返回 nil）
	FindByResource(ctx context.Context, resourceType string, resourceID model.ID, granteeType string, granteeID model.ID) (*model.ResourceGrant, error)
	// UpdateRole 更新授权行权限
	UpdateRole(ctx context.Context, id model.ID, role string) error
	// RoleOn 用户在某资源上的最高授权角色（owner/org admin 判定在 service 层）
	RoleOn(ctx context.Context, resourceType string, resourceID, userID, orgID model.ID, deptChain []model.ID) (string, error)
}

// ----- 模型配置 -----

type ModelProviderRepository interface {
	List(ctx context.Context, orgID model.ID) ([]model.ModelProvider, error)
	ListByType(ctx context.Context, orgID model.ID, modelType string) ([]model.ModelProvider, error)
	GetByID(ctx context.Context, id, orgID model.ID) (*model.ModelProvider, error)
	// GetDefault 某类型默认配置（无默认取第一个 active）
	GetDefault(ctx context.Context, orgID model.ID, modelType string) (*model.ModelProvider, error)
	Create(ctx context.Context, p *model.ModelProvider) error
	Update(ctx context.Context, p *model.ModelProvider) error
	// ClearDefault 清除同类型其他默认标记
	ClearDefault(ctx context.Context, orgID model.ID, modelType string, exceptID model.ID) error
	Delete(ctx context.Context, id model.ID) error
}

// ----- 知识库 -----

type KbRepository interface {
	// ListAccessible 我可见的（owner=me ∨ 授权命中，见 identity-design.md §3.4）
	ListAccessible(ctx context.Context, orgID, userID model.ID, deptChain []model.ID, seeAll bool) ([]model.Kb, error)
	GetByID(ctx context.Context, id, orgID model.ID) (*model.Kb, error)
	// GetPersonalByOwner 取该用户的个人知识库；无则返回 nil
	GetPersonalByOwner(ctx context.Context, orgID, userID model.ID) (*model.Kb, error)
	Create(ctx context.Context, k *model.Kb) error
	Update(ctx context.Context, k *model.Kb) error
	Delete(ctx context.Context, id model.ID) error
	CountDocs(ctx context.Context, kbID model.ID) (int64, error)
}

type KbDocRepository interface {
	Create(ctx context.Context, d *model.KbDoc) error
	ListByKb(ctx context.Context, kbID model.ID) ([]model.KbDoc, error)
	// GetByID 按主键取（含软删过滤）；kbID 校验由 service 层完成
	GetByID(ctx context.Context, id model.ID) (*model.KbDoc, error)
	Update(ctx context.Context, d *model.KbDoc) error
	// SetStatus 更新解析状态（processing/ready/failed + error）
	SetStatus(ctx context.Context, id model.ID, status, errMsg string) error
	// Delete 软删（向量/切片清理由 service 编排）
	Delete(ctx context.Context, id model.ID) error
}

type KbChunkRepository interface {
	// BatchCreate 批量写入切片
	BatchCreate(ctx context.Context, chunks []model.KbChunk) error
	DeleteByDoc(ctx context.Context, docID model.ID) error
	DeleteByKb(ctx context.Context, kbID model.ID) error
	ListByDoc(ctx context.Context, docID model.ID, limit int) ([]model.KbChunk, error)
	ListByIDs(ctx context.Context, ids []model.ID) ([]model.KbChunk, error)
}

// ----- 技能 -----

type SkillRepository interface {
	ListAccessible(ctx context.Context, orgID, userID model.ID, deptChain []model.ID, seeAll bool) ([]model.Skill, error)
	GetByID(ctx context.Context, id, orgID model.ID) (*model.Skill, error)
	Create(ctx context.Context, s *model.Skill) error
	Update(ctx context.Context, s *model.Skill) error
	Delete(ctx context.Context, id model.ID) error
}

// ----- MCP -----

type McpRepository interface {
	ListAccessible(ctx context.Context, orgID, userID model.ID, deptChain []model.ID, seeAll bool) ([]model.Mcp, error)
	GetByID(ctx context.Context, id, orgID model.ID) (*model.Mcp, error)
	Create(ctx context.Context, m *model.Mcp) error
	Update(ctx context.Context, m *model.Mcp) error
	Delete(ctx context.Context, id model.ID) error
	// ReplaceTools 重同步：整组硬删重建工具缓存
	ReplaceTools(ctx context.Context, mcpID model.ID, orgID model.ID, tools []model.McpTool) error
	ListTools(ctx context.Context, mcpID model.ID) ([]model.McpTool, error)
	SetToolEnabled(ctx context.Context, toolID model.ID, orgID model.ID, enabled bool) error
}

// ----- 智能体 -----

type AgentRepository interface {
	ListAccessible(ctx context.Context, orgID, userID model.ID, deptChain []model.ID, seeAll bool) ([]model.Agent, error)
	// ListPublished 已发布的（选择器用：建会话选智能体；不含专属助理）
	ListPublished(ctx context.Context, orgID model.ID) ([]model.Agent, error)
	// GetPersonalByOwner 取该用户的专属助理 Agent；无则返回 nil
	GetPersonalByOwner(ctx context.Context, orgID, userID model.ID) (*model.Agent, error)
	GetByID(ctx context.Context, id, orgID model.ID) (*model.Agent, error)
	Create(ctx context.Context, a *model.Agent) error
	Update(ctx context.Context, a *model.Agent) error
	// SetBuiltinTools 只更新内置工具启用清单（助理存量回填用）
	SetBuiltinTools(ctx context.Context, id model.ID, tools []string) error
	Delete(ctx context.Context, id model.ID) error
	// ReplaceBindings 全量覆盖挂载（kbs/skills/mcps 事务由 service 保证原子）
	ReplaceKbs(ctx context.Context, agentID model.ID, kbIDs []model.ID) error
	ReplaceSkills(ctx context.Context, agentID model.ID, skillIDs []model.ID) error
	ReplaceMcps(ctx context.Context, agentID model.ID, items []model.AgentMcp) error
	ListKbIDs(ctx context.Context, agentID model.ID) ([]model.ID, error)
	ListSkillIDs(ctx context.Context, agentID model.ID) ([]model.ID, error)
	ListMcps(ctx context.Context, agentID model.ID) ([]model.AgentMcp, error)
	// DeleteBindingsByResource 资源删除/撤权后清理失效挂载
	DeleteKbBindings(ctx context.Context, resourceID model.ID) error
	DeleteSkillBindings(ctx context.Context, resourceID model.ID) error
	DeleteMcpBindings(ctx context.Context, resourceID model.ID) error
}

// ----- 文件 -----

type FileRepository interface {
	Create(ctx context.Context, f *model.File) error
	GetByID(ctx context.Context, id model.ID) (*model.File, error)
	// GetFirstBySha 按内容哈希取现存文件（上传去重：blob 已存在则不再写对象存储）
	GetFirstBySha(ctx context.Context, sha string, out *model.File) error
	// ListByOwner 个人空间文件列表（属主 + 用途过滤 + 分页），返回总数
	ListByOwner(ctx context.Context, userID model.ID, purposes []string, page, size int) ([]model.File, int64, error)
	// GetOwned 按 id 取本人文件（归属校验）
	GetOwned(ctx context.Context, id, userID model.ID) (*model.File, error)
	// Rename 重命名（仅本人）
	Rename(ctx context.Context, id, userID model.ID, name string) error
	// SoftDelete 软删（回收站语义）
	SoftDelete(ctx context.Context, id, userID model.ID) error
}

// ----- 项目 -----

type ProjectRepository interface {
	ListByUser(ctx context.Context, userID model.ID) ([]model.Project, error)
	Create(ctx context.Context, p *model.Project) error
	GetOwned(ctx context.Context, id, userID model.ID) (*model.Project, error)
	Update(ctx context.Context, p *model.Project) error
	Delete(ctx context.Context, id model.ID) error
	Touch(ctx context.Context, id model.ID, at time.Time) error
}

// ----- 审计 -----

type AuditRepository interface {
	Append(ctx context.Context, a *model.AuditLog) error
}

// ----- 会话 -----

type ConversationRepository interface {
	Create(ctx context.Context, conv *model.Conversation) error
	ListByUser(ctx context.Context, userID model.ID) ([]model.Conversation, error)
	// ListByUserProject 按项目过滤：projectID 为 nil 返回全部；nonil 只返回该项目（含未分组过滤语义见参数）
	ListByUserProject(ctx context.Context, userID model.ID, projectID *model.ID) ([]model.Conversation, error)
	// GetOwned 按 id 查询并校验归属；不属于该用户返回 ErrConversationNotFound
	GetOwned(ctx context.Context, id, userID model.ID) (*model.Conversation, error)
	// Delete 软删（回收站语义）；消息保留，彻底清除走"清空回收站"流程
	Delete(ctx context.Context, id model.ID) error
	Touch(ctx context.Context, id model.ID, at time.Time) error
	// SaveSummary 持久化历史压缩结果：摘要文本 + 已覆盖到的消息ID（含）
	SaveSummary(ctx context.Context, id model.ID, summary string, summaryUptoID model.ID) error
	// UpdateTitle 更新会话标题并标记已生成（AI 自动命名）
	UpdateTitle(ctx context.Context, id model.ID, title string) error
	// UpdateAgentID 切换会话的智能体（nil=默认助手）
	UpdateAgentID(ctx context.Context, id model.ID, agentID *model.ID) error
	// GetAssistantByUser 取该用户的助理会话；无则返回 nil
	GetAssistantByUser(ctx context.Context, userID model.ID) (*model.Conversation, error)
}

// ----- 消息 -----

type MessageRepository interface {
	Append(ctx context.Context, msg *model.Message) error
	ListByConversation(ctx context.Context, conversationID model.ID) ([]model.Message, error)
	// DeleteByConversation 物理删除（仅"彻底删除会话"调用；软删会话不调它）
	DeleteByConversation(ctx context.Context, conversationID model.ID) error
	// AttachFiles 建立消息-附件关联（message_files，纯关系硬删）
	AttachFiles(ctx context.Context, rows []model.MessageFile) error
	// ListFilesByMessages 批量取若干消息的附件（含 files 元信息；files 已软删的行跳过）
	ListFilesByMessages(ctx context.Context, messageIDs []model.ID) (map[model.ID][]model.MessageFileView, error)
}

// ----- 用户沙箱（OpenSandbox 映射） -----

type SandboxRepository interface {
	// Create 写入映射行；该用户已有 active 沙箱时返回 ErrSandboxActiveExists
	Create(ctx context.Context, s *model.Sandbox) error
	// GetActiveByUser 取该用户的活跃沙箱；无则返回 ErrSandboxNotFound
	GetActiveByUser(ctx context.Context, userID model.ID) (*model.Sandbox, error)
	// Touch 续期：刷新最近交互时间与过期时间（只对 active 行生效）
	Touch(ctx context.Context, id model.ID, idle time.Duration) error
	// MarkClosed 置 closed（带 active 条件防误关新沙箱）；返回是否生效
	MarkClosed(ctx context.Context, id model.ID, reason string) (bool, error)
	// ListExpired 取全部已过期的 active 行（GC 扫描用）
	ListExpired(ctx context.Context, now time.Time) ([]model.Sandbox, error)
	// DeleteClosedBefore 物理清理早于 at 的 closed 行
	DeleteClosedBefore(ctx context.Context, at time.Time) error
}

// ----- 异步任务 -----

type TaskRepository interface {
	Create(ctx context.Context, task *model.Task) error
	GetByID(ctx context.Context, id model.ID) (*model.Task, error)
	// TryMarkRunning 把 queued 置为 running；已不是 queued 返回 false（防重复执行）
	TryMarkRunning(ctx context.Context, id model.ID) (bool, error)
	UpdateStatus(ctx context.Context, id model.ID, status, errMsg string) error
	// UpdateProgress 更新进度百分比（doc_parse 等长任务）
	UpdateProgress(ctx context.Context, id model.ID, progress int) error
	// GetActiveChatByConversation 查会话进行中的 chat 任务（至多一条，无则返回 nil）
	GetActiveChatByConversation(ctx context.Context, conversationID model.ID) (*model.Task, error)
}

// ----- 任务事件日志（SSE 断线重连回放） -----

type TaskEventRepository interface {
	// Append 批量写入（幂等：(task_id,seq) 冲突跳过）
	Append(ctx context.Context, rows []model.TaskEvent) error
	// ListByTask 按 seq 升序取全部事件（attach 回放用）
	ListByTask(ctx context.Context, taskID model.ID) ([]model.TaskEvent, error)
	// DeleteByTask 清理单个任务的全部事件（终态后延迟调用，保留回放窗口）
	DeleteByTask(ctx context.Context, taskID model.ID) error
	// DeleteBefore 清理早于 at 的事件行（worker 崩溃残留兜底清扫）
	DeleteBefore(ctx context.Context, at time.Time) error
}

// ----- 个人记忆文档 -----

type MemoryDocRepository interface {
	// GetByUser 取该用户的记忆文档；无则返回 nil
	GetByUser(ctx context.Context, userID model.ID) (*model.MemoryDoc, error)
	// Upsert 写入（user_id 冲突更新 enabled/content）
	Upsert(ctx context.Context, doc *model.MemoryDoc) error
}

// ----- 助理（通道绑定 + 企业设置） -----

type AssistantChannelRepository interface {
	// GetByUserType 取该用户某通道的绑定行；无则返回 nil
	GetByUserType(ctx context.Context, userID model.ID, channelType string) (*model.AssistantChannel, error)
	// ListByType 取某通道的全部绑定行（worker 对账用）
	ListByType(ctx context.Context, channelType string) ([]model.AssistantChannel, error)
	// Upsert 写入绑定行（冲突更新）
	Upsert(ctx context.Context, row *model.AssistantChannel) error
	// UpdateStatus 更新通道状态（含二维码/错误清写）
	UpdateStatus(ctx context.Context, userID model.ID, channelType, status, qr, errMsg string) error
	// UpdateWxID 记录绑定微信的 wxid（worker 首条消息学习写入）
	UpdateWxID(ctx context.Context, userID model.ID, channelType, wxID string) error
}

// ----- 定时任务 -----

type ScheduledTaskRepository interface {
	// GetOwned 取本人的定时任务；不存在/非本人返回 ErrScheduledNotFound
	GetOwned(ctx context.Context, id, userID model.ID) (*model.ScheduledTask, error)
	// ListByUser 用户的全部定时任务
	ListByUser(ctx context.Context, userID model.ID) ([]model.ScheduledTask, error)
	Create(ctx context.Context, t *model.ScheduledTask) error
	Update(ctx context.Context, t *model.ScheduledTask) error
	// SetStatus 状态切换；resume 时可带新 next_run_at
	SetStatus(ctx context.Context, id model.ID, status string, nextRunAt *time.Time) error
	Delete(ctx context.Context, id model.ID) error
	// CountActive 活跃任务数（上限校验）
	CountActive(ctx context.Context, userID model.ID) (int64, error)
	// ListDue 到期任务（调度扫描）
	ListDue(ctx context.Context, now time.Time) ([]model.ScheduledTask, error)
	// Claim 乐观锁认领（next_run_at 前移，仅当仍等于旧值）
	Claim(ctx context.Context, id model.ID, oldNext, newNext time.Time) (bool, error)
	// FinishRun 更新最近执行结果
	FinishRun(ctx context.Context, id model.ID, status, errMsg string) error
}

type ScheduledTaskRunRepository interface {
	Create(ctx context.Context, run *model.ScheduledTaskRun) error
	GetByID(ctx context.Context, id model.ID) (*model.ScheduledTaskRun, error)
	// Finish 执行收尾（状态/输出/错误/耗时/结束时间）
	Finish(ctx context.Context, id model.ID, status, output, errStr string, durationMs int, finishedAt time.Time) error
	// ListByUser 执行记录分页（taskID=0 全部）
	ListByUser(ctx context.Context, f RunFilter) ([]model.ScheduledTaskRun, int64, error)
	// DeleteByTask 删除任务时连记录删
	DeleteByTask(ctx context.Context, taskID model.ID) error
}

type OrgSettingRepository interface {
	// Get 取企业设置；无则返回 nil
	Get(ctx context.Context, orgID model.ID, key string) (*model.OrgSetting, error)
	// Upsert 写入（org_id+key 冲突更新 value）
	Upsert(ctx context.Context, row *model.OrgSetting) error
}

// ----- 事务 -----

// TxRunner 事务接口：service 编排多个仓储写入时使用，保证原子性。
// 实现见 db.go（事务句柄藏在 ctx 里，仓储自动沿用）。
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}
