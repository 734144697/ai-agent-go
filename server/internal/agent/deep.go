package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	openaimodel "github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/middlewares/skill"
	"github.com/cloudwego/eino/adk/middlewares/summarization"
	"github.com/cloudwego/eino/adk/prebuilt/deep"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	mcpclient "github.com/mark3labs/mcp-go/client"

	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/cryptox"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/sandbox"
	"ai-agent-go/server/internal/service"
)

/*
 * deep.go：eino DeepAgent 运行时（worker 进程内按任务组装）。
 *
 * 与 agent.go 的分工：
 *   - agent.go  ChatRunner：无沙箱降级路径（纯文本对话）；
 *   - deep.go   DeepRunner：沙箱 + skill 渐进式披露 + MCP 工具 + 历史压缩的完整 Agent。
 *
 * 每轮对话一个 DeepSession：
 *   Begin  → 取沙箱、挂技能目录、拨 MCP、解析模型、组装 deepagent（惰性，Stream 时构建）
 *   Stream → adk.Runner 流式执行，输出扩展 Chunk（delta/thinking/tool_start/tool_end/command）
 *   Close  → 关 MCP 连接
 * 附件推送、产物回收、沙箱 Touch 由 task 层用 session.Instance 完成。
 */

// 默认历史压缩触发阈值（agent 未配置时的全局默认）
const defaultTriggerTokens = 100_000

// DeepRunner DeepAgent 执行面（worker 进程单例）
type DeepRunner struct {
	Agents    repository.AgentRepository
	Skills    repository.SkillRepository
	Providers repository.ModelProviderRepository
	Mcps      *service.McpService
	Convs     repository.ConversationRepository
	// KbSearch 知识检索面（nil=未装配）：注入 search_knowledge 工具，
	// 覆盖个人知识库 + agent 挂载库（service.KbService.RetrieveForAgent）
	KbSearch KbSearcher
	// Builtin 内置工具注册表（nil=未装配）：按 agent.builtin_tools 启用清单注入
	// 平台内置能力（定时任务管理等），见 builtin.go
	Builtin  *BuiltinTools
	Cipher   *cryptox.Cipher
	Sandbox  *sandbox.Manager // nil=沙箱未启用（Stream 直接报错，由 task 层走降级）
	SkillDir string
	Cfg      config.Config
}

// DeepParams 一轮 DeepAgent 对话的输入
type DeepParams struct {
	OrgID        model.ID
	UserID       model.ID
	Conversation model.Conversation // 已加载的会话（AgentID/Summary/SummaryUptoID）
	UserText     string             // 本轮用户输入（已存库）
	History      []model.Message    // 全部历史（不含本轮；按时间正序，user/assistant）
	// MemoryNote 长期记忆注入（task 层向量检索命中后拼装；空=无记忆或不启用）
	MemoryNote string
	// OnCompress 历史被压缩后回调（task 层持久化 summary + 覆盖到的消息ID），可为 nil
	OnCompress func(summary string, summaryUptoID model.ID)
}

// DeepSession 一次 DeepAgent 执行的会话状态
type DeepSession struct {
	r          *DeepRunner
	params     *DeepParams
	Instance   sandbox.Instance // 沙箱执行面（task 层推附件/回收产物用）
	SandboxRow *model.Sandbox   // 沙箱 DB 行（task 层 Touch 用）
	ModelName  string

	mcpClis   []*mcpclient.Client
	mcpMounts []mcpMount
	hasSkills bool
	// 压缩配置（Begin 时从 agent 配置解析）
	compressEnabled bool
	compressTrigger int
	modelCfg        *service.AgentModelConfig
	systemPrompt    string
	agentName       string
	attachmentsNote string
	// builtinTools agent 启用的内置工具名（Begin 时从 agent 配置解析）
	builtinTools []string
}

