# 架构说明（一页纸）

## 1. 两个进程，各管一件事

```
┌─────────────────────────┐         ┌─────────────────────────┐
│  cmd/api（API 进程）      │         │  cmd/worker（Worker 进程）│
│  接收 HTTP 请求           │         │  干重活：调大模型          │
│  把任务丢进队列            │ ──────► │  执行任务、发布事件        │
│  订阅事件 → 转发 SSE 给前端│ ◄────── │  结果落库                │
└─────────────────────────┘  队列/事件 └─────────────────────────┘
              │                            │
              └────────── Postgres ────────┘
```

**为什么分开？** 任务和 HTTP 连接解耦：用户关掉页面任务照常完成；worker 重启任务不丢；一个 worker 撑不住就多开几个；以后的长任务、沙箱执行都跑在 worker。

## 2. 一次对话的完整链路

```
前端 POST /chat/stream
  │
  │ ①  handler/chat.go      解析请求、鉴权
  │ ②  service/chat.go      PrepareChat：校验归属 → 事务(存用户消息+建任务记录)
  │ ③  handler              先订阅 Redis 事件流 task:{id}
  │ ④  service/chat.go      DispatchChat：任务入队（Asynq）
  ▼
worker task/chat_task.go    标记 running → 读历史 → 调 LLM 流式生成
  │                           每个 chunk 经事件流水线：先落库 task_events(seq) 再发布 Redis
  │                           完成后事务落库(assistant消息) → 任务置 done
  ▼
api handler 把 Redis 事件原样转成 SSE 推给前端（thinking/delta/done/error）
```

任何一步失败：任务置 failed + 发布 error 事件，前端不会干等。

### 2.2 SSE 断线恢复（刷新/切页后"刷新前所见=刷新后所见"）

```
worker task/chat_events.go  事件流水线：publish() → 攒批(20ms/32条) → 落库 task_events
                            → 成功后按序发布 Redis pubsub
                            不变式：任何已发布的事件必然已落库（回放无缺失的正确性基础）
前端 GET /conversations/:id/active-task   先查会话有无进行中任务（普通 JSON）
前端 GET /chat/attach/:taskId（SSE）      重新附着：
        ① 先订阅 pubsub（缓冲）→ ② 回放 task_events（按 seq，刷新前的思考/工具/增量全量还原）
        → ③ 续传实时事件（seq 去重）直到终态
清理：任务终态后 2 分钟硬删事件行（保留"刷新撞上完成瞬间"的回放窗口）；
      worker 崩溃残留由每小时清扫兜底（删 1 小时前的行）。
终态兜底：attach 时任务已终态且事件已清理 → 从 messages 表合成 done/cancelled/error 事件。
```

### 2.3 会话自动命名（AI 起名）

```
worker task/chat_title.go   首轮对话（conversations.title_generated=false）：
                            与回复生成并行调 org 默认 chat 供应商生成 ≤12 字标题，
                            失败回退用户消息前 20 字；终态事件(done/cancelled)携带 title 字段，
                            前端据此即时更新侧边栏。UpdateTitle 成功才置 title_generated。
```

### 2.1 Agent 执行面（沙箱启用时，SANDBOX_ENABLED=true）

```
worker task/chat_task.go
  │ ① DeepRunner.Begin：取沙箱（每用户一个，跨全部会话复用）→ 挂技能目录 → 拨 MCP
  │ ② 推本轮附件进沙箱 /workspace/uploads/{msgId}/ → 重写转录文件 → 快照工作区
  │ ③ deepagent 流式执行（事件转发 Redis → SSE）：
  │     thinking / delta / tool_start / tool_end / command / file
  │ ④ diff 产物扫描根（/workspace + /mnt/user-data/outputs——模型有后者这个
  │     沙箱惯例输出路径，提示词已正向引导到 /workspace/outputs，扫描兜底双保险）
  │     → 产物文件 DownloadFile → 对象存储 + files 表（mime 按扩展名推断）
  │     → 关联 assistant 消息；助理微信场景另将产物作为文件消息回发
  │ ⑤ 事务落库 → 沙箱续期（30 分钟无交互由 GC 销毁）
  ▼
internal/agent/deep.go   eino DeepAgent 组装：模型(providers表) + skill渐进式披露中间件
                         + summarization历史压缩中间件 + MCP工具 + 沙箱Backend/Shell
internal/sandbox/        OpenSandbox SDK 封装：Instance(命令/文件) + Manager(每用户一个/空闲回收)
```

