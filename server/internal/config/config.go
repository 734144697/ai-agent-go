package config

import (
	"bufio"
	"os"
	"strings"
	"time"
)

/*
 * 配置统一入口：进程启动时调用 Load() 一次性读取 .env 文件 + 环境变量，
 * 之后全程序只传递 *Config，任何包都不允许再读取环境变量。
 * 优先级：环境变量 > .env 文件 > 默认值。
 *
 * 可插拔组件（存储 / 向量库 / 沙箱）通过 Provider/Enabled 字段选择实现，
 * 新增实现 = 新写一个实现文件 + 工厂里加一个 case，业务代码零改动。
 */

type Config struct {
	Port      string
	JWTSecret string
	PGDSN     string
	Redis     RedisConfig
	Worker    WorkerConfig

	// SnowflakeNodeID 雪花 ID 节点号（0~1023）。0=按 hostname+pid 自动派生
	// （同机多进程天然错开）；跨机部署建议每台机器显式指定，见 internal/idgen。
	SnowflakeNodeID int64

	OpenAI      OpenAIConfig
	MessageKind string // 后续接入 eino ADK Typed Agent 时区分 Message / AgenticMessage

	CozeLoop CozeLoopConfig

	Log     LogConfig
	Storage StorageConfig
	Vector  VectorConfig
	Sandbox SandboxConfig
	// WebSearch 联网搜索（web_search 内置工具）：Go 直连 cn.bing.com，
	// 无外部服务/API key/费用；Enabled=false 整体禁用
	WebSearch WebSearchConfig

	// UploadMaxSize 单文件上传上限（字节）。默认 110MB：覆盖"知识库支持 100MB 文档"
	// 的需求并留余量。api 进程生效。
	UploadMaxSize int64
	// EncryptKey 敏感字段加密密钥（MCP 凭证、模型 api_key 的 AES-GCM 加密）。
	// 空则回退用 JWTSecret 派生。生产环境务必单独设置。
	EncryptKey string
	// SkillDir 技能 zip 解压根目录：SKILL_DIR/{skillID}/{entry}/，
	// agent 运行时按此目录树复制技能进沙箱。
	SkillDir string
	// ILinkTokenDir 微信 iLink 通道的 token/syncbuf 持久化目录（worker 进程）。
	// 空=禁用微信通道（助理仍可在网页端使用）。
	ILinkTokenDir string
}

// WorkerConfig worker 进程配置。
// Concurrency：同时处理的任务数上限。取值主要参考 LLM 供应商的并发配额
// （设太大并发调 API 会被限流 429），系统总并行 = worker 实例数 × 该值。
type WorkerConfig struct {
	Concurrency int
}

type OpenAIConfig struct {
	APIKey  string
	BaseURL string
	Model   string
}

type CozeLoopConfig struct {
	Enabled     bool
	WorkspaceID string
	APIToken    string
}

// RedisConfig 队列（Asynq）与事件流（Pub/Sub）共用的 Redis
type RedisConfig struct {
	Addr     string
	Password string
	DB       int
}

// LogConfig 日志输出配置。
//
//	Level  全局级别 debug/info/warn/error（debug 额外记录 HTTP 请求/响应体）
//	Output 输出目标 stdout | file | both
//	File   文件滚动（按天 / 按大小，见 LogFileConfig）
//	SQL    SQL 日志开关与阈值
type LogConfig struct {
	Level  string
	Output string
	File   LogFileConfig
	SQL    SQLLogConfig
}

// LogFileConfig 本地文件日志与滚动策略。
//
//	Mode "daily"：按天生成 api-2026-11-13.log，超过 MaxAgeDays 自动清理
//	Mode "size" ：单文件超 MaxSizeMB 滚动成 api-20261113-150405.001.log，最多留 MaxBackups 个
type LogFileConfig struct {
	Dir        string
	Mode       string
	MaxSizeMB  int
	MaxAgeDays int
	MaxBackups int
}

// SQLLogConfig SQL 日志：Enabled=true 时每个 SQL 都打印（含耗时/影响行数/参数值）。
// 注意：参数值会原文出现在日志里（含密码哈希等字段），生产环境可按需关闭。
type SQLLogConfig struct {
	Enabled bool
	Level   string // sql 日志级别 info/debug（debug 时需 LOG_LEVEL=debug 才可见）
	SlowMs  int    // 慢查询阈值，超过打 warn；0=不判慢查询
}

// StorageConfig 对象存储。Provider:
//   - local  : 本地磁盘（开发默认，零依赖）
//   - minio  : MinIO / 任何 S3 兼容服务
//   - 后续: aliyun-oss / tencent-cos 等新增实现即可
type StorageConfig struct {
	Provider      string
	LocalDir      string // local: 存储目录
	Endpoint      string // minio: 地址（如 127.0.0.1:9000）
	AccessKey     string
	SecretKey     string
	Bucket        string
	UseSSL        bool
	PublicBaseURL string // 预签名 URL 之外的公共访问前缀（可选，暂未使用）
}

