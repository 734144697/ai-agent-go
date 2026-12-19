# AI Agent Go

基于 Go、CloudWeGo Eino 和 Vue 3 构建的 AI Agent 应用平台，集成流式对话、知识库检索、Skills / MCP 扩展、沙箱执行与个人记忆，让 AI 不止于问答，还能调用工具、执行任务并积累上下文。

项目采用 API / Worker 分离架构，支持异步任务、事件回放、定时任务及微信助理接入，并提供部门、角色、资源授权与审计能力，适用于个人智能助手、团队知识管理和业务流程自动化。

> 项目处于持续开发阶段。本文根据当前源码整理，启动流程尚未经过干净环境验证；请先阅读「当前限制」与「安全与发布注意事项」。

## 功能特性

- **智能对话**：流式响应、会话管理、停止生成、断线重连与事件回放。
- **Agent 管理**：创建和发布智能体，配置模型、知识库、技能与 MCP 服务。
- **知识库**：文档上传、异步解析与向量检索；检索功能需要配置 Embedding 模型。
- **工具与技能**：支持 Skills、MCP 及内置工具扩展；部分能力依赖沙箱环境。
- **沙箱执行**：通过 OpenSandbox 提供代码执行、文件操作等能力；浏览器自动化需要相应沙箱镜像。
- **个人记忆**：管理个人记忆，支持记忆检索与对话后的记忆沉淀。
- **文件管理**：个人文件空间、上传下载及文件预览，支持本地或 S3 兼容对象存储。
- **自动化与接入**：定时任务、执行记录与微信助理绑定接入。
- **模型管理**：支持 Chat、VLM、Embedding、Rerank 类型的模型配置。
- **组织与权限**：用户、部门、角色、资源协作授权及审计。

## 技术栈

| 层级 | 技术 |
| --- | --- |
| 后端 | Go、Gin、GORM、CloudWeGo Eino |
| 前端 | Vue 3、Vite、Element Plus、Pinia |
| 数据存储 | PostgreSQL、pgvector |
| 队列与事件 | Redis、Asynq |
| 文件存储 | 本地文件系统 / MinIO 等 S3 兼容服务 |
| 沙箱 | OpenSandbox |
| 可选观测 | CozeLoop |

## 架构概览

- **Web**：提供对话、资源管理及系统管理界面。
- **API**：处理鉴权、业务请求、任务入队及 SSE 事件转发。
- **Worker**：执行对话生成、文档解析、工具调用及定时任务。
- **PostgreSQL / pgvector**：保存业务数据和知识库向量。
- **Redis**：承担任务队列及任务事件分发。
- **存储与沙箱**：分别管理文件和 Agent 执行环境，可按需启用。

API 与 Worker 必须同时运行，才能完成对话生成与文档解析等异步操作。

## 目录结构

- `server/cmd/api/`：HTTP API 入口。
- `server/cmd/worker/`：异步任务与 Agent 执行入口。
- `server/internal/`：业务服务、Agent、存储、队列和通道实现。
- `server/docker-compose.yml`：本地开发基础设施。
- `server/docker/`：沙箱镜像与相关服务配置。
- `server/docs/`：设计与部署补充文档。
- `web/src/`：前端应用源码。

## 本地开发

### 1. 环境要求

- **Go**：当前 `server/go.mod` 声明为 `1.27.1`，运行前请确认对应工具链及依赖可获取；不要直接降低版本绕过依赖要求。
- **Node.js**：按项目开发约定使用 `22.23`，并安装 npm。
- **Docker / Docker Compose**：用于运行 PostgreSQL、Redis 及可选服务。
- **模型服务**：准备可访问的模型接口、模型名称及 API Key。

以下命令均以仓库根目录为起点；不同终端需要各自切换目录。

### 2. 准备后端配置

在本地创建或编辑 `server/.env`。不要将真实密钥提交到仓库。

用于本地开发的最小配置清单如下，请逐项填写：

