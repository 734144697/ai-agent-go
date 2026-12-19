package handler

import (
	"ai-agent-go/server/internal/queue"
	"ai-agent-go/server/internal/service"
)

/*
 * handler：HTTP 接口层。只做三件事：解析请求、调 service、按协议返回。
 * 不写业务规则、不写 SQL。一个领域一个文件。
 */

type Handler struct {
	Auth         *service.AuthService
	Conversation *service.ConversationService
	Chat         *service.ChatService
	Events       *queue.Events // 订阅 worker 的任务事件（chat SSE 转发用）

	// 组织与配置（RequirePerm 中间件保护，见 router）
	Dept   *service.DepartmentService
	Role   *service.RoleService
	User   *service.UserService
	Model  *service.ModelProviderService
	Access *service.AccessService

	// 资源域
	Files  *service.FileService
	Kb     *service.KbService
	Skill  *service.SkillService
	Mcp    *service.McpService
	Agent  *service.AgentService
	Grant  *service.GrantService
	Proj   *service.ProjectService
	Memory *service.MemoryService
	// Assistant 跨通道常驻助理（网页 + 微信等外部 IM）
	Assistant *service.AssistantService
	// Scheduled 定时任务（网页管理端；聊天侧创建走 agent 内置工具）
	Scheduled *service.ScheduledService
	// Connections 系统连接（外部系统登录入口；聊天侧 browser_* 工具用它登录目标系统）
	Connections *service.SystemConnectionService
}

// idParam 路径参数 ID（雪花 ID，对外一律字符串）
type idParam struct {
	ID int64 `uri:"id" binding:"required"`
}

// body 里 idParam 复用（route :id 之外的 id）
type idBody struct {
	ID int64 `json:"id,string" binding:"required"`
}
