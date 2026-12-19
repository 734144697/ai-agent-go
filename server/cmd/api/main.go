package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/cryptox"
	"ai-agent-go/server/internal/handler"
	"ai-agent-go/server/internal/idgen"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/queue"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/router"
	"ai-agent-go/server/internal/service"
	"ai-agent-go/server/internal/storage"
	"ai-agent-go/server/internal/vector"
)

/*
 * API 进程入口：接收 HTTP 请求、入队任务、转发 SSE。
 * 对话生成与文档解析在 worker 进程执行（cmd/worker），本进程只做中继。
 * 表结构迁移只在本进程做（repository.Migrate），worker 不迁移。
 */
func main() {
	cfg, err := config.Load()
	if err != nil {
		println("读取配置失败: " + err.Error())
		os.Exit(1)
	}
	logger.Init(cfg.Log, "api")
	log := logger.L
	log.Info("api starting", "port", cfg.Port, "storage", cfg.Storage.Provider, "vector", cfg.Vector.Provider)

	// 雪花 ID：全库主键来源，任何进程写入前必须初始化
	if err := idgen.Init(cfg.SnowflakeNodeID); err != nil {
		log.Error("idgen init error", "err", err)
		os.Exit(1)
	}

	// 数据库：连接 + 迁移 + 种子账号（SQL 日志开关由 LOG_SQL 控制）
	db, err := repository.Open(cfg.PGDSN, repository.SQLLogConfig{
		Enabled: cfg.Log.SQL.Enabled,
		Level:   cfg.Log.SQL.Level,
		SlowMs:  cfg.Log.SQL.SlowMs,
	})
	if err != nil {
		log.Error("database error", "err", err)
		os.Exit(1)
	}
	if err := repository.Migrate(db); err != nil {
		log.Error("migrate error", "err", err)
		os.Exit(1)
	}
	if err := repository.SeedAdmin(db); err != nil {
		log.Error("seed admin error", "err", err)
		os.Exit(1)
	}

	// 敏感字段加密密钥（回退 JWT_SECRET 派生）
	encryptKey := cfg.EncryptKey
	if encryptKey == "" {
		encryptKey = cfg.JWTSecret
	}
	cipher, err := cryptox.New(encryptKey)
	if err != nil {
		log.Error("cipher init error", "err", err)
		os.Exit(1)
	}
	// 默认 chat 模型配置种子（幂等；.env OPENAI_* → model_providers）
	if enc, err := cipher.Encrypt(cfg.OpenAI.APIKey); err == nil {
		if err := repository.SeedModelProviders(db, enc, cfg.OpenAI.BaseURL, cfg.OpenAI.Model); err != nil {
			log.Error("seed model providers error", "err", err)
		}
	}

	// 仓储
	tx := repository.NewTxManager(db)
	userRepo := repository.NewUserRepo(db)
	convRepo := repository.NewConversationRepo(db)
	msgRepo := repository.NewMessageRepo(db)
	taskRepo := repository.NewTaskRepo(db)
	taskEventRepo := repository.NewTaskEventRepo(db)
	deptRepo := repository.NewDepartmentRepo(db)
	roleRepo := repository.NewRoleRepo(db)
	grantRepo := repository.NewGrantRepo(db)
	providerRepo := repository.NewModelProviderRepo(db)
	kbRepo := repository.NewKbRepo(db)
	docRepo := repository.NewKbDocRepo(db)
	chunkRepo := repository.NewKbChunkRepo(db)
	skillRepo := repository.NewSkillRepo(db)
	mcpRepo := repository.NewMcpRepo(db)
	agentRepo := repository.NewAgentRepo(db)
	fileRepo := repository.NewFileRepo(db)
	projectRepo := repository.NewProjectRepo(db)
	auditRepo := repository.NewAuditRepo(db)

	// 业务服务
	accessSvc := service.NewAccessService(userRepo, roleRepo, grantRepo, deptRepo)
	auditSvc := &service.AuditService{Repo: auditRepo}
	queueClient := queue.NewClient(cfg.Redis)

	authSvc := &service.AuthService{Users: userRepo, Roles: roleRepo, Access: accessSvc, JWTSecret: cfg.JWTSecret}
	convSvc := &service.ConversationService{Convs: convRepo, Msgs: msgRepo, Projects: projectRepo, Agents: agentRepo, Tx: tx}
	chatSvc := &service.ChatService{Convs: convRepo, Msgs: msgRepo, Tasks: taskRepo, Files: fileRepo, TaskEvents: taskEventRepo, Tx: tx, Queue: queueClient}

	deptSvc := &service.DepartmentService{Depts: deptRepo, Users: userRepo, Tx: tx, Audit: auditSvc}
	roleSvc := &service.RoleService{Roles: roleRepo, Users: userRepo, Tx: tx, Access: accessSvc, Audit: auditSvc}
	userSvc := &service.UserService{Users: userRepo, Roles: roleSvc, Tx: tx, Audit: auditSvc}
	modelSvc := &service.ModelProviderService{Providers: providerRepo, Tx: tx, Cipher: cipher, Audit: auditSvc}

	// 可插拔基础设施（对象存储 / 向量库）
	events := queue.NewEvents(cfg.Redis)
	defer events.Close()
	store, err := storage.New(context.Background(), cfg.Storage, logger.L)
	if err != nil {
		log.Error("storage init error", "err", err)
		os.Exit(1)
	}
	vec, err := vector.New(context.Background(), cfg.Vector, vector.GormDB{DB: db})
	if err != nil {
		log.Error("vector init error", "err", err)
		os.Exit(1)
	}

	fileSvc := &service.FileService{Files: fileRepo, Store: store, MaxSize: cfg.UploadMaxSize}
	grantSvc := &service.GrantService{Grants: grantRepo, Users: userRepo, Depts: deptRepo, Agents: agentRepo, Kbs: kbRepo, Skills: skillRepo, Mcps: mcpRepo, Access: accessSvc, Audit: auditSvc}
	kbSvc := &service.KbService{
		Kbs: kbRepo, Docs: docRepo, Chunks: chunkRepo, Files: fileRepo, Providers: providerRepo,
		Tasks: taskRepo, Agents: agentRepo, Grants: grantRepo, Tx: tx, Queue: queueClient,
		Vector: vec, FilesSvc: fileSvc, Models: modelSvc, Access: accessSvc, Audit: auditSvc,
		MaxUpload: cfg.UploadMaxSize,
	}
	skillSvc := &service.SkillService{Skills: skillRepo, Agents: agentRepo, Grants: grantRepo, Tx: tx, Files: fileSvc, Access: accessSvc, Audit: auditSvc, SkillDir: cfg.SkillDir}
	mcpSvc := &service.McpService{Mcps: mcpRepo, Agents: agentRepo, Grants: grantRepo, Tx: tx, Cipher: cipher, Access: accessSvc, Audit: auditSvc}
	agentSvc := &service.AgentService{Agents: agentRepo, Kbs: kbRepo, Skills: skillRepo, Mcps: mcpRepo, Providers: providerRepo, Tx: tx, Access: accessSvc, Audit: auditSvc}
	projSvc := &service.ProjectService{Projects: projectRepo, Convs: convRepo, Tx: tx}
	memSvc := &service.MemoryService{
		MemoryDocs: repository.NewMemoryDocRepo(db), Providers: providerRepo, Models: modelSvc, Vector: vec,
	}
	assistantSvc := &service.AssistantService{
		Agents: agentRepo, Convs: convRepo, Msgs: msgRepo,
		Channels: repository.NewAssistantChannelRepo(db), Settings: repository.NewOrgSettingRepo(db),
		Skills: skillRepo, Mcps: mcpRepo,
	}
	// 定时任务（网页管理端；试运行入队走 chat 队列）
	schedSvc := &service.ScheduledService{
		Tasks: repository.NewScheduledTaskRepo(db), Runs: repository.NewScheduledTaskRunRepo(db),
		Convs: convRepo, Msgs: msgRepo, TasksQ: taskRepo, Agents: agentRepo,
		Tx: tx, Queue: queueClient,
	}
	// 系统连接（外部系统登录入口；密码加密落库）
	connSvc := &service.SystemConnectionService{
		Conns: repository.NewSystemConnectionRepo(db), Cipher: cipher,
	}

	// HTTP
	engine := router.New(cfg, &handler.Handler{
		Auth:         authSvc,
		Conversation: convSvc,
		Chat:         chatSvc,
		Events:       events,
		Dept:         deptSvc,
		Role:         roleSvc,
		User:         userSvc,
		Model:        modelSvc,
		Access:       accessSvc,
		Files:        fileSvc,
		Kb:           kbSvc,
		Skill:        skillSvc,
		Mcp:          mcpSvc,
		Agent:        agentSvc,
		Grant:        grantSvc,
		Proj:         projSvc,
		Memory:       memSvc,
		Assistant:    assistantSvc,
		Scheduled:    schedSvc,
		Connections:  connSvc,
	})
	srv := &http.Server{Addr: ":" + cfg.Port, Handler: engine}
	go func() {
		log.Info("server listening", "port", cfg.Port, "model", cfg.OpenAI.Model)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", "err", err)
			os.Exit(1)
		}
	}()

	// 优雅退出
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Info("shutting down...")
	_ = queueClient.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("shutdown error", "err", err)
	}
	log.Info("bye")
}