- **skill 渐进式披露**（同 Codex）：提示词只放技能 name/description 清单，模型需要时调 `skill` 工具加载完整 SKILL.md；技能辅助脚本在沙箱 `/skills/{id}/` 按绝对路径访问。
- **历史压缩**（同 Codex auto-compact）：每轮带全量历史；上下文 token 超 agent 配置的阈值时由 summarization 中间件压缩成摘要（持久化到 conversations.summary+summary_upto_id），沙箱 `/workspace/.transcript.md` 保留完整记录可回读。
- **降级**：SANDBOX_ENABLED=false 时走旧纯文本路径（agent.go ChatRunner），行为不变。

## 3. 目录职责（新增文件先看这里）

| 目录 | 是干什么的 | 里面禁止出现 |
|---|---|---|
| `cmd/api/` | API 进程入口 | 业务逻辑 |
| `cmd/worker/` | Worker 进程入口 | 业务逻辑 |
| `internal/router/` | 路由注册 | 业务逻辑 |
| `internal/handler/` | HTTP 层：解析请求、调 service、返回响应 | 业务规则、SQL |
| `internal/service/` | 业务逻辑：规则、事务编排 | SQL、HTTP 细节 |
| `internal/repository/` | 数据库：接口在 interfaces.go，实现按表一个文件 | 业务规则、HTTP |
| `internal/model/` | 表结构，每张表一个文件（或集中 model.go） | 逻辑 |
| `internal/agent/` | 大模型调用（eino）：ChatRunner 纯文本降级 + DeepRunner DeepAgent 组装（沙箱/skill/MCP/压缩） | HTTP |
| `internal/aiclient/` | 模型 HTTP 客户端（chat/vlm/embedding/rerank，OpenAI 兼容 + 通用 rerank） | 业务概念 |
| `internal/docparse/` | 文档解析与切片（pdf/docx/pptx/xlsx → 统一块模型 → chunker） | DB/HTTP |
| `internal/cryptox/` | 敏感字段 AES-GCM 加解密（MCP 凭证/模型 api_key） | 业务概念 |
| `internal/queue/` | 队列（Asynq：chat+docparse）+ 事件流（Redis Pub/Sub） | 业务规则 |
| `internal/task/` | worker 执行的任务（对话生成 / 文档解析入库） | HTTP |
| `internal/sandbox/` | OpenSandbox 封装：Instance 执行面 + Manager 生命周期（每用户一个/空闲回收） | 业务规则 |
| `internal/storage/` | 对象存储：接口 + local/minio 实现 | 业务概念 |
| `internal/vector/` | 向量库：接口 + pgvector 实现 | 业务概念 |
| `internal/{config,logger,middleware,errs,resp}/` | 横切能力 | 领域知识 |

**依赖方向（铁律）**：`handler → service → repository`，只能向下，禁止反向、禁止跳层（handler 不碰 repository）。service 只依赖 repository/interfaces.go 里的接口，所以能 mock 测试。

## 4. 新增一个功能怎么加（以"知识库"为例）

1. `model/kb.go` —— 表结构
2. `repository/kb_repo.go` —— 实现接口（在 interfaces.go 里加接口）+ 到 db.go 的 Migrate 注册表
3. `service/kb.go` —— 业务逻辑
4. `handler/kb.go` —— HTTP 接口 + router.go 注册路由
5. 需要异步/耗时的（如文档解析入库）：`queue` 加任务类型 + `task/` 加处理器

## 5. 换外部组件怎么换

