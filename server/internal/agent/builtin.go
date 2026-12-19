package agent

import (
	"context"

	"github.com/cloudwego/eino/components/tool"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/sandbox"
	"ai-agent-go/server/internal/service"
)

/*
 * builtin.go：内置工具注册表（agent 级挂载，agents.builtin_tools jsonb 字符串数组）。
 *
 * 内置工具 = 平台自研能力（定时任务管理、浏览器自动化等），与 MCP 外部工具、
 * search_knowledge 并列；挂载粒度与 skills/MCP 同模式：agent 建表单勾选
 * （前端选项表与 BuiltinToolNames 同步），助理懒建时默认启用全部。
 * 运行时 DeepRunner.Stream 按 agent 启用清单构造注入。
 *
 * 新增一个内置工具的步骤：
 *  1. 在 schedtool.go 这类文件里实现工具（NewXxxTool，见 kbtool.go 的模式）
 *  2. 在 BuiltinToolNames + name 常量注册，Build 里挂工厂
 *  3. 前端 AgentListView 的「内置工具」选项表加一项
 */

// 内置工具名（与前端 AgentListView 的选项表保持一致）
const (
	BuiltinToolSchedule       = "schedule_task"   // 定时任务管理
	BuiltinToolBrowser        = "browser_rpa"     // 浏览器自动化（登录系统取数/操作网页）
	BuiltinToolWebSearch      = "web_search"      // 联网搜索（直连 cn.bing.com，agent 级挂载）
	BuiltinToolBidWriter      = "bid_writer"      // 标书撰写（解析招标文件 + 逐章起草成 Word）
	BuiltinToolCopyrightDocs  = "copyright_docs"  // 软著材料（申请表/源程序/用户手册三件套）
	BuiltinToolContractReview = "contract_review" // 合同审查（风险报告）
)

// BuiltinToolNames 全部内置工具（注册即加）
var BuiltinToolNames = []string{
	BuiltinToolSchedule, BuiltinToolBrowser, BuiltinToolWebSearch,
	BuiltinToolBidWriter, BuiltinToolCopyrightDocs, BuiltinToolContractReview,
}

// ScheduledManager 定时任务面的窄接口（service.ScheduledService 实现；
// 窄化避免 agent 包依赖整个服务）
type ScheduledManager interface {
	Create(ctx context.Context, orgID, userID model.ID, req service.SchedReq, via string) (*model.ScheduledTask, *service.CronPreview, error)
	Update(ctx context.Context, orgID, userID model.ID, taskID model.ID, req service.SchedReq) (*model.ScheduledTask, error)
	SetStatus(ctx context.Context, userID, taskID model.ID, status string) (*model.ScheduledTask, error)
	Delete(ctx context.Context, userID, taskID model.ID) error
	List(ctx context.Context, userID model.ID) ([]model.ScheduledTask, error)
	PreviewCron(cronExpr, tz string) (*service.CronPreview, error)
}

// BuiltinTools 内置工具依赖集合（worker 装配；nil 依赖的工具自动跳过）
type BuiltinTools struct {
	Scheduled ScheduledManager
	// Connections 系统连接仓储（browser_rpa 的登录凭据来源）
	Connections BrowserConnectionStore
	// WebSearch 联网搜索开关（web_search 直连 cn.bing.com，无外部依赖；
	// 对应 WEB_SEARCH_ENABLED，false=未启用，跳过）
	WebSearch bool
	// Bid 标书撰写服务面（bid_writer：analyze_tender + write_bid_document）
	Bid BidWriterService
	// SoftDoc 软著材料服务面（copyright_docs：write_copyright_docs）
	SoftDoc SoftDocWriter
	// Contract 合同审查服务面（contract_review：review_contract）
	Contract ContractReviewer
}

// Build 按启用清单构造工具实例（未启用的跳过；依赖未装配的跳过并在此处记不到——
// 调用方 Stream 已有依赖装配日志，这里静默返回可用子集）。
// ins/convID：浏览器与标书工具的执行面——沙箱实例（nil=沙箱禁用，整组跳过）与
// 会话 ID（daemon 按会话隔离标签页，同会话跨轮次复用同一页面）。
// progress：长任务工具的实时进度回调（发一行文本；nil=无进度面）。
func (b *BuiltinTools) Build(enabled []string, orgID, userID model.ID, agentID *model.ID, ins sandbox.Instance, convID model.ID, progress func(string)) []tool.BaseTool {
	if b == nil {
		return nil
	}
	on := map[string]bool{}
	for _, name := range enabled {
		on[name] = true
	}
	var out []tool.BaseTool
	if on[BuiltinToolSchedule] && b.Scheduled != nil {
		if t := NewScheduleTools(b.Scheduled, orgID, userID, agentID); len(t) > 0 {
			out = append(out, t...)
		}
	}
	if on[BuiltinToolBrowser] && b.Connections != nil && ins != nil {
		if t := NewBrowserTools(b.Connections, ins, userID, convID); len(t) > 0 {
			out = append(out, t...)
		}
	}
	if on[BuiltinToolWebSearch] && b.WebSearch {
		out = append(out, NewWebSearchTool(""))
	}
	if on[BuiltinToolBidWriter] && b.Bid != nil && ins != nil {
		if t := NewBidTools(b.Bid, orgID, userID, agentID, ins, progress); len(t) > 0 {
			out = append(out, t...)
		}
	}
	if on[BuiltinToolCopyrightDocs] && b.SoftDoc != nil && ins != nil {
		if t := NewSoftDocTool(b.SoftDoc, orgID, ins, progress); t != nil {
			out = append(out, t)
		}
	}
	if on[BuiltinToolContractReview] && b.Contract != nil && ins != nil {
		if t := NewContractReviewTool(b.Contract, orgID, ins, progress); t != nil {
			out = append(out, t)
		}
	}
	return out
}
