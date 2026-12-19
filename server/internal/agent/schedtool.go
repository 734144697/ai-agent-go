package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/service"
)

/*
 * schedtool.go：定时任务管理 → eino 内置工具（agent 级挂载，见 builtin.go）。
 *
 * 三个工具：create_scheduled_task / list_scheduled_tasks / manage_scheduled_task。
 * 防误配：创建与修改 cron 不带 confirm=true 时只返回预览（周期中文描述 + 未来 3 次
 * 执行时间），由 AI 向用户确认后再带 confirm 提交——两步确认。
 */

// schedCreateArgs create_scheduled_task 入参
type schedCreateArgs struct {
	Name     string `json:"name" jsonschema:"任务名称（简短，如：每日早报）"`
	Prompt   string `json:"prompt" jsonschema:"每次执行的任务指令（完整自包含：全新上下文运行，不带对话历史；写出要做什么、输出什么）"`
	CronExpr string `json:"cron" jsonschema:"cron 表达式，5 字段（分 时 日 月 周），如每天9点=0 9 * * *，工作日9点=0 9 * * 1-5"`
	Timezone string `json:"timezone,omitempty" jsonschema:"时区（IANA 名，默认 Asia/Shanghai）"`
	Notify   *bool  `json:"notify,omitempty" jsonschema:"执行完成后是否把结果推送到用户已连接的通道（如微信）；用户在微信里提的或明确要结果推送时为 true，默认 true"`
	Confirm  bool   `json:"confirm,omitempty" jsonschema:"确认创建。第一次调用不带此参数：返回执行计划预览，向用户确认后再带 confirm=true 调用才真正创建"`
}

// schedListArgs list_scheduled_tasks 入参（无必填）
type schedListArgs struct{}

// schedManageArgs manage_scheduled_task 入参
type schedManageArgs struct {
	TaskID   string `json:"task_id" jsonschema:"任务 ID（从 list_scheduled_tasks 获取）"`
	Action   string `json:"action" jsonschema:"操作：pause 暂停 / resume 恢复 / delete 删除 / update 修改"`
	Name     string `json:"name,omitempty" jsonschema:"update：新任务名"`
	Prompt   string `json:"prompt,omitempty" jsonschema:"update：新执行内容"`
	CronExpr string `json:"cron,omitempty" jsonschema:"update：新 cron 表达式（变更时需先预览确认）"`
	Timezone string `json:"timezone,omitempty" jsonschema:"update：新时区"`
	Notify   *bool  `json:"notify,omitempty" jsonschema:"update：是否推送结果到已连接通道"`
	Confirm  bool   `json:"confirm,omitempty" jsonschema:"确认执行（update 修改 cron 时两步确认用）"`
}

// NewScheduleTools 构造定时任务三件套工具（agent.ScheduledManager 未装配时返回 nil）
func NewScheduleTools(mgr ScheduledManager, orgID, userID model.ID, agentID *model.ID) []tool.BaseTool {
	if mgr == nil {
		return nil
	}
	agentIDStr := ""
	if agentID != nil {
		agentIDStr = strconv.FormatInt(*agentID, 10)
	}
	return []tool.BaseTool{
		&schedCreateTool{mgr: mgr, orgID: orgID, userID: userID, agentID: agentIDStr, info: &schema.ToolInfo{
			Name: "create_scheduled_task",
			Desc: "创建定时任务：按 cron 周期定时执行一段指令（全新上下文运行，不带本对话历史），" +
				"执行记录可在网页端「定时任务」查看，可推送结果到用户已连接的微信。" +
				"防误配流程：第一次调用【不要】带 confirm，会返回执行计划（周期说明+未来3次执行时间），" +
				"把计划复述给用户确认后，再带 confirm=true 重新调用完成创建。" +
				"prompt 必须完整自包含（执行时看不到当前对话），用户的要求要写全。",
			ParamsOneOf: schema.NewParamsOneOfByJSONSchema(jsonschema.Reflect(schedCreateArgs{})),
		}},
		&schedListTool{mgr: mgr, userID: userID, info: &schema.ToolInfo{
			Name: "list_scheduled_tasks",
			Desc: "列出用户的全部定时任务（ID、名称、周期、状态、下次执行时间、最近执行结果）。" +
				"修改/暂停/删除前先调用本工具拿到任务 ID。",
			ParamsOneOf: schema.NewParamsOneOfByJSONSchema(jsonschema.Reflect(schedListArgs{})),
		}},
		&schedManageTool{mgr: mgr, orgID: orgID, userID: userID, agentID: agentIDStr, info: &schema.ToolInfo{
			Name: "manage_scheduled_task",
			Desc: "管理定时任务：暂停(pause)/恢复(resume)/删除(delete)/修改(update)。" +
				"update 可改名称、执行内容、周期、推送设置；修改 cron 时先不带 confirm 调用返回新计划预览，" +
				"用户确认后再带 confirm=true 提交（其他字段的 update 无需 confirm）。",
			ParamsOneOf: schema.NewParamsOneOfByJSONSchema(jsonschema.Reflect(schedManageArgs{})),
		}},
	}
}