| 想换什么 | 怎么做 |
|---|---|
| 对象存储 MinIO → 阿里云 OSS / 腾讯云 COS | `storage/` 加一个实现文件 + `New()` 加一个 case + .env 改 `STORAGE_PROVIDER` |
| 向量库 pgvector → Milvus / Qdrant | `vector/` 加一个实现文件 + `New()` 加 case |
| 大模型 GLM → 其他 | 只动 `agent/`（eino 配置） |

service/handler 一行不改——它们只认接口。

## 6. 关键机制速查

- **事务**：service 层 `Tx.RunInTx(ctx, fn)`，事务藏在 ctx 里，repository 自动沿用。repository 不许自己开事务。
- **同会话互斥**：tasks 表部分唯一索引（同会话只允许一个 queued/running 任务），并发发消息返回 409。
- **日志追踪**：请求进 API 生成 `request_id` → 入队时带给 worker → 两边日志同一个 ID 能串起来。请求链路里一律用 `logger.From(ctx)`。
- **SQL 日志**：每个 SQL 都打印（原文含参数、耗时、影响行数），经 `repository/sql_log.go` 适配到统一日志；因 ctx 链路打通，SQL 日志自动带 request_id/user_id。
- **日志落盘与滚动**（`LOG_OUTPUT=stdout|file|both`）：文件按天（`daily`）或按大小（`size`）滚动，历史日志按 `LOG_ROTATE_MAX_AGE_DAYS / MAX_BACKUPS` 清理；api 与 worker 各自文件（`logs/api-*.log`、`logs/worker-*.log`）。
- **幂等**：worker 用 `queued → running` 条件更新防重复执行；Asynq 按任务 ID 去重。
- **panic 兜底（服务不许挂）**：HTTP 层由 `middleware.Recovery` 兜底；自建 goroutine 一律经 `internal/safe`（`safe.Go`）或在 defer 里 recover——**goroutine 里的 panic 外层救不了，不带 recover 必崩进程**。worker 任务 panic 会转为任务 failed + 前端 error 事件（`task/chat_task.go` 的双 defer 结构）。
- **统一响应**：`{code, message, data}`，业务 401 才返回 HTTP 401，其余 HTTP 200。
- **每用户一个沙箱**：sandboxes 表部分唯一索引（user_id WHERE status='active'）防并发重复建；连接失败即销毁重建；任务完成 Touch 续期，空闲超 IdleTimeout（默认 30m）由 worker 内 GC 循环销毁；TTL（默认 24h）兜底防泄漏。
- **SSE 空闲看门狗**：api 侧按"事件间隔"超时（3 分钟无事件才掐断），deepagent 多轮工具执行的长任务不被总时长误杀；Asynq chat 任务超时 15 分钟。
- **个人空间（记忆/知识/文件）**：
  - 个人记忆 = 每用户一份 markdown 文档（`memory_docs` 表，user_id 唯一）。开关开启时 worker 在对话收尾异步调 LLM 提取新条目（per-user 串行防交叉写）；保存/沉淀后按行切片全量重灌向量 collection `memories`（metadata {orgId,userId} 隔离）；检索命中条目在 `buildHistory` 注入 system 上下文（runPlain 降级路径同样注入）。
  - 个人知识库 = 每用户一个 `kbs.personal=true` 的私有库（部分唯一索引防并发重复建），上传/解析/删除复用 KB 全链路（≤100MB，doc_parse 任务）。agent 运行时注入 `search_knowledge` 工具（`agent/kbtool.go`），检索范围 = 个人库 ∪ agent 挂载库，跨库按分数合并。
  - 文件夹 = files 表 owner=me 的个人文件视图（purpose: chat 聊天附件 / artifact AI 产物 / other 上传）；AI 产物落库 purpose=artifact 与聊天附件区分；软删走回收站语义，blob 内容寻址共享不删。

### 2.4 助理（跨网页与微信等外部 IM 的常驻会话）

