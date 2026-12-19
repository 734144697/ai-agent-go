package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"gorm.io/gorm"

	"ai-agent-go/server/internal/agent"
	"ai-agent-go/server/internal/channel"
	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/cryptox"
	"ai-agent-go/server/internal/idgen"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/queue"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/safe"
	"ai-agent-go/server/internal/sandbox"
	"ai-agent-go/server/internal/service"
	"ai-agent-go/server/internal/storage"
	"ai-agent-go/server/internal/task"
	"ai-agent-go/server/internal/vector"
)

/*
 * Worker 进程入口：从队列取任务（对话生成 / 文档解析）、调大模型、流式发布事件、落库。
 * 与 api 进程完全独立：api 挂了任务数据不丢，worker 重启后继续消费。
 * 注意：worker 不做表迁移（由 api 进程负责），启动前请先启动 api。
 */
func main() {
	cfg, err := config.Load()
	if err != nil {
		println("读取配置失败: " + err.Error())
		os.Exit(1)
	}
	logger.Init(cfg.Log, "worker")
	log := logger.L
	log.Info("worker starting", "model", cfg.OpenAI.Model)

	// 雪花 ID：worker 也会写库（assistant 消息/切片等），同样必须初始化
	if err := idgen.Init(cfg.SnowflakeNodeID); err != nil {
		log.Error("idgen init error", "err", err)
		os.Exit(1)
	}

	// 数据库（只连接，不迁移——迁移是 api 进程的职责；SQL 日志同 api 配置）
	db, err := repository.Open(cfg.PGDSN, repository.SQLLogConfig{
		Enabled: cfg.Log.SQL.Enabled,
		Level:   cfg.Log.SQL.Level,
		SlowMs:  cfg.Log.SQL.SlowMs,
	})
	if err != nil {
		log.Error("database error", "err", err)
		os.Exit(1)
	}

	// agent：大模型调用（对话生成，含 cozeloop 观测）
	runner, err := agent.New(context.Background(), cfg, db)
	if err != nil {
		log.Error("agent init error", "err", err)
		os.Exit(1)
	}

	// 文档解析依赖：对象存储 / 向量库 / 加密器 / 文件与模型服务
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
	encryptKey := cfg.EncryptKey
	if encryptKey == "" {
		encryptKey = cfg.JWTSecret
	}
	cipher, err := cryptox.New(encryptKey)
	if err != nil {
		log.Error("cipher init error", "err", err)
		os.Exit(1)
	}
	fileSvc := &service.FileService{Files: repository.NewFileRepo(db), Store: store, MaxSize: cfg.UploadMaxSize}
	modelSvc := &service.ModelProviderService{Providers: repository.NewModelProviderRepo(db), Cipher: cipher}
	mcpSvc := &service.McpService{Mcps: repository.NewMcpRepo(db), Cipher: cipher}
	// 知识检索面（agent 运行时 search_knowledge 工具）：个人库 ∪ agent 挂载库。
	// worker 只消费检索（RetrieveForAgent），入队/审计等 API 侧能力不装配。
	kbSvc := &service.KbService{
		Kbs:       repository.NewKbRepo(db),
		Docs:      repository.NewKbDocRepo(db),
		Chunks:    repository.NewKbChunkRepo(db),
		Files:     repository.NewFileRepo(db),
		Providers: repository.NewModelProviderRepo(db),
		Agents:    repository.NewAgentRepo(db),
		Tx:        repository.NewTxManager(db),
		Vector:    vec,
		FilesSvc:  fileSvc,
		Models:    modelSvc,
	}
	// 个人记忆面：对话后沉淀（Extract）+ 上下文注入（Retrieve）
	memSvc := &service.MemoryService{
		MemoryDocs: repository.NewMemoryDocRepo(db),
		Providers:  repository.NewModelProviderRepo(db),
		Models:     modelSvc,
		Vector:     vec,
	}
	// 助理面：懒建 agent/会话 + 微信消息入队（worker 也持队列客户端做 producer）
	assistantSvc := &service.AssistantService{
		Agents: repository.NewAgentRepo(db), Convs: repository.NewConversationRepo(db), Msgs: repository.NewMessageRepo(db),
		Channels: repository.NewAssistantChannelRepo(db), Settings: repository.NewOrgSettingRepo(db),
		Skills: repository.NewSkillRepo(db), Mcps: repository.NewMcpRepo(db),
	}
	chatSvc := &service.ChatService{
		Convs: repository.NewConversationRepo(db), Msgs: repository.NewMessageRepo(db),
		Tasks: repository.NewTaskRepo(db), Files: repository.NewFileRepo(db),
		TaskEvents: repository.NewTaskEventRepo(db), Tx: repository.NewTxManager(db),
		Queue: queue.NewClient(cfg.Redis),
	}
	// 定时任务面：调度循环（到期认领 → 全新会话执行 → 入 chat 队列）
	schedSvc := &service.ScheduledService{
		Tasks: repository.NewScheduledTaskRepo(db), Runs: repository.NewScheduledTaskRunRepo(db),
		Convs: repository.NewConversationRepo(db), Msgs: repository.NewMessageRepo(db),
		TasksQ: repository.NewTaskRepo(db), Agents: repository.NewAgentRepo(db),
		Tx: repository.NewTxManager(db), Queue: queue.NewClient(cfg.Redis),
	}
	// 标书撰写面（bid_writer 内置工具后端）：沙箱文件解析 + 嵌套 LLM 起草 + docx 渲染
	bidSvc := &service.BidService{
		Files:     fileSvc,
		Kb:        kbSvc,
		Providers: repository.NewModelProviderRepo(db),
		Models:    modelSvc,
		Cfg:       *cfg,
	}
	// 软著材料面（copyright_docs）：代码扫描 + 申请表/源程序/用户手册三件套
	softDocSvc := &service.SoftDocService{
		Providers: repository.NewModelProviderRepo(db),
		Models:    modelSvc,
		Cfg:       *cfg,
	}
	// 合同审查面（contract_review）：分段审查 + 风险报告
	contractSvc := &service.ContractService{
		Providers: repository.NewModelProviderRepo(db),
		Models:    modelSvc,
		Cfg:       *cfg,
	}

	// DeepAgent 执行面：沙箱（每用户一个）+ skill/MCP 挂载消费 + 历史压缩。
	// SANDBOX_ENABLED=false 时 Deep.Sandbox 为 nil，chat 走纯文本降级路径。
	var deepRunner *agent.DeepRunner
	if cfg.Sandbox.Enabled {
		sandboxMgr := sandbox.NewManager(cfg.Sandbox, repository.NewSandboxRepo(db))
		sandboxMgr.StartGC() // 空闲沙箱回收（AI 回复后 30 分钟无交互销毁）
		// 系统连接（browser_rpa 工具的登录凭据来源；密码加密落库，取用时才解密）
		connSvc := &service.SystemConnectionService{
			Conns: repository.NewSystemConnectionRepo(db), Cipher: cipher,
		}
		deepRunner = &agent.DeepRunner{
			Agents:    repository.NewAgentRepo(db),
			Skills:    repository.NewSkillRepo(db),
			Providers: repository.NewModelProviderRepo(db),
			Mcps:      mcpSvc,
			Convs:     repository.NewConversationRepo(db),
			KbSearch:  kbSvc, // search_knowledge 工具（个人知识库 + agent 挂载库）
			Builtin: &agent.BuiltinTools{ // 内置工具（agent 级挂载）
				Scheduled: schedSvc, Connections: connSvc, WebSearch: cfg.WebSearch.Enabled,
				Bid: bidSvc, SoftDoc: softDocSvc, Contract: contractSvc,
			},
			Cipher:   cipher,
			Sandbox:  sandboxMgr,
			SkillDir: cfg.SkillDir,
			Cfg:      *cfg,
		}
		log.Info("sandbox enabled",
			"server", cfg.Sandbox.ServerURL, "image", cfg.Sandbox.Image,
			"idleTimeout", cfg.Sandbox.IdleTimeout.String())
	} else {
		log.Info("sandbox disabled, chat falls back to plain mode")
	}
	docHandler := &task.DocParseHandler{
		Docs:      repository.NewKbDocRepo(db),
		Kbs:       repository.NewKbRepo(db),
		Chunks:    repository.NewKbChunkRepo(db),
		Tasks:     repository.NewTaskRepo(db),
		Providers: repository.NewModelProviderRepo(db),
		Store:     store,
		Vector:    vec,
		Files:     fileSvc,
		Models:    modelSvc,
	}

	// 微信通道（iLink 直连）：常驻对账循环，扫码/收发/恢复都在本进程。
	// ILINK_TOKEN_DIR 为空 = 禁用（助理仍可在网页端使用）
	replies := map[string]channel.Replier{}
	if cfg.ILinkTokenDir != "" {
		wechatMgr := channel.NewWeChatManager(
			channel.WeChatConfig{TokenDir: cfg.ILinkTokenDir},
			repository.NewAssistantChannelRepo(db), assistantSvc, chatSvc, logger.L,
		)
		replies[wechatMgr.Name()] = wechatMgr
		wechatMgr.Start(context.Background())
		log.Info("wechat channel enabled", "tokenDir", cfg.ILinkTokenDir)
	} else {
		log.Info("wechat channel disabled (ILINK_TOKEN_DIR empty)")
	}

	// 队列消费（chat + docparse 两个队列）
	events := queue.NewEvents(cfg.Redis)
	defer events.Close()
	chatHandler := task.NewChatHandler(
		repository.NewTaskRepo(db),
		repository.NewConversationRepo(db),
		repository.NewMessageRepo(db),
		repository.NewTxManager(db),
		runner,
		deepRunner,
		events,
		fileSvc,
		repository.NewTaskEventRepo(db), // 事件日志（SSE 断线重连回放）
		repository.NewModelProviderRepo(db),
		modelSvc, // AI 自动命名用（org 默认 chat 供应商）
		memSvc,   // 个人记忆：检索注入 + 对话后沉淀
		schedSvc, // 定时任务：执行收尾记录 + 通道推送
		replies,  // 通道回执（助理微信等外部 IM）
	)
	// 定时任务调度循环（到期认领 → 全新会话执行）
	task.NewScheduler(schedSvc, logger.L, 0).Start(context.Background())
	// 任务事件残留清扫：终态后 2 分钟清理是常态路径，worker 崩溃等遗留的行在此兜底
	// （任务最长 15 分钟 + 清理延迟，清 1 小时前的行即够）
	sweepTaskEvents(db, logger.L)
	srv := queue.NewServer(cfg.Redis, cfg.Worker.Concurrency)

	go func() {
		quit := make(chan os.Signal, 1)
		signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
		<-quit
		log.Info("worker shutting down...")
		srv.Shutdown() // 停止取新任务，跑完在途任务
	}()

	log.Info("worker running", "queues", "chat+docparse")
	if err := srv.Run(chatHandler, docHandler); err != nil {
		log.Error("worker error", "err", err)
		os.Exit(1)
	}
	log.Info("bye")
}

// sweepTaskEvents 定期清理遗留的任务事件行（每小时一次，删 1 小时前的）。
// 常态路径是终态后 2 分钟由 ChatHandler 清理；这里只兜 worker 崩溃/清理失败留下的残渣。
func sweepTaskEvents(db *gorm.DB, log *slog.Logger) {
	repo := repository.NewTaskEventRepo(db)
	safe.Go(log, "worker.taskEventSweep", func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			if err := repo.DeleteBefore(ctx, time.Now().Add(-time.Hour)); err != nil {
				log.Warn("任务事件清扫失败", "err", err)
			}
			cancel()
		}
	})
}
