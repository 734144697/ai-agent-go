package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"

	"ai-agent-go/server/internal/biddoc"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/sandbox"
	"ai-agent-go/server/internal/service"
)

/*
 * bidtool.go：标书撰写 → eino 内置工具（agent 级挂载，见 builtin.go）。
 *
 * 两个工具对应投标专员的工作流：
 *   analyze_tender     读招标文件 → 结构化要求 + 标书大纲 + 待补清单（附件图片自动编目）；
 *   write_bid_document  两步确认 → 逐章检索知识库素材起草 → 渲染 docx 落 /workspace/outputs/。
 * 重活（PDF 解析、嵌套 LLM 起草、OOXML 渲染）都在 service.BidService，
 * 这里只做薄适配——kbtool.go 的同款路数。
 */

// BidWriterService 标书撰写服务面（service.BidService 实现；窄化避免 agent 依赖整个服务）
type BidWriterService interface {
	AnalyzeTender(ctx context.Context, req service.BidAnalyzeReq) (*biddoc.Analysis, string, error)
	PlanBid(ctx context.Context, ins sandbox.Instance, analysisPath string, outlineOverride []biddoc.OutlineSection) (*biddoc.WritePlan, error)
	WriteBid(ctx context.Context, req service.BidWriteReq) (*biddoc.WriteResult, error)
}

// NewBidTools 构造标书两件套工具（依赖/沙箱未就绪时返回 nil）
func NewBidTools(svc BidWriterService, orgID, userID model.ID, agentID *model.ID, ins sandbox.Instance, progress func(string)) []tool.BaseTool {
	if svc == nil || ins == nil {
		return nil
	}
	return []tool.BaseTool{
		&bidAnalyzeTool{svc: svc, orgID: orgID, userID: userID, agentID: agentID, ins: ins, progress: progress,
			info: &schema.ToolInfo{
				Name: "analyze_tender",
				Desc: "解析招标文件：读取沙箱里的招标文件（PDF/DOCX/PPTX/XLSX/TXT/MD，路径见附件提示，" +
					"聊天附件在 /workspace/uploads/ 下），抽取资格/技术/商务要求、评分标准（逐项含分值）、" +
					"格式要求、废标条款，并生成标书大纲与待补材料清单；附件里的图片（资质证书/架构图/产品图）" +
					"会被识别编目供标书嵌入。\n" +
					"使用时机：用户要写标书/投标文件/响应文件且已提供招标文件。用户还没上传时，" +
					"先请其把招标文件作为聊天附件上传（其他参考资料也可以一起解析）。\n" +
					"完成后：把大纲和待补清单复述给用户确认，用户同意后调用 write_bid_document 生成标书。",
				ParamsOneOf: schema.NewParamsOneOfByJSONSchema(jsonschema.Reflect(bidAnalyzeArgs{})),
			}},
		&bidWriteTool{svc: svc, orgID: orgID, userID: userID, agentID: agentID, ins: ins, progress: progress,
			info: &schema.ToolInfo{
				Name: "write_bid_document",
				Desc: "生成标书：按 analyze_tender 的大纲逐章撰写（自动检索知识库素材、嵌入可用图片），" +
					"渲染成 Word 文档交付，并附评分标准对照表、技术偏离表、待补充事项附录。\n" +
					"两步确认：第一次调用【不要】带 confirm，返回生成计划（章节/图片/待补清单），" +
					"复述给用户确认后再带 confirm=true 重新调用才真正生成（耗时 3-8 分钟，会产生较多模型调用）。\n" +
					"outline_override 可在用户要求调整章节时覆盖大纲（reqIds/scoringIds 沿用分析结果里的编号）。",
				ParamsOneOf: schema.NewParamsOneOfByJSONSchema(jsonschema.Reflect(bidWriteArgs{})),
			}},
	}
}

// ---------- analyze_tender ----------

// bidAnalyzeArgs analyze_tender 入参
type bidAnalyzeArgs struct {
	Files []string `json:"files" jsonschema_description:"要解析的文件在沙箱内的路径列表（至少 1 个；招标文件必传，其他参考资料可选）。聊天附件的路径见消息里的附件提示"`
	Notes string   `json:"notes,omitempty" jsonschema_description:"用户对本次投标的补充说明（如：重点突出什么、公司情况、特殊要求），会参与大纲设计"`
}