// Begin 准备执行：取沙箱 + 挂技能 + 拨 MCP（不调模型）。
// 返回的 session 必须配对调用 Close。
func (r *DeepRunner) Begin(ctx context.Context, p *DeepParams) (*DeepSession, error) {
	ins, row, err := r.Sandbox.Acquire(ctx, p.OrgID, p.UserID)
	if err != nil {
		return nil, fmt.Errorf("获取沙箱失败: %w", err)
	}
	sess := &DeepSession{
		r:          r,
		params:     p,
		Instance:   ins,
		SandboxRow: row,
	}
	if err := sess.resolveAgent(ctx); err != nil {
		sess.Close(ctx)
		return nil, err
	}
	if err := sess.mountSkills(ctx); err != nil {
		// 技能挂载失败不阻断对话：记日志继续（模型少几个技能）
		logger.From(ctx).Warn("技能挂载失败，跳过", "err", err)
		sess.hasSkills = false
	}
	if err := sess.dialMcps(ctx); err != nil {
		// MCP 拨号失败同理：该连接的工具缺失，其余继续
		logger.From(ctx).Warn("MCP 连接失败，跳过对应工具", "err", err)
	}
	return sess, nil
}

// resolveAgent 解析 agent 配置（提示词/模型/压缩）
func (s *DeepSession) resolveAgent(ctx context.Context) error {
	p := s.params
	if p.Conversation.AgentID == nil {
		return nil
	}
	a, err := s.r.Agents.GetByID(ctx, *p.Conversation.AgentID, p.OrgID)
	if err != nil {
		return fmt.Errorf("加载智能体配置失败: %w", err)
	}
	s.systemPrompt = a.SystemPrompt
	s.agentName = a.Name
	s.builtinTools = a.BuiltinToolList()
	if a.ModelConfig != "" {
		cfg := service.ParseAgentModelConfig(a.ModelConfig)
		s.modelCfg = &cfg
		if cfg.Compression != nil {
			s.compressEnabled = cfg.Compression.Enabled
			s.compressTrigger = cfg.Compression.TriggerTokens
		}
	}
	return nil
}

// mountSkills 把挂载的技能目录复制进沙箱 /skills/{skillID}/
// （zip 技能带辅助脚本整体复制；手写技能合成带 frontmatter 的 SKILL.md）。
// skill 中间件只扫 BaseDir 的一级子目录，每目录一个 SKILL.md。
func (s *DeepSession) mountSkills(ctx context.Context) error {
	p := s.params
	if p.Conversation.AgentID == nil {
		return nil
	}
	skillIDs, err := s.r.Agents.ListSkillIDs(ctx, *p.Conversation.AgentID)
	if err != nil {
		return err
	}
	if len(skillIDs) == 0 {
		return nil
	}
	for _, id := range skillIDs {
		sk, err := s.r.Skills.GetByID(ctx, id, p.OrgID)
		if err != nil || sk.Status != "active" {
			continue
		}
		src := filepath.Join(s.r.SkillDir, fmt.Sprintf("%d", id), sk.EntryDir)
		dst := fmt.Sprintf("/skills/%d", id)
		if err := s.copyTree(ctx, src, dst); err != nil {
			return fmt.Errorf("复制技能 %s 失败: %w", sk.Name, err)
		}
		// 手写技能没有磁盘文件：用 DB 内容合成 SKILL.md（补 frontmatter，
		// skill 中间件靠 name/description 做渐进式披露的元信息）
		if sk.FileID == nil {
			content := sk.Content
			if !strings.HasPrefix(strings.TrimSpace(content), "---") {
				content = fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s",
					sk.Name, sk.Description, content)
			}
			if err := s.Instance.Upload(ctx, dst+"/SKILL.md", strings.NewReader(content)); err != nil {
				return fmt.Errorf("写入技能 %s 失败: %w", sk.Name, err)
			}
		}
	}
	s.hasSkills = true
	return nil
}

// copyTree 复制本地目录树到沙箱（跳过超大文件；目录不存在则跳过）
func (s *DeepSession) copyTree(ctx context.Context, srcDir, dstDir string) error {
	root, err := os.Open(srcDir) //nolint:gosec // 技能目录由服务端解压时生成
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer root.Close()
	entries, err := root.ReadDir(-1)
	if err != nil {
		return err
	}
	if err := s.Instance.MkdirAll(ctx, dstDir); err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			if err := s.copyTree(ctx, filepath.Join(srcDir, e.Name()), dstDir+"/"+e.Name()); err != nil {
				return err
			}
			continue
		}
		info, err := e.Info()
		if err != nil || info.Size() > s.r.Cfg.Sandbox.MaxFileBytes {
			continue
		}
		f, err := os.Open(filepath.Join(srcDir, e.Name())) //nolint:gosec
		if err != nil {
			continue
		}
		uploadErr := s.Instance.Upload(ctx, dstDir+"/"+e.Name(), f)
		f.Close()
		if uploadErr != nil {
			return uploadErr
		}
	}
	return nil
}