// ----- create -----

type schedCreateTool struct {
	mgr     ScheduledManager
	orgID   model.ID
	userID  model.ID
	agentID string // 创建者 agent（任务绑定它执行；空=助理）
	info    *schema.ToolInfo
}

func (t *schedCreateTool) Info(ctx context.Context) (*schema.ToolInfo, error) { return t.info, nil }

func (t *schedCreateTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	args := schedCreateArgs{}
	if argumentsInJSON != "" {
		if err := json.Unmarshal([]byte(argumentsInJSON), &args); err != nil {
			return "", fmt.Errorf("create_scheduled_task 入参解析失败: %w", err)
		}
	}
	req := service.SchedReq{
		Name: args.Name, Prompt: args.Prompt, CronExpr: args.CronExpr,
		Timezone: args.Timezone, Notify: args.Notify,
	}
	if t.agentID != "" { // 绑定创建者 agent 执行（空=助理，由 service 解析）
		req.AgentID = &t.agentID
	}
	if !args.Confirm {
		// 第一步：返回执行计划预览（不创建）
		preview, err := t.mgr.PreviewCron(args.CronExpr, args.Timezone)
		if err != nil {
			return "", err
		}
		return previewText("待创建的定时任务", args.Name, args.Prompt, preview,
			notifyOf(args.Notify)+"。以上计划未经确认——未真正创建。"), nil
	}
	task, preview, err := t.mgr.Create(ctx, t.orgID, t.userID, req, "chat")
	if err != nil {
		return "", err
	}
	return previewText("已创建定时任务", task.Name, task.Prompt, preview,
		notifyOf(&task.Notify)+"。任务 ID："+strconv.FormatInt(task.ID, 10)+
			"；执行记录见网页端「定时任务」。"), nil
}

// ----- list -----

type schedListTool struct {
	mgr    ScheduledManager
	userID model.ID
	info   *schema.ToolInfo
}

func (t *schedListTool) Info(ctx context.Context) (*schema.ToolInfo, error) { return t.info, nil }

func (t *schedListTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	tasks, err := t.mgr.List(ctx, t.userID)
	if err != nil {
		return "", err
	}
	if len(tasks) == 0 {
		return "当前没有任何定时任务。", nil
	}
	var b strings.Builder
	for _, t := range tasks {
		fmt.Fprintf(&b, "ID=%d｜%s｜%s｜%s｜", t.ID, t.Name, statusText(t.Status), t.CronExpr)
		if t.NextRunAt != nil && t.Status == model.SchedActive {
			fmt.Fprintf(&b, "下次 %s｜", t.NextRunAt.Local().Format("01-02 15:04"))
		}
		fmt.Fprintf(&b, "最近执行：%s\n", lastResultText(&t))
	}
	return b.String(), nil
}

// ----- manage -----

type schedManageTool struct {
	mgr     ScheduledManager
	orgID   model.ID
	userID  model.ID
	agentID string
	info    *schema.ToolInfo
}

func (t *schedManageTool) Info(ctx context.Context) (*schema.ToolInfo, error) { return t.info, nil }