// VectorConfig 向量库。Provider:
//   - pgvector : Postgres + pgvector 扩展（默认，复用现有 PG）
//   - 后续: milvus / qdrant 等新增实现即可
type VectorConfig struct {
	Provider string
}

/*
 * SandboxConfig 沙箱执行环境（OpenSandbox，agent 的代码/文件运行面）。
 * Enabled=false 时聊天退化为纯对话（无工具/沙箱），行为与旧版一致。
 * 每用户一个沙箱（跨全部会话），空闲超时自动销毁，见 internal/sandbox。
 */
type SandboxConfig struct {
	Enabled bool
	// ServerURL OpenSandbox 服务端地址（host:port，不含协议）
	ServerURL string
	// Protocol http / https
	Protocol string
	APIKey   string
	// Image 沙箱容器镜像（默认 python:3.13-slim：python 运行时 + 常用 shell 工具，体积小）
	Image string
	// CPU / Memory 沙箱资源上限（K8s 资源格式，如 "2" / "2Gi"）
	CPU    string
	Memory string
	// IdleTimeout 空闲多久销毁沙箱（AI 回复完成后无新交互的保留期，默认 30 分钟）
	IdleTimeout time.Duration
	// TTL 创建沙箱时的兜底存活上限（防进程崩溃泄漏，默认 24h，须大于 IdleTimeout）
	TTL time.Duration
	// Workspace 沙箱内工作目录（附件/产物/转录文件都在这里）
	Workspace string
	// MaxFileBytes AI 产物单文件落库上限（超过则跳过并提示），默认 50MB
	MaxFileBytes int64
	// CommandTimeoutMs 单条命令执行超时（毫秒）
	CommandTimeoutMs int64
	// ReadyTimeout 等沙箱就绪的超时
	ReadyTimeout time.Duration
	// ServerProxy 数据面（命令/文件）经 server 反代而不是直连沙箱容器。
	// macOS Docker Desktop 宿主机无法路由容器 bridge IP → 本地 docker 部署必须 true；
	// 生产 K8s（ingress 直连沙箱）用 false。
	ServerProxy bool
	// EndpointHostRewrite 服务端返回的 endpoint 主机名改写（Docker 部署时
	// host.docker.internal → localhost 之类）
	EndpointHostRewrite map[string]string
}

/*
 * WebSearchConfig 联网搜索（web_search 内置工具，直连 cn.bing.com，
 * 见 internal/agent/bingsearch.go）。纯 Go 实现，无外部依赖与费用。
 */
type WebSearchConfig struct {
	Enabled bool
}