// dialMcps 拨通挂载的 MCP 连接并缓存 client（工具在 Stream 时转换）
func (s *DeepSession) dialMcps(ctx context.Context) error {
	p := s.params
	if p.Conversation.AgentID == nil {
		return nil
	}
	mounts, err := s.r.Agents.ListMcps(ctx, *p.Conversation.AgentID)
	if err != nil {
		return err
	}
	var lastErr error
	for _, mount := range mounts {
		m, err := s.r.Mcps.Mcps.GetByID(ctx, mount.McpID, p.OrgID)
		if err != nil || m.Status != "active" {
			continue
		}
		cli, err := s.r.Mcps.DialRuntime(ctx, m)
		if err != nil {
			lastErr = fmt.Errorf("MCP[%s] 连接失败: %w", m.Name, err)
			continue
		}
		// 挂载级白名单（agent_mcps.config.tools）+ 连接级停用工具（mcp_tools.enabled）
		whitelist := service.ParseMcpToolWhitelist(mount.Config)
		disabled := map[string]bool{}
		if tools, err := s.r.Mcps.Mcps.ListTools(ctx, m.ID); err == nil {
			for _, t := range tools {
				if !t.Enabled {
					disabled[t.Name] = true
				}
			}
		}
		s.mcpClis = append(s.mcpClis, cli)
		s.mcpMounts = append(s.mcpMounts, mcpMount{cli: cli, whitelist: whitelist, disabled: disabled})
	}
	return lastErr
}

type mcpMount struct {
	cli       *mcpclient.Client
	whitelist map[string]bool
	disabled  map[string]bool
}

// Close 释放会话资源（MCP 连接）；沙箱不动（生命周期归 Manager）
func (s *DeepSession) Close(ctx context.Context) {
	for _, cli := range s.mcpClis {
		_ = cli.Close()
	}
	s.mcpClis = nil
}

// buildModel 解析模型配置 → eino ChatModel。
// 优先级：agent.ModelConfig.providerId > org 默认 chat 供应商 > .env
func (s *DeepSession) buildModel(ctx context.Context) (*openaimodel.ChatModel, string, error) {
	var providerID model.ID
	if s.modelCfg != nil && s.modelCfg.ProviderID != "" {
		var pid int64
		if _, err := fmt.Sscanf(s.modelCfg.ProviderID, "%d", &pid); err != nil {
			return nil, "", fmt.Errorf("模型配置 ID 非法")
		}
		providerID = pid
	} else if p, err := s.r.Providers.GetDefault(ctx, s.params.OrgID, model.ModelTypeChat); err == nil {
		providerID = p.ID
	}

	var temperature *float32
	if s.modelCfg != nil && s.modelCfg.Temperature > 0 {
		t := float32(s.modelCfg.Temperature)
		temperature = &t
	}

	if providerID != 0 {
		p, err := s.r.Providers.GetByID(ctx, providerID, s.params.OrgID)
		if err != nil {
			return nil, "", fmt.Errorf("加载模型配置失败: %w", err)
		}
		if p.Status != model.ProviderActive {
			return nil, "", fmt.Errorf("模型配置 %s 已停用", p.Name)
		}
		apiKey, err := s.r.Cipher.Decrypt(p.APIKey)
		if err != nil {
			return nil, "", fmt.Errorf("模型密钥解密失败")
		}
		cm, err := openaimodel.NewChatModel(ctx, &openaimodel.ChatModelConfig{
			APIKey: apiKey, BaseURL: p.BaseURL, Model: p.ModelName, Temperature: temperature,
		})
		return cm, p.ModelName, err
	}

	// 兜底：.env 全局配置
	cm, err := openaimodel.NewChatModel(ctx, &openaimodel.ChatModelConfig{
		APIKey: s.r.Cfg.OpenAI.APIKey, BaseURL: s.r.Cfg.OpenAI.BaseURL,
		Model: s.r.Cfg.OpenAI.Model, Temperature: temperature,
	})
	return cm, s.r.Cfg.OpenAI.Model, err
}

// SetAttachmentsNote 注入附件位置说明（task 层推完附件后调用）
func (s *DeepSession) SetAttachmentsNote(note string) { s.attachmentsNote = note }