| 配置项 | 本地开发设置 |
| --- | --- |
| `PORT` | `8082` |
| `PG_DSN` | `postgres://postgres:postgres@localhost:5433/ai_agent?sslmode=disable`，仅适用于当前开发 Compose |
| `REDIS_ADDR` | `localhost:6380` |
| `JWT_SECRET` | 自行生成的随机密钥，不使用代码中的开发默认值 |
| `ENCRYPT_KEY` | 按项目配置要求设置独立密钥，API 与 Worker 保持一致 |
| `OPENAI_BASE_URL` | 模型服务商提供的兼容接口地址 |
| `OPENAI_API_KEY` | 自己的模型 API Key |
| `OPENAI_MODEL` | 服务商支持的模型名称 |
| `STORAGE_PROVIDER` | 最小启动可使用 `local` |
| `SANDBOX_ENABLED` | 最小启动可使用 `false`；工具能力将受限 |
| `COZELOOP_ENABLED` | 不使用观测服务时显式设置为 `false` |
| `LOG_SQL` | 建议设置为 `false`，避免记录敏感参数 |

后端从**启动时的工作目录**读取 `.env`，因此 API 和 Worker 都应在 `server/` 下运行。

当前字符串配置优先读取 `.env` 中的非空值，再读取进程环境变量；整数配置仅从 `.env` 读取。不要假设所有配置均支持通过环境变量覆盖。

### 3. 启动基础设施

最小配置使用本地文件存储，并关闭沙箱，仅需启动数据库与 Redis。在终端执行 `cd server`，再执行 `docker compose up -d postgres redis`。

等待服务就绪后再启动 API。当前开发端口如下：

| 服务 | 宿主机端口 |
| --- | --- |
| PostgreSQL | `5433` |
| Redis | `6380` |
| API | `8082` |
| 前端开发服务器 | `5173` |
| MinIO API / Console，可选 | `9000` / `9001` |
| OpenSandbox，可选 | `8080` |

`docker-compose.yml` 仅编排基础设施，不包含 API、Worker 或前端，也不会自动构建沙箱镜像。

### 4. 启动 API

在新终端进入 `server/`，依次执行：

1. `go mod download`
2. `go run ./cmd/api`

API 首次启动会自动执行数据库迁移、管理员初始化及默认 Chat 模型配置初始化，无需额外执行迁移命令。

> 请使用专用空数据库。当前迁移包含旧版表结构清理逻辑，不要直接连接重要的存量数据库。

管理员初始化逻辑位于 `server/internal/repository/db.go` 的 `SeedAdmin`。首次使用前确认初始化信息，并及时修改默认密码；完成修改前不要将服务暴露到公网。

### 5. 启动 Worker

等待 API 首次数据库初始化完成，在另一终端进入 `server/`，执行 `go run ./cmd/worker`。

Worker 不负责数据库迁移，首次启动顺序不能与 API 颠倒。

### 6. 启动前端

在新终端进入 `web/`，依次执行：

1. `nvm use 22.23`
2. `npm ci`
3. `npm run dev`

打开 <http://localhost:5173>。

开发服务器将 `/api` 请求代理至本地 `8082` 端口。修改 API 端口时，需要同步修改 `web/vite.config.js`。

### 7. 配置模型与知识库

- 在模型管理中维护 Chat、VLM、Embedding 和 Rerank 配置。
- `.env` 中的 `OPENAI_*` 用于 Worker 基础配置，以及首次创建默认 Chat 配置。
- 数据库已有 Chat 配置后，修改 `.env` 不会自动更新该配置，请通过模型管理修改。
- 使用知识库前，需要另行配置 Embedding 模型；VLM 和 Rerank 按需配置。

## 可选能力

### 沙箱与浏览器自动化

参考 [沙箱部署说明](server/docs/sandbox-setup.md)。