func Load() (*Config, error) {
	fileVars, err := loadDotEnv(".env")
	if err != nil {
		return nil, err
	}

	get := func(key, def string) string {
		if v, ok := fileVars[key]; ok && v != "" {
			return v
		}
		if v := os.Getenv(key); v != "" {
			return v
		}
		return def
	}

	getInt := func(key string, def int) int {
		if v, ok := fileVars[key]; ok && v != "" {
			n := 0
			for _, c := range v {
				if c < '0' || c > '9' {
					return def
				}
				n = n*10 + int(c-'0')
			}
			return n
		}
		return def
	}

	getInt64 := func(key string, def int64) int64 {
		if v, ok := fileVars[key]; ok && v != "" {
			n := int64(0)
			for _, c := range v {
				if c < '0' || c > '9' {
					return def
				}
				n = n*10 + int64(c-'0')
			}
			return n
		}
		return def
	}

	// getDuration 时长配置：支持 "30m"/"24h"/"90s"/"600"（纯数字=秒），非法回退默认值
	getDuration := func(key string, def time.Duration) time.Duration {
		parse := func(v string) (time.Duration, bool) {
			if d, err := time.ParseDuration(v); err == nil && d > 0 {
				return d, true
			}
			n, ok := getIntOK(v)
			if !ok || n <= 0 {
				return 0, false
			}
			return time.Duration(n) * time.Second, true
		}
		if v, ok := fileVars[key]; ok && v != "" {
			if d, ok2 := parse(v); ok2 {
				return d
			}
			return def
		}
		if v := os.Getenv(key); v != "" {
			if d, ok2 := parse(v); ok2 {
				return d
			}
		}
		return def
	}

	return &Config{
		Port:            get("PORT", "8082"),
		JWTSecret:       get("JWT_SECRET", "dev-secret-do-not-use-in-prod"),
		PGDSN:           get("PG_DSN", "postgres://postgres:postgres@localhost:5432/ai_agent?sslmode=disable"),
		SnowflakeNodeID: getInt64("SNOWFLAKE_NODE_ID", 0),
		Redis: RedisConfig{
			Addr:     get("REDIS_ADDR", "localhost:6380"),
			Password: get("REDIS_PASSWORD", ""),
			DB:       getInt("REDIS_DB", 0),
		},
		Worker: WorkerConfig{
			Concurrency: getInt("WORKER_CONCURRENCY", 4),
		},
		OpenAI: OpenAIConfig{
			APIKey:  get("OPENAI_API_KEY", ""),
			BaseURL: get("OPENAI_BASE_URL", "https://api.openai.com/v1"),
			Model:   get("OPENAI_MODEL", "gpt-4o-mini"),
		},
		MessageKind: get("MESSAGE_KIND", "message"),
		CozeLoop: CozeLoopConfig{
			Enabled:     get("COZELOOP_ENABLED", "true") == "true",
			WorkspaceID: get("COZELOOP_WORKSPACE_ID", ""),
			APIToken:    get("COZELOOP_API_TOKEN", ""),
		},
		Log: LogConfig{
			Level:  get("LOG_LEVEL", "info"),
			Output: get("LOG_OUTPUT", "stdout"),
			File: LogFileConfig{
				Dir:        get("LOG_FILE_DIR", "./logs"),
				Mode:       normalizeRotateMode(get("LOG_ROTATE_MODE", "daily")),
				MaxSizeMB:  getInt("LOG_ROTATE_MAX_MB", 100),
				MaxAgeDays: getInt("LOG_ROTATE_MAX_AGE_DAYS", 30),
				MaxBackups: getInt("LOG_ROTATE_MAX_BACKUPS", 10),
			},
			SQL: SQLLogConfig{
				Enabled: get("LOG_SQL", "true") == "true",
				Level:   get("LOG_SQL_LEVEL", "info"),
				SlowMs:  getInt("LOG_SQL_SLOW_MS", 500),
			},
		},
		Storage: StorageConfig{
			Provider:      get("STORAGE_PROVIDER", "local"),
			LocalDir:      get("STORAGE_LOCAL_DIR", "./data/objects"),
			Endpoint:      get("STORAGE_ENDPOINT", "127.0.0.1:9000"),
			AccessKey:     get("STORAGE_ACCESS_KEY", ""),
			SecretKey:     get("STORAGE_SECRET_KEY", ""),
			Bucket:        get("STORAGE_BUCKET", "ai-agent"),
			UseSSL:        get("STORAGE_USE_SSL", "false") == "true",
			PublicBaseURL: get("STORAGE_PUBLIC_BASE_URL", ""),
		},
		Vector: VectorConfig{
			Provider: get("VECTOR_PROVIDER", "pgvector"),
		},
		Sandbox: SandboxConfig{
			Enabled:             get("SANDBOX_ENABLED", "false") == "true",
			ServerURL:           get("SANDBOX_SERVER_URL", "localhost:8080"),
			Protocol:            get("SANDBOX_PROTOCOL", "http"),
			APIKey:              get("SANDBOX_API_KEY", ""),
			Image:               get("SANDBOX_IMAGE", "python:3.13-slim"),
			CPU:                 get("SANDBOX_CPU", "2"),
			Memory:              get("SANDBOX_MEMORY", "2Gi"),
			IdleTimeout:         getDuration("SANDBOX_IDLE_TIMEOUT", 30*time.Minute),
			TTL:                 getDuration("SANDBOX_TTL", 24*time.Hour),
			Workspace:           get("SANDBOX_WORKSPACE", "/workspace"),
			MaxFileBytes:        getInt64("SANDBOX_MAX_FILE_BYTES", 50*1024*1024),
			CommandTimeoutMs:    getInt64("SANDBOX_COMMAND_TIMEOUT_MS", 120000),
			ReadyTimeout:        getDuration("SANDBOX_READY_TIMEOUT", 90*time.Second),
			ServerProxy:         get("SANDBOX_SERVER_PROXY", "true") == "true",
			EndpointHostRewrite: parseHostRewrite(get("SANDBOX_ENDPOINT_HOST_REWRITE", "")),
		},
		WebSearch: WebSearchConfig{
			Enabled: get("WEB_SEARCH_ENABLED", "true") == "true",
		},
		UploadMaxSize: getInt64("UPLOAD_MAX_SIZE", 110*1024*1024),
		EncryptKey:    get("ENCRYPT_KEY", ""),
		SkillDir:      get("SKILL_DIR", "./data/skills"),
		ILinkTokenDir: get("ILINK_TOKEN_DIR", "./data/ilink"),
	}, nil
}

// getIntOK 解析纯数字秒数
func getIntOK(v string) (int64, bool) {
	n := int64(0)
	for _, c := range v {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	return n, true
}

// parseHostRewrite 解析 "from=to,from2=to2" 形式的主机名改写配置
func parseHostRewrite(v string) map[string]string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	m := map[string]string{}
	for _, pair := range strings.Split(v, ",") {
		from, to, ok := strings.Cut(strings.TrimSpace(pair), "=")
		if ok && from != "" && to != "" {
			m[from] = to
		}
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

// normalizeRotateMode 滚动模式取值归一：非 size 一律回退 daily
func normalizeRotateMode(v string) string {
	if strings.TrimSpace(v) == "size" {
		return "size"
	}
	return "daily"
}

// loadDotEnv 解析 .env 文件为 map（不污染进程环境变量）。
// 支持 # 注释、KEY=VALUE、带引号的值；文件不存在时静默跳过。
func loadDotEnv(path string) (map[string]string, error) {
	vars := map[string]string{}

	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return vars, nil
		}
		return nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		// 去掉成对引号
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') ||
				(value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}
		vars[key] = value
	}
	return vars, sc.Err()
}