type bidAnalyzeTool struct {
	svc      BidWriterService
	orgID    model.ID
	userID   model.ID
	agentID  *model.ID
	ins      sandbox.Instance
	progress func(string)
	info     *schema.ToolInfo
}

func (t *bidAnalyzeTool) Info(ctx context.Context) (*schema.ToolInfo, error) { return t.info, nil }

func (t *bidAnalyzeTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	args := bidAnalyzeArgs{}
	if argumentsInJSON != "" {
		if err := json.Unmarshal([]byte(argumentsInJSON), &args); err != nil {
			return "", fmt.Errorf("analyze_tender 入参解析失败: %w", err)
		}
	}
	var files []string
	for _, f := range args.Files {
		if strings.TrimSpace(f) != "" {
			files = append(files, strings.TrimSpace(f))
		}
	}
	if len(files) == 0 {
		return "", fmt.Errorf("analyze_tender 的 files 不能为空（请让用户把招标文件作为聊天附件上传，路径见附件提示）")
	}
	a, analysisPath, err := t.svc.AnalyzeTender(ctx, service.BidAnalyzeReq{
		OrgID: t.orgID, UserID: t.userID, AgentID: agentIDValue(t.agentID),
		Files: files, Notes: args.Notes, Ins: t.ins, Progress: t.progress,
	})
	if err != nil {
		return "", err
	}
	return biddoc.FormatAnalyzeResult(a, analysisPath, len(a.Assets)), nil
}

// ---------- write_bid_document ----------

// bidWriteArgs write_bid_document 入参
type bidWriteArgs struct {
	AnalysisPath    string                  `json:"analysis_path,omitempty" jsonschema_description:"analyze_tender 返回的分析文件路径（通常不用改，默认 /workspace/.bid/analysis.json）"`
	OutlineOverride []biddoc.OutlineSection `json:"outline_override,omitempty" jsonschema_description:"覆盖大纲（用户要求调整章节结构时才填；reqIds/scoringIds/level/title/targetWords/notes 字段沿用分析结果的编号与语义）"`
	Extra           string                  `json:"extra,omitempty" jsonschema_description:"用户特别要求（写作风格、公司名称、补充信息等），会注入每一章的撰写"`
	MustImages      []string                `json:"must_use_images,omitempty" jsonschema_description:"必须嵌入标书的图片 ID（来自 analyze_tender 结果的图片目录，如 a1、a2）"`
	OutputName      string                  `json:"output_name,omitempty" jsonschema_description:"产物文件名（不含扩展名；默认 标书-项目名-日期）"`
	Confirm         bool                    `json:"confirm,omitempty" jsonschema_description:"确认生成。第一次调用不带：返回生成计划预览，用户确认后带 confirm=true 才真正生成"`
}

type bidWriteTool struct {
	svc      BidWriterService
	orgID    model.ID
	userID   model.ID
	agentID  *model.ID
	ins      sandbox.Instance
	progress func(string)
	info     *schema.ToolInfo
}

func (t *bidWriteTool) Info(ctx context.Context) (*schema.ToolInfo, error) { return t.info, nil }

func (t *bidWriteTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	args := bidWriteArgs{}
	if argumentsInJSON != "" {
		if err := json.Unmarshal([]byte(argumentsInJSON), &args); err != nil {
			return "", fmt.Errorf("write_bid_document 入参解析失败: %w", err)
		}
	}
	if !args.Confirm {
		plan, err := t.svc.PlanBid(ctx, t.ins, args.AnalysisPath, args.OutlineOverride)
		if err != nil {
			return "", err
		}
		return biddoc.FormatWritePlan(plan), nil
	}
	res, err := t.svc.WriteBid(ctx, service.BidWriteReq{
		OrgID: t.orgID, UserID: t.userID, AgentID: agentIDValue(t.agentID),
		AnalysisPath:    args.AnalysisPath,
		OutlineOverride: args.OutlineOverride,
		Extra:           args.Extra,
		MustImages:      args.MustImages,
		OutputName:      args.OutputName,
		Ins:             t.ins,
		Progress:        t.progress,
	})
	if err != nil {
		return "", err
	}
	return biddoc.FormatWriteResult(res), nil
}

// agentIDValue 指针 → 值（nil=0，助理会话）
func agentIDValue(id *model.ID) model.ID {
	if id != nil {
		return *id
	}
	return 0
}