// TranscriptPath 完整对话转录文件在沙箱内的路径（历史压缩后可回读）
func (s *DeepSession) TranscriptPath() string {
	return s.r.Cfg.Sandbox.Workspace + "/.transcript.md"
}

// ----- 流式执行 -----

// Stream 组装 DeepAgent 并流式执行本轮对话。
// 返回的 channel 必然以一个 done 或 error chunk 收尾后关闭（与 ChatRunner 语义一致）。
func (s *DeepSession) Stream(ctx context.Context) <-chan Chunk {
	ch := make(chan Chunk, 32)
	go func() {
		defer close(ch)
		defer func() {
			if r := recover(); r != nil {
				logger.From(ctx).Error("deep agent panic", "panic", r)
				ch <- Chunk{Kind: ChunkError, Text: "生成失败，请稍后重试"}
			}
		}()
		if err := s.stream(ctx, ch); err != nil {
			if ctx.Err() != nil {
				return // 上游取消：静默结束
			}
			logger.From(ctx).Error("deep agent failed", "err", err)
			ch <- Chunk{Kind: ChunkError, Text: "生成失败：" + firstLineMsg(err)}
		}
	}()
	return ch
}

// stream 实际执行逻辑（在 goroutine 中调用）
func (s *DeepSession) stream(ctx context.Context, ch chan<- Chunk) error {
	started := time.Now()

	// ① 模型
	cm, modelName, err := s.buildModel(ctx)
	if err != nil {
		return err
	}
	s.ModelName = modelName

	// ② 历史消息（全量 + 持久化摘要头）
	msgs := s.buildHistory()

	// ③ 组装中间件与工具
	var handlers []adk.ChatModelAgentMiddleware

	// 工具失败兜底（Codex 式健壮性）：命令非零退出/路径不存在/参数不匹配等
	// 预期内失败转文本结果回传模型自纠，不打断整个运行
	handlers = append(handlers, newToolRescueMiddleware())

	// skill 渐进式披露：提示词只带 name/description 清单，触发时经 skill 工具读全文
	if s.hasSkills {
		skillBackend, err := skill.NewBackendFromFilesystem(ctx, &skill.BackendFromFilesystemConfig{
			Backend: NewSandboxBackend(s.Instance, s.r.Cfg.Sandbox.Workspace),
			BaseDir: "/skills",
		})
		if err != nil {
			return fmt.Errorf("初始化技能后端失败: %w", err)
		}
		mw, err := skill.NewMiddleware(ctx, &skill.Config{Backend: skillBackend, UseChinese: true})
		if err != nil {
			return fmt.Errorf("初始化技能中间件失败: %w", err)
		}
		handlers = append(handlers, mw)
	}

	// 历史压缩（同 Codex auto-compact）：超阈值把旧消息压成摘要，全文可从转录文件回读
	if s.compressEnabled {
		trigger := s.compressTrigger
		if trigger <= 0 {
			trigger = defaultTriggerTokens
		}
		summMW, err := summarization.New(ctx, &summarization.Config{
			Model:              cm,
			Trigger:            &summarization.TriggerCondition{ContextTokens: trigger},
			TranscriptFilePath: s.TranscriptPath(),
			Finalize: func(ctx context.Context, original []*schema.Message, summary *schema.Message) ([]*schema.Message, error) {
				// 摘要持久化（落 conversations.summary，下次直接从摘要起步）
				if cb := s.params.OnCompress; cb != nil && summary != nil {
					cb(summary.Content, s.lastHistoryID())
				}
				return summarization.DefaultFinalize(ctx, original, summary)
			},
		})
		if err != nil {
			return fmt.Errorf("初始化历史压缩失败: %w", err)
		}
		handlers = append(handlers, summMW)
	}

	// MCP 工具
	var tools []tool.BaseTool
	for _, mount := range s.mcpMounts {
		ts, err := MCPTools(ctx, mount.cli, mount.whitelist, mount.disabled)
		if err != nil {
			logger.From(ctx).Warn("MCP 工具转换失败", "err", err)
			continue
		}
		tools = append(tools, ts...)
	}

	// 知识检索工具（个人知识库 + agent 挂载库；未装配知识面时跳过）
	if s.r.KbSearch != nil {
		if kt := NewKbSearchTool(s.r.KbSearch, s.params.OrgID, s.params.UserID, agentIDOf(s.params)); kt != nil {
			tools = append(tools, kt)
		}
	}

	// 内置工具（agent.builtin_tools 启用清单；注册表见 builtin.go）。
	// ins/convID：浏览器工具在会话沙箱内执行，按会话 ID 隔离标签页。
	// progress：长任务工具（标书撰写等）执行期间经独立通道把进度行转成 ChunkCommand
	// 发给调用方——前端终端卡片实时可见；转goroutine 在 stream 返回前排空，避免向已关闭
	// 的输出 channel 发送。
	progressCh := make(chan string, 64)
	var progressFwd sync.WaitGroup
	progressFwd.Add(1)
	go func() {
		defer progressFwd.Done()
		for line := range progressCh {
			ch <- Chunk{Kind: ChunkCommand, Text: line + "\n"}
		}
	}()
	defer func() {
		close(progressCh)
		progressFwd.Wait()
	}()
	tools = append(tools, s.r.Builtin.Build(s.builtinTools,
		s.params.OrgID, s.params.UserID, s.params.Conversation.AgentID,
		s.Instance, s.params.Conversation.ID, func(line string) {
			if strings.TrimSpace(line) == "" {
				return
			}
			select {
			case progressCh <- line:
			default: // 通道满时丢弃进度（不阻塞工具执行）
			}
		})...)

	deepAgent, err := deep.New(ctx, &deep.Config{
		Name:        orDefault(s.agentName, "deep-agent"),
		Description: "AI 助手（沙箱执行环境）",
		ChatModel:   cm,
		Instruction: s.systemPrompt, // 空则用 deep 内置中文默认提示
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{Tools: tools},
			// 子代理（task 工具）内部事件透传，流式才能看到子代理输出
			EmitInternalEvents: true,
		},
		Backend:        NewSandboxBackend(s.Instance, s.r.Cfg.Sandbox.Workspace), // ls/read/write/edit/glob/grep
		StreamingShell: NewSandboxShell(s.Instance),                              // execute 流式
		MaxIteration:   60,
		Handlers:       handlers,
	})
	if err != nil {
		return fmt.Errorf("组装 DeepAgent 失败: %w", err)
	}

	// ④ 执行并转发事件
	runner := adk.NewRunner(ctx, adk.RunnerConfig{Agent: deepAgent, EnableStreaming: true})
	return s.consume(ctx, runner.Run(ctx, msgs), ch, started)
}