启用前需要准备 OpenSandbox 服务、构建相应镜像，并配置 `SANDBOX_ENABLED`、`SANDBOX_SERVER_URL`、`SANDBOX_IMAGE` 等参数。浏览器自动化还需要镜像内包含 Playwright Chromium 及配套脚本。

默认开发编排的 OpenSandbox 挂载了宿主机 Docker socket，且使用无鉴权开发配置，不能直接对公网开放。

### 对象存储

需要对象存储时，可启动 Compose 中的 MinIO，并配置 `STORAGE_PROVIDER`、`STORAGE_ENDPOINT`、`STORAGE_ACCESS_KEY`、`STORAGE_SECRET_KEY`、`STORAGE_BUCKET` 等参数。生产环境必须更换开发凭证并配置访问控制。

### 调用观测

CozeLoop 为可选服务。启用后模型及工具调用数据可能上报外部平台，请评估隐私、密钥和业务数据边界；不使用时设置 `COZELOOP_ENABLED=false`。

## 构建与部署说明

- 后端：在 `server/` 下分别执行 `go build -o bin/api ./cmd/api` 和 `go build -o bin/worker ./cmd/worker`。
- 前端：在 `web/` 下先执行 `nvm use 22.23`，再执行 `npm run build`，产物位于 `web/dist/`。
- 生产部署需要自行配置反向代理，将 `/api` 转发给 API；Vite 的开发代理不会随构建产物发布。
- 代理需要正确支持 SSE 长连接，避免缓冲及过短的超时时间。
- API 与 Worker 应使用一致的数据库、Redis、认证、加密和存储配置；使用本地存储时，还需确保两者能够访问同一文件目录。
- 本地开发完成后，请关闭手动启动的 API、Worker；需要停止基础设施时，在 `server/` 下执行 `docker compose stop`。

## 当前限制

- 当前 Go 版本声明及完整启动流程仍需在发布环境中确认。
- 文件预览依赖 `web/public/file-viewer/` 下的第三方静态资源，但当前忽略规则排除了 `web/public/` 内容，且尚无自动准备步骤；干净克隆后文件预览可能不可用。
- 配置读取行为尚未完全统一，特别是整数环境变量和微信通道禁用方式，调整前请核对实际实现。
- Compose 为本地开发配置，包含默认口令、非持久化 Redis 及未严格锁定的镜像标签，不是生产部署方案。

## 安全与发布注意事项

首次公开仓库前，请完成以下检查：

- 排除真实 `.env`、运行数据、上传文件、微信登录状态及调试产物，仅提供脱敏配置。
- 检查 Git 索引和提交历史；加入忽略规则不能移除已提交的敏感信息。
- 对曾经提交、共享或暴露的密钥进行撤销和轮换，删除文件不能代替密钥轮换。
- 修改管理员初始密码、数据库和对象存储开发口令，以及 JWT 等密钥。
- 不公开数据库、Redis、对象存储管理端及未鉴权的沙箱服务。
- 审慎启用 SQL 日志、请求日志和外部观测，避免泄漏凭据及用户内容。
- 核对直接和传递依赖、镜像及第三方静态资源的许可证、署名和再分发要求。

## 相关文档

- [后端架构](server/ARCHITECTURE.md)
- [身份与权限设计](server/docs/identity-design.md)
- [沙箱部署说明](server/docs/sandbox-setup.md)

## 参与贡献

欢迎通过 Issue 反馈问题或提出建议，通过 Pull Request 提交改进。提交前请说明变更目的、影响范围和实际验证情况，不要包含密钥、私人数据或本地运行文件。

项目的外部贡献授权方式需随正式开源协议一并明确。

## 开源协议

**待维护者确认。** 建议采用 Apache License 2.0；正式发布前应在仓库根目录加入完整 `LICENSE`，并确认版权声明及第三方许可要求。

在正式许可证加入前，本文不构成 Apache-2.0 或其他开源许可的授权声明。第三方依赖和资源仍遵循各自许可证。
