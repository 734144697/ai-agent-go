package router

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/handler"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/model"
)

// New 路由注册 + 中间件链：RequestID → RequestLog → Recovery → CORS
func New(cfg *config.Config, h *handler.Handler) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(middleware.RequestID(), middleware.RequestLog(), middleware.Recovery(), middleware.CORS())
	r.MaxMultipartMemory = 16 << 20 // multipart 内存缓冲（超出落临时文件，不影响 100MB 上限）

	api := r.Group("/api/v1")
	{
		api.POST("/auth/login", h.Login)
		api.POST("/auth/logout", h.Logout)
	}

	protected := api.Group("", middleware.JWTAuth(cfg.JWTSecret))
	{
		protected.GET("/auth/profile", h.Profile)

		// 会话与项目（Codex 式：项目内建会话；新建任务=快速会话）
		protected.GET("/conversations", h.ListConversations)
		protected.POST("/conversations", h.CreateConversation)
		protected.DELETE("/conversations/:id", h.DeleteConversation)
		protected.GET("/conversations/:id/messages", h.ListMessages)
		protected.POST("/chat/stream", h.ChatStream)
		protected.POST("/chat/cancel", h.ChatCancel) // 停止生成（取消 worker 执行 + 保存部分结果）
		// 助理（跨网页与微信等外部 IM 的常驻助手；连接流程：置状态行 → worker 对账驱动）
		protected.GET("/assistant/profile", h.GetAssistantProfile)
		protected.GET("/assistant/conversation", h.GetAssistantConversation)
		protected.POST("/assistant/reset", h.ResetAssistant)
		protected.POST("/assistant/wechat/connect", h.ConnectAssistantWeChat)
		protected.GET("/assistant/wechat/status", h.AssistantWeChatStatus)
		protected.DELETE("/assistant/wechat", h.DisconnectAssistantWeChat)

		// 定时任务（网页管理端；聊天侧创建走 agent 内置工具，列表互通）
		protected.GET("/scheduled-tasks", h.ListScheduledTasks)
		protected.POST("/scheduled-tasks", h.CreateScheduledTask)
		protected.POST("/scheduled-tasks/preview", h.PreviewScheduledCron) // cron 实时预览（防误配）
		protected.PUT("/scheduled-tasks/:id", h.UpdateScheduledTask)
		protected.DELETE("/scheduled-tasks/:id", h.DeleteScheduledTask)
		protected.POST("/scheduled-tasks/:id/status", h.SetScheduledTaskStatus) // active/paused
		protected.POST("/scheduled-tasks/:id/run", h.RunScheduledTaskNow)       // 立即试运行
		protected.GET("/scheduled-tasks/:id/runs", h.ListScheduledRuns)         // 该任务的执行记录
		protected.GET("/scheduled-runs", h.ListScheduledRuns)                   // 全部执行记录（分页）
		protected.GET("/scheduled-runs/:id", h.GetScheduledRun)                 // 记录详情（含完整过程）

		// 系统连接（外部系统登录入口；聊天侧 AI 经 browser_* 工具用它登录目标系统）
		protected.GET("/system-connections", h.ListSystemConnections)
		protected.POST("/system-connections", h.CreateSystemConnection)
		protected.PUT("/system-connections/:id", h.UpdateSystemConnection) // 密码留空=保留
		protected.DELETE("/system-connections/:id", h.DeleteSystemConnection)

		protected.GET("/conversations/:id/active-task", h.ActiveChatTask)    // 会话进行中任务（刷新恢复预检查）
		protected.GET("/chat/attach/:taskId", h.ChatAttach)                  // 重新附着：回放事件日志 + 续传实时流
		protected.PUT("/conversations/:id/agent", h.SwitchConversationAgent) // 切换会话智能体（下一轮生效）

		protected.GET("/projects", h.ListProjects)
		protected.POST("/projects", h.CreateProject)
		protected.PUT("/projects/:id", h.UpdateProject)
		protected.DELETE("/projects/:id", h.DeleteProject)

		// 文件（图片原件展示走 /files/:id/content?access_token=）
		protected.POST("/files", h.UploadFile)
		protected.GET("/files", h.ListFiles)         // 个人空间：文件列表（purpose 筛选 + 分页）
		protected.PUT("/files/:id", h.RenameFile)    // 个人空间：重命名
		protected.DELETE("/files/:id", h.DeleteFile) // 个人空间：软删
		protected.GET("/files/:id/content", h.FileContent)
		protected.GET("/files/:id/download", h.FileDownload)

		// 个人空间：个人记忆 / 个人知识
		protected.GET("/memories", h.GetMemory)                // 记忆文档 {enabled, content}
		protected.PUT("/memories", h.SaveMemory)               // 编辑保存（markdown）
		protected.PUT("/memories/enabled", h.SetMemoryEnabled) // 自动记忆开关
		protected.GET("/kbs/personal", h.GetPersonalKb)        // 个人知识库（懒建）+ 文档列表

		// 资源域（owner + resource_grants 协作授权，service 层判定）
		protected.GET("/kbs", h.ListKbs)
		protected.POST("/kbs", h.CreateKb)
		protected.PUT("/kbs/:id", h.UpdateKb)
		protected.DELETE("/kbs/:id", h.DeleteKb)
		protected.GET("/kbs/:id/docs", h.ListKbDocs)
		protected.POST("/kbs/:id/docs", h.UploadKbDoc) // 上传即自动入库
		protected.POST("/kbs/:id/docs/text", h.AddKbTextDoc)
		protected.GET("/kbs/:id/docs/:docId", h.GetKbDoc)
		protected.DELETE("/kbs/:id/docs/:docId", h.DeleteKbDoc)
		protected.POST("/kbs/:id/docs/:docId/reparse", h.ReparseKbDoc)
		protected.POST("/kbs/:id/retrieve", h.RetrieveKb)

		protected.GET("/skills", h.ListSkills)
		protected.POST("/skills", h.CreateSkill)
		protected.POST("/skills/upload", h.UploadSkill)
		protected.GET("/skills/:id", h.GetSkill)
		protected.PUT("/skills/:id", h.UpdateSkill)
		protected.DELETE("/skills/:id", h.DeleteSkill)

		protected.GET("/mcps", h.ListMcps)
		protected.POST("/mcps", h.CreateMcp)
		protected.GET("/mcps/:id", h.GetMcp)
		protected.PUT("/mcps/:id", h.UpdateMcp)
		protected.DELETE("/mcps/:id", h.DeleteMcp)
		protected.POST("/mcps/:id/test", h.TestMcp)
		protected.POST("/mcps/:id/sync-tools", h.SyncMcpTools)
		protected.GET("/mcps/:id/tools", h.ListMcpTools)
		protected.PUT("/mcps/:id/tools/:toolId", h.SetMcpToolEnabled)

		protected.GET("/agents", h.ListAgents)
		protected.GET("/agents/published", h.ListPublishedAgents) // 已发布智能体（聊天页选择器）
		protected.POST("/agents", h.CreateAgent)
		protected.GET("/agents/:id", h.GetAgent)
		protected.PUT("/agents/:id", h.UpdateAgent)
		protected.DELETE("/agents/:id", h.DeleteAgent)
		protected.PUT("/agents/:id/status", h.SetAgentStatus)
		protected.PUT("/agents/:id/bindings", h.UpdateAgentBindings)

		// 资源协作授权（统一入口）
		protected.POST("/grants", h.AddGrant)
		protected.GET("/grants", h.ListGrants)
		protected.DELETE("/grants/:id", h.RemoveGrant)

		// 组织管理（RBAC：org admin 直通，否则需对应功能权限码）
		checkPerm := func(perm string) gin.HandlerFunc {
			return middleware.RequirePerm(h.Access.HasPermission, perm)
		}
		// 组织结构对全员只读（共享弹窗的选择器需要）；写操作在权限组内
		protected.GET("/departments", h.DeptTree)
		protected.GET("/users/options", h.UserOptions)
		org := protected.Group("", checkPerm(model.PermDeptManage))
		{
			org.POST("/departments", h.CreateDept)
			org.PUT("/departments/:id", h.UpdateDept)
			org.DELETE("/departments/:id", h.DeleteDept)
		}
		roleG := protected.Group("", checkPerm(model.PermRoleManage))
		{
			roleG.GET("/roles", h.ListRoles)
			roleG.POST("/roles", h.CreateRole)
			roleG.PUT("/roles/:id", h.UpdateRole)
			roleG.DELETE("/roles/:id", h.DeleteRole)
			roleG.GET("/users/:id/roles", h.ListUserRoles) // 角色回显随用户管理使用
		}
		userG := protected.Group("", checkPerm(model.PermUserManage))
		{
			userG.GET("/users", h.ListUsers)
			userG.POST("/users", h.CreateUser)
			userG.GET("/users/:id", h.GetUser)
			userG.PUT("/users/:id", h.UpdateUser)
			userG.PUT("/users/:id/status", h.SetUserStatus)
			userG.PUT("/users/:id/password", h.ResetUserPassword)
		}
		modelG := protected.Group("", checkPerm(model.PermModelManage))
		{
			modelG.GET("/org/assistant-defaults", h.GetAssistantDefaults)
			modelG.PUT("/org/assistant-defaults", h.SetAssistantDefaults)
			modelG.GET("/model-providers", h.ListModelProviders)
			modelG.POST("/model-providers", h.CreateModelProvider)
			modelG.PUT("/model-providers/:id", h.UpdateModelProvider)
			modelG.DELETE("/model-providers/:id", h.DeleteModelProvider)
			modelG.POST("/model-providers/:id/test", h.TestModelProvider)
			modelG.PUT("/model-providers/:id/default", h.SetDefaultModelProvider)
		}
	}

	// 未匹配路由统一返回 JSON（前端按 message 展示）
	r.NoRoute(func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "接口不存在: " + c.Request.Method + " " + c.Request.URL.Path})
	})
	return r
}