// agentIDOf 会话当前 agent ID（无 agent 返回 0=默认助手）
func agentIDOf(p *DeepParams) model.ID {
	if p.Conversation.AgentID != nil {
		return *p.Conversation.AgentID
	}
	return 0
}

// buildHistory 全量历史 → eino 消息（含持久化摘要头 + 长期记忆 + 附件说明）
// sandboxEnvNote 沙箱环境约定（每次对话注入）：约束产物落盘位置，确保能被回收成
// 卡片/回发微信。见 task 包 artifactScanRoots——两边口径必须一致。
const sandboxEnvNote = "[系统提示] 沙箱环境约定：你的工作目录是 /workspace。需要产出文件（文档/表格/图片/压缩包等交付物）时，一律保存到 /workspace/outputs/ 目录（不存在则先创建），用户才能收到并下载这些文件。不要把产物写到 /mnt、/tmp 或其他任何路径。"

func (s *DeepSession) buildHistory() []*schema.Message {
	var msgs []*schema.Message
	// 沙箱环境约定：约束产物落盘位置——产物回收（task 包）只扫 /workspace 与
	// /mnt/user-data/outputs，写到别处的文件用户拿不到（模型有把输出放到
	// /mnt/user-data/outputs 的沙箱惯例，这里正向引导到 /workspace/outputs）
	msgs = append(msgs, schema.SystemMessage(sandboxEnvNote))
	if c := s.params.Conversation; c.Summary != "" && c.SummaryUptoID != nil {
		msgs = append(msgs, schema.SystemMessage(
			"以下是本会话更早对话的摘要（完整原文见沙箱内转录文件 "+s.TranscriptPath()+"）：\n"+c.Summary))
	}
	// 长期记忆注入（个人空间"个人记忆"，task 层检索命中后拼装）
	if note := s.params.MemoryNote; note != "" {
		msgs = append(msgs, schema.SystemMessage(note))
	}
	skipped := s.params.Conversation.SummaryUptoID
	for _, m := range s.params.History {
		if skipped != nil && m.ID <= *skipped {
			continue // 已被摘要覆盖
		}
		switch m.Role {
		case model.RoleUser:
			msgs = append(msgs, schema.UserMessage(m.Content))
		case model.RoleAssistant:
			if strings.TrimSpace(m.Content) != "" {
				msgs = append(msgs, schema.AssistantMessage(m.Content, nil))
			}
		}
	}
	userText := s.params.UserText
	if s.attachmentsNote != "" {
		userText += "\n\n" + s.attachmentsNote
	}
	msgs = append(msgs, schema.UserMessage(userText))
	return msgs
}