func (t *schedManageTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	args := schedManageArgs{}
	if argumentsInJSON != "" {
		if err := json.Unmarshal([]byte(argumentsInJSON), &args); err != nil {
			return "", fmt.Errorf("manage_scheduled_task 入参解析失败: %w", err)
		}
	}
	taskID, err := strconv.ParseInt(strings.TrimSpace(args.TaskID), 10, 64)
	if err != nil || taskID <= 0 {
		return "", fmt.Errorf("task_id 不正确")
	}

	switch args.Action {
	case "pause":
		if _, err := t.mgr.SetStatus(ctx, t.userID, taskID, model.SchedPaused); err != nil {
			return "", err
		}
		return "任务已暂停（不再触发，可随时恢复）。", nil
	case "resume":
		if _, err := t.mgr.SetStatus(ctx, t.userID, taskID, model.SchedActive); err != nil {
			return "", err
		}
		return "任务已恢复，将按周期继续执行。", nil
	case "delete":
		if err := t.mgr.Delete(ctx, t.userID, taskID); err != nil {
			return "", err
		}
		return "任务已删除（执行记录一并删除）。", nil
	case "update":
		return t.runUpdate(ctx, taskID, args)
	default:
		return "", fmt.Errorf("action 只支持 pause/resume/delete/update")
	}
}

// runUpdate 修改：cron 变更走两步确认（先预览），其余字段直接生效
func (t *schedManageTool) runUpdate(ctx context.Context, taskID model.ID, args schedManageArgs) (string, error) {
	// 先取现状（缺省字段沿用原值）
	tasks, err := t.mgr.List(ctx, t.userID)
	if err != nil {
		return "", err
	}
	var cur *model.ScheduledTask
	for i := range tasks {
		if tasks[i].ID == taskID {
			cur = &tasks[i]
			break
		}
	}
	if cur == nil {
		return "", fmt.Errorf("任务不存在或已删除（ID=%d）", taskID)
	}
	req := service.SchedReq{
		Name:     schedOrDefault(args.Name, cur.Name),
		Prompt:   schedOrDefault(args.Prompt, cur.Prompt),
		CronExpr: schedOrDefault(args.CronExpr, cur.CronExpr),
		Timezone: schedOrDefault(args.Timezone, cur.Timezone),
		Notify:   args.Notify, // nil=不改动
		// AgentID 保持 nil：管理操作不改执行绑定
	}
	cronChanged := strings.TrimSpace(args.CronExpr) != "" && strings.TrimSpace(args.CronExpr) != cur.CronExpr
	if cronChanged && !args.Confirm {
		preview, err := t.mgr.PreviewCron(req.CronExpr, req.Timezone)
		if err != nil {
			return "", err
		}
		return previewText("待确认的修改（任务："+cur.Name+"）", req.Name, req.Prompt, preview,
			"原周期："+cur.CronExpr+"。以上修改未经确认——未生效。"), nil
	}
	updated, err := t.mgr.Update(ctx, t.orgID, t.userID, taskID, req)
	if err != nil {
		return "", err
	}
	out := "任务已更新。"
	if updated.NextRunAt != nil && updated.Status == model.SchedActive {
		out += "下次执行：" + updated.NextRunAt.Local().Format("2006-01-02 15:04") + "。"
	}
	return out, nil
}

// ----- 共用输出格式化 -----

// previewText 预览/结果统一文案（给 AI 复述给用户用）
func previewText(head, name, prompt string, p *service.CronPreview, tail string) string {
	var b strings.Builder
	b.WriteString("【" + head + "】\n")
	b.WriteString("名称：" + name + "\n")
	b.WriteString("执行内容：" + prompt + "\n")
	if p != nil {
		b.WriteString("周期：" + p.Desc + "\n")
		b.WriteString("未来执行时间：\n")
		for _, t := range p.NextRuns {
			b.WriteString("  · " + t + "\n")
		}
	}
	if tail != "" {
		b.WriteString(tail)
	}
	return b.String()
}

func notifyOf(n *bool) string {
	if n != nil && !*n {
		return "执行完成后不推送外部通道"
	}
	return "执行完成后推送到已连接的通道（如微信）"
}

func statusText(s string) string {
	if s == model.SchedActive {
		return "启用中"
	}
	return "已暂停"
}

func lastResultText(t *model.ScheduledTask) string {
	switch t.LastStatus {
	case model.SchedRunSuccess:
		return "成功"
	case model.SchedRunFailed:
		if t.LastError != "" {
			return "失败（" + t.LastError + "）"
		}
		return "失败"
	case model.SchedRunRunning:
		return "执行中"
	default:
		return "尚未执行"
	}
}

func schedOrDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}
