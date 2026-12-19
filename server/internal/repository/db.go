package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/model"
)

/*
 * db.go：连接、迁移、事务管理、错误翻译——repository 包的公共底座。
 *
 * 迁移顺序（存量库平滑升级的关键）：
 *   1. 清理不兼容的旧表（v3 用 uuid 主键的表，demo 数据直接丢弃重建）
 *   2. 新表先行（orgs/departments，无存量问题）
 *   3. 种子默认企业（老数据回填的目标）
 *   4. 存量 users 补列（可空列 + 回填，避免 AutoMigrate 对存量表加 NOT NULL 列失败）
 *   5. AutoMigrate 全部模型（雪花 ID 由应用侧生成，建表不依赖序列）
 *   6. 去掉存量表的自增序列默认值（老库遗留，应用侧生成 ID 后不再需要）
 *   7. 特殊唯一索引（gorm 表达不了的函数索引/部分索引）
 *   8. 表注释（gorm 只建列注释，表注释手动补）
 *
 * 全局禁外键：Open 里 DisableForeignKeyConstraintWhenMigrating，
 * 且模型不定义关联——关联完整性由代码层维护。
 */

// Open 连接 Postgres；sqlCfg 控制 SQL 日志（每个 SQL 的执行都会打印）
func Open(dsn string, sqlCfg SQLLogConfig) (*gorm.DB, error) {
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger:                                   newSQLLogger(sqlCfg),
		DisableForeignKeyConstraintWhenMigrating: true, // 禁止外键
	})
	if err != nil {
		return nil, fmt.Errorf("连接 postgres 失败: %w", err)
	}
	return db, nil
}

