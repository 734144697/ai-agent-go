package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"

	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/sandbox"
	"ai-agent-go/server/internal/service"
	"ai-agent-go/server/internal/softdoc"
)

/*
 * softtool.go：软著材料 → eino 内置工具（copyright_docs，见 builtin.go）。
 * 两步确认：首调扫描出计划（语言/行数/名称候选/待补信息），confirm=true 生成三件套。
 * 重活在 service.SoftDocService，这里只做薄适配。
 */

// SoftDocWriter 软著材料服务面（service.SoftDocService 实现）
type SoftDocWriter interface {
	CopyrightPlan(ctx context.Context, ins sandbox.Instance, sourcePath string, screenshots []string) (*softdoc.CopyrightPlan, error)
	GenerateCopyright(ctx context.Context, req service.SoftDocGenReq) (*softdoc.CopyrightResult, error)
}

// NewSoftDocTool 构造软著材料工具（依赖/沙箱未就绪返回 nil）
func NewSoftDocTool(svc SoftDocWriter, orgID model.ID, ins sandbox.Instance, progress func(string)) tool.BaseTool {
	if svc == nil || ins == nil {
		return nil
	}
	return &softDocTool{svc: svc, orgID: orgID, ins: ins, progress: progress,
		info: &schema.ToolInfo{
			Name: "write_copyright_docs",
			Desc: "生成软件著作权申请材料三件套：①登记申请表（软件基本信息/开发环境/功能与技术特点）" +
				"②源程序文档（严格按版权保护中心要求：每页50行、页眉软件名+版本号，超3000行按前30页+后30页提交）" +
				"③用户手册（按功能模块撰写，界面截图自动嵌入）。\n" +
				"使用时机：用户要申请软著/软件著作权登记。让用户把源码打包（zip 或 tar.gz）作为聊天附件上传" +
				"（或提供沙箱内代码目录），有界面截图也一并上传。\n" +
				"两步确认：第一次调用【不要】带 confirm，返回代码扫描计划（语言/规模/名称候选/待补信息），" +
				"与用户确认软件全称、著作权人、开发完成日期后，带 confirm=true 重新调用生成。",
			ParamsOneOf: schema.NewParamsOneOfByJSONSchema(jsonschema.Reflect(softDocArgs{})),
		}}
}

// softDocArgs write_copyright_docs 入参
type softDocArgs struct {
	SourcePath     string   `json:"source_path" jsonschema_description:"源代码位置：zip/tar.gz 压缩包或代码目录在沙箱内的路径（聊天附件在 /workspace/uploads/ 下，见附件提示）"`
	SoftwareName   string   `json:"software_name,omitempty" jsonschema_description:"软件全称（建议以 软件/系统/平台/APP 结尾；不填则由代码分析给出候选）"`
	Version        string   `json:"version,omitempty" jsonschema_description:"版本号（默认 V1.0）"`
	Holder         string   `json:"holder,omitempty" jsonschema_description:"著作权人全称（与营业执照一致）"`
	CompletionDate string   `json:"completion_date,omitempty" jsonschema_description:"开发完成日期（如 2026-06-30）"`
	PublishDate    string   `json:"publish_date,omitempty" jsonschema_description:"首次发表日期（未发表不填）"`
	DevMode        string   `json:"dev_mode,omitempty" jsonschema_description:"开发方式：独立开发/合作开发/委托开发/下达任务开发（默认独立开发）"`
	DocType        string   `json:"doc_type,omitempty" jsonschema_description:"手册类型：用户手册/操作手册（默认用户手册）"`
	Screenshots    []string `json:"screenshots,omitempty" jsonschema_description:"界面截图在沙箱内的路径列表（聊天附件里的截图，手册会自动嵌入对应功能章节）"`
	Confirm        bool     `json:"confirm,omitempty" jsonschema_description:"确认生成。第一次调用不带：返回扫描计划，与用户确认后带 confirm=true 才真正生成"`
}

type softDocTool struct {
	svc      SoftDocWriter
	orgID    model.ID
	ins      sandbox.Instance
	progress func(string)
	info     *schema.ToolInfo
}

func (t *softDocTool) Info(ctx context.Context) (*schema.ToolInfo, error) { return t.info, nil }

func (t *softDocTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	args := softDocArgs{}
	if argumentsInJSON != "" {
		if err := json.Unmarshal([]byte(argumentsInJSON), &args); err != nil {
			return "", fmt.Errorf("write_copyright_docs 入参解析失败: %w", err)
		}
	}
	if strings.TrimSpace(args.SourcePath) == "" {
		return "", fmt.Errorf("write_copyright_docs 的 source_path 不能为空（请让用户上传源码 zip 压缩包，路径见附件提示）")
	}
	if !args.Confirm {
		plan, err := t.svc.CopyrightPlan(ctx, t.ins, args.SourcePath, args.Screenshots)
		if err != nil {
			return "", err
		}
		return softdoc.FormatPlan(plan), nil
	}
	res, err := t.svc.GenerateCopyright(ctx, service.SoftDocGenReq{
		OrgID:          t.orgID,
		SourcePath:     args.SourcePath,
		SoftwareName:   args.SoftwareName,
		Version:        args.Version,
		Holder:         args.Holder,
		CompletionDate: args.CompletionDate,
		PublishDate:    args.PublishDate,
		DevMode:        args.DevMode,
		DocType:        args.DocType,
		Screenshots:    args.Screenshots,
		Ins:            t.ins,
		Progress:       t.progress,
	})
	if err != nil {
		return "", err
	}
	return softdoc.FormatResult(res), nil
}