```
网页端：/chat?assistant=1 —— 助理固定会话（懒建），完全复用 /chat/stream 全链路
微信端：internal/channel/wechat.go —— go-weixin-ilink（iLink 协议）直连：
        扫码绑定用户本人的微信，对话入口是「文件传输助手」自聊会话——
        实测该会话消息 from_user_id=本人 wxid（非 "filehelper"，WithAllowFrom 白名单
        会静默丢弃全部消息），故来源过滤按「首条消息学习 wxid、此后锁定」实现，
        回复发回该 wxid（ctx token 按来源落盘寻址）；
        进程内长轮询收消息（无网关/无回调），token 持久化重启免扫码
连接流：api 置 assistant_channels.status=connecting → worker 对账循环(2s)发起 LoginAsync
        → 二维码写库 → 前端轮询展示 → 扫码确认 → connected（wxid/状态落库）
消息流：微信消息 → PrepareChat 入助理会话 → ChatPayload 带 ReplyChannel →
        worker 终态(done/cancelled/error)后分段回发微信（出错回友好文案，不中断）
助理 = 每用户一个隐藏 Agent（agents.personal，技能/MCP/模型/压缩复用 agent 体系，
       ModelConfig 默认开历史压缩）+ 每用户一个 kind='assistant' 会话；
       默认绑定继承 org_settings.assistant_defaults（管理员配置，用户可改）
清空上下文：网页按钮 / 聊天指令（"清空上下文/重置对话"等，网页与微信共用识别）→
        物理清消息 + 清 summary
注意：聊天必须选数字员工（PrepareChat 校验 AgentID 非空），默认助手已下线。
```

### 2.5 定时任务（聊天创建 + 网页管理，全新上下文执行）

```
创建：聊天侧走内置工具（create_scheduled_task 等 3 个，见下），网页侧 /scheduled-tasks
      两边共用 service.ScheduledService 校验（cron 5 字段分钟粒度、最小间隔 5 分钟、
      时区、活跃上限 20/用户）与两步确认（无 confirm 只返回预览：中文周期描述+未来3次）
执行：每次执行 = 一个全新隐藏会话（conversations.kind='scheduled'，只含本轮 prompt）
      + tasks 行（type='scheduled'）+ scheduled_task_runs 行 → 入 chat 队列
      （ChatPayload.ScheduledRunID 标记）→ ProcessChat 主链路执行——
      隐藏会话天然不带历史聊天记录；终态更新执行记录、跳过记忆沉淀（机器运行）
调度：worker 内 Scheduler 单例循环（30s）——ListDue 到期扫描 + 乐观锁 Claim
      （next_run_at 前移，防重复触发）→ TriggerAndDispatch
推送：任务 Notify=true 时终态遍历 worker 的 Replies（Replier 注册表）推送全部已连接
      通道（文本+产物文件）——将来飞书/钉钉实现 Replier 即自动纳入，通道无关
记录：scheduled_task_runs（status/output/error/耗时/触发方式），详情经
      ConversationID 回看完整过程（消息+产物）；网页「定时任务」页两 tab（任务/执行记录）

内置工具体系（agent 级挂载，与 skills/MCP 同模式）：
      agents.builtin_tools jsonb 字符串数组控制启用；注册表 internal/agent/builtin.go
      （BuiltinToolNames + Build 工厂），DeepRunner.Stream 按 agent 启用清单注入；
      数字员工在表单「挂载」页勾选，助理懒建时默认启用全部（存量行 EnsureAgent 回填）。
      新增内置工具：实现工具 → 注册表加名 → 前端选项表加一项（见 builtin.go 头注释）。
```

## 7. 本轮明确没做（后续迭代，落点已定）

| 功能 | 落点 |
|---|---|
| 任务失败自动重试 | Asynq MaxRetry + run_events 事件溯源 |
| 弹窗提问/授权（waiting_input） | task 状态机加状态 + answer 接口 |
| 消息块化（表格/图片结构化存储） | 当前正文 markdown + files 关联已够前端渲染；后续按需改 JSON blocks |
| 企业微信/飞书/钉钉助理通道 | 实现 channel.Replier 接口 + 各自官方 bot API 的连接管理（架构已预留） |