// Migrate 表结构迁移。只由 api 进程调用（worker 不迁移）。
func Migrate(db *gorm.DB) error {
	// 1. 丢弃 uuid 主键时代的旧表（demo 数据，与雪花 int64 主键不兼容）
	if err := dropLegacyUUIDTables(db); err != nil {
		return err
	}

	// 2. 新表先行
	if err := db.AutoMigrate(&model.Org{}, &model.Department{}); err != nil {
		return err
	}

	// 3. 种子默认企业（幂等）
	if err := seedDefaultOrg(db); err != nil {
		return err
	}

	// 4. 存量 users 补列 + 回填（仅老库需要；新库跳过）
	if err := patchLegacyUsers(db); err != nil {
		return err
	}

	// 5. 全量模型迁移
	if err := db.AutoMigrate(
		&model.User{}, &model.Role{}, &model.UserRole{},
		&model.ResourceGrant{},
		&model.Kb{}, &model.KbDoc{}, &model.KbChunk{},
		&model.Skill{}, &model.Mcp{}, &model.McpTool{},
		&model.Agent{}, &model.AgentKb{}, &model.AgentSkill{}, &model.AgentMcp{},
		&model.ModelProvider{},
		&model.Project{},
		&model.Conversation{}, &model.Message{}, &model.MessageFile{},
		&model.File{}, &model.FileFolder{},
		&model.Memory{}, &model.MemoryDoc{},
		&model.AssistantChannel{}, &model.OrgSetting{},
		&model.ScheduledTask{}, &model.ScheduledTaskRun{},
		&model.Sandbox{},
		&model.SystemConnection{},
		&model.Task{}, &model.TaskEvent{},
		&model.AuditLog{},
	); err != nil {
		return err
	}

	// 6. 全部雪花表去掉 id 自增序列默认值（老库存量遗留 + 历次迁移残留；
	// 主键一律应用侧生成，序列留着会诱导出"不带 ID 插入"的错误用法）。
	// 注意：复合主键表（user_roles/agent_kbs/agent_skills/agent_mcps/message_files）没有 id 列，不在此列。
	for _, table := range []string{
		"orgs", "departments", "users", "audit_logs",
		"roles",
		"resource_grants",
		"kbs", "kb_docs", "kb_chunks", "skills", "mcps", "mcp_tools",
		"agents",
		"model_providers",
		"projects", "conversations", "messages",
		"files", "file_folders", "memories", "tasks", "task_events", "sandboxes",
		"scheduled_tasks", "scheduled_task_runs", "system_connections",
	} {
		stmts := []string{
			fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN id DROP DEFAULT`, table),
			fmt.Sprintf(`DROP SEQUENCE IF EXISTS %s_id_seq`, table),
		}
		for _, stmt := range stmts {
			if err := db.Exec(stmt).Error; err != nil {
				return fmt.Errorf("清理自增序列失败 [%s]: %w", stmt, err)
			}
		}
	}

	// 7. 特殊唯一索引（函数索引/部分索引，gorm tag 表达不了）
	for _, stmt := range []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_users_email_lower ON users (lower(email))`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_users_phone ON users (phone) WHERE phone IS NOT NULL AND phone <> ''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_users_employee_no ON users (org_id, employee_no) WHERE employee_no IS NOT NULL AND employee_no <> ''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_dept_sibling_name ON departments (org_id, COALESCE(parent_id, 0), name)`,
		// 资源协作授权：同一资源对同一对象只允许一条授权（撤权=删行）
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_resource_grants ON resource_grants (resource_type, resource_id, grantee_type, grantee_id)`,
		// 资源授权反查索引（"共享给我的资源"列表查询，见 identity-design.md §6）
		`CREATE INDEX IF NOT EXISTS idx_resource_grants_grantee ON resource_grants (grantee_type, grantee_id, resource_type)`,
		// 功能角色：企业内编码唯一
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_roles_code ON roles (org_id, code)`,
		// 个人空间文件夹：同级不重名（软删的行不参与唯一性）
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_file_folder_sibling ON file_folders (org_id, owner_user_id, COALESCE(parent_id, 0), name) WHERE deleted_at IS NULL`,
		// MCP 工具缓存：同一连接内工具名唯一
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_mcp_tools ON mcp_tools (mcp_id, name)`,
		// 每用户只允许一个活跃沙箱（并发创建防重；closed 行不参与唯一性）
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_sandboxes_active_user ON sandboxes (user_id) WHERE status = 'active'`,
		// 每用户至多一个个人知识库（懒创建并发防重；软删行不参与唯一性）
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_kbs_personal_owner ON kbs (owner_user_id) WHERE personal AND deleted_at IS NULL`,
		// 每用户至多一个专属助理 Agent / 助理会话（懒创建并发防重；软删行不参与唯一性）
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_agents_personal_owner ON agents (owner_user_id) WHERE personal AND deleted_at IS NULL`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_conversations_assistant_user ON conversations (user_id) WHERE kind = 'assistant' AND deleted_at IS NULL`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("创建特殊索引失败: %w", err)
		}
	}

	// 同会话互斥索引换代：v3 对全部任务生效 → v4 只限定 chat 类型
	//（文档解析等任务可并发，不受会话互斥约束）
	if err := db.Exec(`DROP INDEX IF EXISTS uq_tasks_active_conversation`).Error; err != nil {
		return fmt.Errorf("删除旧任务互斥索引失败: %w", err)
	}
	if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uq_tasks_active_chat
		ON tasks (conversation_id) WHERE type = 'chat' AND status IN ('queued', 'running')`).Error; err != nil {
		return fmt.Errorf("创建任务互斥索引失败: %w", err)
	}

	// 存量助理 agent 补挂 browser_rpa：助理懒建时默认启用全部内置工具，browser_rpa
	// 上线前建好的助理只有旧清单（用户此前不可能主动关闭不存在的工具，补齐即对齐新默认）
	if err := db.Exec(`UPDATE agents SET builtin_tools = '["schedule_task","browser_rpa"]'::jsonb
		WHERE personal AND builtin_tools = '["schedule_task"]'::jsonb`).Error; err != nil {
		return fmt.Errorf("助理内置工具补挂失败: %w", err)
	}

	// 同上：web_search（联网搜索）上线，再补挂一层
	if err := db.Exec(`UPDATE agents SET builtin_tools = '["schedule_task","browser_rpa","web_search"]'::jsonb
		WHERE personal AND builtin_tools = '["schedule_task","browser_rpa"]'::jsonb`).Error; err != nil {
		return fmt.Errorf("助理内置工具补挂失败: %w", err)
	}

	// 8. 表注释（gorm 只生成列注释）
	tableComments := map[string]string{
		"orgs":               "企业表（=租户，SaaS化时org_id即tenant_id）",
		"departments":        "部门表（树形：parent_id邻接表+递归CTE，负责人leader_user_id是部门管理权限载体）",
		"users":              "用户表（账号=员工；不删除：离职=禁用，清理走后台匿名化任务）",
		"roles":              "功能角色表（RBAC：permissions为权限码数组，管平台管理能力；与resource_grants资源协作授权分工）",
		"user_roles":         "用户-角色绑定表（多对多，无外键，硬删）",
		"resource_grants":    "资源协作授权表（kb/mcp/skill/agent统一；org/dept/user三态授权+viewer/editor两级角色；撤权=硬删行立即生效）",
		"kbs":                "知识库表（容器；授权见resource_grants；文档在kb_docs，向量入向量库）",
		"kb_docs":            "知识库文档表（upload/text/url三来源；状态机pending/processing/ready/failed；软删同步删向量）",
		"kb_chunks":          "知识库切片表（切片主数据：text/table/image三类，image带image_file_id指向图片原件；硬删随文档重建）",
		"model_providers":    "模型配置表（chat/vlm/embedding/rerank四类；api_key加密落库；知识库与智能体从这里选模型）",
		"skills":             "技能表（指令+工具组合包，可挂载到agent；授权见resource_grants）",
		"mcps":               "MCP连接配置表（凭证加密落库；admin_only敏感连接仅管理员可挂载；授权见resource_grants）",
		"mcp_tools":          "MCP工具缓存表（连接成功后同步，重同步硬删重建）",
		"agents":             "agent表（组装者：prompt+模型+挂载kb/skill/mcp；只能挂自己角色≥viewer的资源；授权见resource_grants）",
		"agent_kbs":          "agent-知识库挂载关系表（多对多，无外键，硬删）",
		"agent_skills":       "agent-技能挂载关系表（多对多，无外键，硬删）",
		"agent_mcps":         "agent-MCP挂载关系表（多对多，无外键，硬删；Config为挂载级工具白名单等）",
		"projects":           "项目表（会话的工作台分组；v1个人工作台，将来团队共享复用resource_grants）",
		"conversations":      "会话表（归属用户；project_id分组；软删回收站语义，消息保留）",
		"messages":           "消息表（append-only；org_id冗余便于行级过滤；不单独软删，随会话彻底删除物理清除）",
		"message_files":      "消息附件表（多模态输入；file_id指向files；快照字段保证历史展示稳定）",
		"files":              "文件表（全平台统一物理文件事实源；个人空间=owner=me；内容寻址去重；软删回收站）",
		"file_folders":       "个人空间文件夹表（树形；同级不重名由部分唯一索引保证）",
		"memories":           "个人记忆表（对话提取的长期事实/偏好；向量入向量库；硬删同步删向量）",
		"memory_docs":        "个人记忆文档表（每用户一份markdown：AI自动沉淀+用户编辑；保存时切片入向量库）",
		"sandboxes":          "用户沙箱映射表（每用户一个OpenSandbox实例，跨全部会话复用；空闲超时由GC销毁；status承担生命周期）",
		"system_connections": "系统连接表（用户登记的外部系统登录入口：网址+账号+密码密文；供AI浏览器工具登录目标系统；软删）",
		"tasks":              "异步任务表（api入队/worker执行；chat类任务同会话互斥由部分唯一索引保证；终态TTL清理）",
		"task_events":        "任务事件日志（worker先落库再发布，SSE断线重连按seq回放；终态后延迟硬删）",
		"audit_logs":         "操作审计表（只追加不修改不删除；target_name为目标名称快照）",
	}
	for table, comment := range tableComments {
		if err := db.Exec(fmt.Sprintf(`COMMENT ON TABLE %s IS '%s'`, table, comment)).Error; err != nil {
			return fmt.Errorf("设置表注释失败: %w", err)
		}
	}
	// 存量补列的注释（gorm 对已存在列不补注释，手动补一次）
	columnComments := map[string]string{
		"users.org_id":         "所属企业ID（即租户，无外键）",
		"users.dept_id":        "所在部门ID，空=未分配（无外键）",
		"users.email":          "登录邮箱（大小写归一，唯一性由 lower(email) 函数索引保证）",
		"users.phone":          "手机号（可空，非空唯一）",
		"users.name":           "姓名",
		"users.avatar_url":     "头像地址",
		"users.job_title":      "职位",
		"users.employee_no":    "工号（企业内唯一，可空）",
		"users.is_org_admin":   "是否企业管理员（管企业一切）",
		"users.status":         "状态 active正常/suspended禁用",
		"users.last_login_at":  "最后登录时间",
		"resource_grants.role": "角色 viewer/editor（判定取最高：owner>editor>viewer；org admin视为editor）",
	}
	for column, comment := range columnComments {
		if err := db.Exec(fmt.Sprintf(`COMMENT ON COLUMN %s IS '%s'`, column, comment)).Error; err != nil {
			return fmt.Errorf("设置列注释失败: %w", err)
		}
	}

	return nil
}

// dropLegacyUUIDTables 丢弃 v3（uuid 主键时代）的表。
// 这些表的主键/关联列是 varchar(36)，与雪花 int64 不兼容，且承载的都是
// 未投产的 demo 数据（架构文档本就定位为"随新功能按需迁移"），直接 DROP 重建；
// users/orgs/departments（bigint 主键）的数据不受影响。
func dropLegacyUUIDTables(db *gorm.DB) error {
	// table → 判定不兼容的列（id 为 varchar 的表直接判 id；messages 的 id 本就是
	// bigint，但 conversation_id 是 varchar，判它）
	legacyChecks := map[string]string{
		"conversations":   "id",
		"tasks":           "id",
		"messages":        "conversation_id",
		"message_files":   "message_id",
		"kbs":             "id",
		"kb_docs":         "id",
		"skills":          "id",
		"mcps":            "id",
		"mcp_tools":       "id",
		"agents":          "id",
		"agent_kbs":       "agent_id",
		"agent_skills":    "agent_id",
		"agent_mcps":      "agent_id",
		"projects":        "id",
		"files":           "id",
		"file_folders":    "id",
		"memories":        "id",
		"resource_grants": "id",
	}
	for table, column := range legacyChecks {
		if !db.Migrator().HasTable(table) {
			continue
		}
		if !columnIsString(db, table, column) {
			continue // 已是 int64 结构（v4 建的表），不丢
		}
		if err := db.Exec(fmt.Sprintf(`DROP TABLE IF EXISTS %s CASCADE`, table)).Error; err != nil {
			return fmt.Errorf("丢弃旧表 %s 失败: %w", table, err)
		}
	}
	return nil
}

// columnIsString 列是否为字符串类型（varchar/text/uuid——v3 的 uuid 主键时代特征）
func columnIsString(db *gorm.DB, table, column string) bool {
	var dataType string
	db.Raw(`SELECT data_type FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`,
		table, column).Scan(&dataType)
	return dataType == "character varying" || dataType == "text" || dataType == "uuid"
}

// seedDefaultOrg 创建默认企业（幂等：已有任何企业则跳过）
func seedDefaultOrg(db *gorm.DB) error {
	var count int64
	if err := db.Model(&model.Org{}).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	return db.Create(&model.Org{Name: "默认企业", Slug: "default", Status: "active"}).Error
}

// patchLegacyUsers 老库 users 补列 + 回填（新库直接跳过）
func patchLegacyUsers(db *gorm.DB) error {
	if !db.Migrator().HasTable("users") {
		return nil // 全新库，AutoMigrate 直接建完整结构
	}

	patches := []string{
		// users 补列（全部可空，回填后再由 AutoMigrate 收紧）
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS org_id bigint`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS dept_id bigint`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS email varchar(255)`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS phone varchar(32)`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS name varchar(64)`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS avatar_url varchar(512)`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS job_title varchar(64)`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS employee_no varchar(32)`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS is_org_admin boolean NOT NULL DEFAULT false`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS status varchar(16) NOT NULL DEFAULT 'active'`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS last_login_at timestamptz`,
		// 旧 username 唯一索引删除（该字段已废弃，避免多用户空值冲突）
		`DROP INDEX IF EXISTS idx_users_username`,
		// 回填：挂到默认企业 + 生成邮箱/姓名
		`UPDATE users SET org_id = (SELECT id FROM orgs ORDER BY id LIMIT 1) WHERE org_id IS NULL`,
		`UPDATE users SET email = lower(username) || '@demo.local' WHERE (email IS NULL OR email = '') AND username IS NOT NULL`,
		`UPDATE users SET name = username WHERE (name IS NULL OR name = '') AND username IS NOT NULL`,
	}
	for _, stmt := range patches {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("存量补列失败 [%s]: %w", stmt, err)
		}
	}

	// 收紧 org_id 为 NOT NULL（回填后已无空值，幂等）
	return db.Exec(`ALTER TABLE users ALTER COLUMN org_id SET NOT NULL`).Error
}

// SeedAdmin 首次启动创建默认管理员（幂等）。
// 存量库：旧 admin 账号升级为企业管理员；新库：创建 admin@demo.local / 123456。
func SeedAdmin(db *gorm.DB) error {
	// 存量 admin 升级（幂等）
	if err := db.Exec(`UPDATE users SET is_org_admin = true WHERE username = 'admin'`).Error; err != nil {
		return err
	}

	var count int64
	if err := db.Model(&model.User{}).Where("email = ?", "admin@demo.local").Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	var org model.Org
	if err := db.Order("id").First(&org).Error; err != nil {
		return err
	}
	hash, err := bcryptHash("123456")
	if err != nil {
		return err
	}
	return db.Create(&model.User{
		OrgID:        org.ID,
		Email:        "admin@demo.local",
		Name:         "管理员",
		PasswordHash: hash,
		IsOrgAdmin:   true,
		Status:       model.UserActive,
	}).Error
}

// SeedModelProviders 首次启动用 .env 的 OPENAI_* 建默认 chat 模型配置（幂等：已有 chat 类型配置则跳过）。
// apiKey 传入的是已加密的密文（加密由调用方完成）；vlm/embedding/rerank 留给管理员在界面配置。
func SeedModelProviders(db *gorm.DB, encryptedKey, baseURL, seedModel string) error {
	if encryptedKey == "" || seedModel == "" {
		return nil
	}
	var count int64
	if err := db.Model(&model.ModelProvider{}).Where("model_type = ?", model.ModelTypeChat).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	var org model.Org
	if err := db.Order("id").First(&org).Error; err != nil {
		return err
	}
	return db.Create(&model.ModelProvider{
		OrgID:     org.ID,
		Name:      "默认对话模型",
		ModelType: model.ModelTypeChat,
		BaseURL:   baseURL,
		APIKey:    encryptedKey,
		ModelName: seedModel,
		IsDefault: true,
		Status:    model.ProviderActive,
	}).Error
}

// ----- 事务管理：biz 层 TxRunner 接口的实现 -----

type txKey struct{}

// TxManager gorm 事务管理器：事务句柄藏在 ctx 中，仓储经 dbFrom 自动沿用
type TxManager struct{ db *gorm.DB }

func NewTxManager(db *gorm.DB) *TxManager { return &TxManager{db: db} }

func (m *TxManager) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, txKey{}, tx))
	})
}

// dbFrom 仓储统一入口：事务上下文里返回事务句柄，否则返回带 ctx 的基础连接
func dbFrom(ctx context.Context, base *gorm.DB) *gorm.DB {
	if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok {
		return tx
	}
	return base.WithContext(ctx)
}

// ----- 错误翻译 -----

var (
	ErrUserNotFound             = errs.New(400, "用户名或密码错误")
	ErrConversationNotFound     = errs.NotFound("会话不存在")
	ErrActiveTaskExists         = errs.New(409, "上一条回复还在生成中，请稍候")
	ErrSandboxNotFound          = errs.NotFound("沙箱不存在")
	ErrSandboxActiveExists      = errs.New(409, "该用户的沙箱已存在")
	ErrScheduledNotFound        = errs.NotFound("定时任务不存在")
	ErrSystemConnectionNotFound = errs.NotFound("系统连接不存在")
)

// translateNotFound gorm NotFound → 业务错误
func translateNotFound(err error, biz error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return biz
	}
	return err
}

// isUniqueViolation Postgres 唯一索引冲突（SQLSTATE 23505）
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