// lastHistoryID 压缩覆盖点的消息ID（本轮用户消息是最后一条历史）
func (s *DeepSession) lastHistoryID() model.ID {
	if n := len(s.params.History); n > 0 {
		return s.params.History[n-1].ID
	}
	return 0
}

// consume 消费 adk 事件迭代器，转成 Chunk 发给调用方
func (s *DeepSession) consume(ctx context.Context, iter *adk.AsyncIterator[*adk.AgentEvent], ch chan<- Chunk, started time.Time) error {
	var full strings.Builder
	// 工具调用参数在流式 chunk 里增量到达，按 callID 聚合，完整后发 tool_start
	startedTools := map[string]bool{}

	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}
		if ev.Err != nil {
			if full.Len() == 0 {
				return ev.Err
			}
			break // 已有部分内容，尽量交付
		}
		if ev.Output == nil || ev.Output.MessageOutput == nil {
			continue
		}
		mv := ev.Output.MessageOutput
		switch mv.Role {
		case schema.Assistant:
			if mv.MessageStream != nil {
				for {
					msg, err := mv.MessageStream.Recv()
					if err == io.EOF {
						break
					}
					if err != nil {
						return err
					}
					if msg == nil {
						continue
					}
					emitAssistantChunk(ch, msg, startedTools, &full)
				}
			} else if mv.Message != nil {
				emitAssistantChunk(ch, mv.Message, startedTools, &full)
			}
		case schema.Tool:
			// 工具结果（含 execute 的流式输出）
			name := mv.ToolName
			if mv.MessageStream != nil {
				var b strings.Builder
				for {
					msg, err := mv.MessageStream.Recv()
					if err == io.EOF {
						break
					}
					if err != nil {
						return err
					}
					if msg == nil {
						continue
					}
					b.WriteString(msg.Content)
					if name == "execute" && msg.Content != "" {
						// 命令输出实时转发（Codex 风格终端卡片）
						ch <- Chunk{Kind: ChunkCommand, Text: msg.Content}
					}
				}
				ch <- Chunk{Kind: ChunkToolEnd, ToolName: name, ToolContent: b.String()}
			} else if mv.Message != nil {
				ch <- Chunk{Kind: ChunkToolEnd, ToolName: name, ToolContent: mv.Message.Content}
			}
		}
	}
	if full.Len() == 0 {
		return fmt.Errorf("模型未返回内容")
	}
	ch <- Chunk{Kind: ChunkDone, Text: full.String(), Duration: time.Since(started).Milliseconds()}
	return nil
}

// emitAssistantChunk 处理一段 assistant 输出：思考/正文增量 + 工具调用发起
func emitAssistantChunk(ch chan<- Chunk, msg *schema.Message, startedTools map[string]bool, full *strings.Builder) {
	if msg == nil {
		return
	}
	if msg.ReasoningContent != "" {
		ch <- Chunk{Kind: ChunkThinking, Text: msg.ReasoningContent}
	}
	if msg.Content != "" {
		full.WriteString(msg.Content)
		ch <- Chunk{Kind: ChunkDelta, Text: msg.Content}
	}
	for _, call := range msg.ToolCalls {
		if call.Function.Name == "" || startedTools[call.ID] {
			continue
		}
		startedTools[call.ID] = true
		ch <- Chunk{
			Kind:     ChunkToolStart,
			ToolID:   call.ID,
			ToolName: call.Function.Name,
			ToolArgs: call.Function.Arguments,
		}
	}
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func firstLineMsg(err error) string {
	msg := err.Error()
	if idx := strings.IndexByte(msg, '\n'); idx >= 0 {
		msg = msg[:idx]
	}
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return msg
}
