package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"

	"ai-agent-go/server/internal/legal"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/sandbox"
	"ai-agent-go/server/internal/service"
)

/*
 * contracttool.go：合同审查 → eino 内置工具（contract_review，见 builtin.go）。
 * 单步直出（审查成本低，无需两步确认）；立场是审查质量的关键——
 * 工具描述强制要求先问清用户代表哪一方。
 */

// ContractReviewer 合同审查服务面（service.ContractService 实现）
type ContractReviewer interface {
	ReviewContract(ctx context.Context, req service.ContractReviewReq) (*legal.ReviewResult, string, error)
}

// NewContractReviewTool 构造合同审查工具（依赖/沙箱未就绪返回 nil）
func NewContractReviewTool(svc ContractReviewer, orgID model.ID, ins sandbox.Instance, progress func(string)) tool.BaseTool {
	if svc == nil || ins == nil {
		return nil
	}
	return &contractTool{svc: svc, orgID: orgID, ins: ins, progress: progress,
		info: &schema.ToolInfo{
			Name: "review_contract",
			Desc: "审查合同并出具专业风险报告：识别对指定立场不利的条款（原文引用+页码+风险分析+" +
				"可直接替换的修改建议文本）、评定风险等级（高/中/低）、指出缺失的保护性条款、" +
				"给出综合结论与谈判优先级、签约前检查清单。产出 Word 报告供下载。\n" +
				"【重要】审查立场决定结论方向——调用前必须先问清用户代表哪一方" +
				"（如：我们是甲方/采购方，还是乙方/供货方），再传入 position；" +
				"用户说不清时传\"中立\"并在结果里说明。\n" +
				"使用时机：用户发来合同（PDF/DOCX 等）要求审查/看看有没有坑/帮忙把关时直接调用。",
			ParamsOneOf: schema.NewParamsOneOfByJSONSchema(jsonschema.Reflect(contractArgs{})),
		}}
}

// contractArgs review_contract 入参
type contractArgs struct {
	Files      []string `json:"files" jsonschema_description:"合同文件在沙箱内的路径（聊天附件在 /workspace/uploads/ 下，见附件提示；可多份，如主合同+补充协议）"`
	Position   string   `json:"position,omitempty" jsonschema_description:"审查立场：用户代表哪一方，如 甲方（采购方）/乙方（供应商）/出租方/承租方。必须先问用户；不传按中立审查"`
	Focus      string   `json:"focus,omitempty" jsonschema_description:"用户特别关注的风险点（如：付款条件、知识产权归属、违约金上限），会重点审查"`
	Background string   `json:"background,omitempty" jsonschema_description:"交易背景说明（如：对方是大客户议价空间小），影响建议的分寸"`
	OutputName string   `json:"output_name,omitempty" jsonschema_description:"报告文件名（不含扩展名；默认 合同审查报告-合同名-日期）"`
}

type contractTool struct {
	svc      ContractReviewer
	orgID    model.ID
	ins      sandbox.Instance
	progress func(string)
	info     *schema.ToolInfo
}

func (t *contractTool) Info(ctx context.Context) (*schema.ToolInfo, error) { return t.info, nil }

func (t *contractTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	args := contractArgs{}
	if argumentsInJSON != "" {
		if err := json.Unmarshal([]byte(argumentsInJSON), &args); err != nil {
			return "", fmt.Errorf("review_contract 入参解析失败: %w", err)
		}
	}
	var files []string
	for _, f := range args.Files {
		if strings.TrimSpace(f) != "" {
			files = append(files, strings.TrimSpace(f))
		}
	}
	if len(files) == 0 {
		return "", fmt.Errorf("review_contract 的 files 不能为空（请让用户把合同作为聊天附件上传，路径见附件提示）")
	}
	result, reportPath, err := t.svc.ReviewContract(ctx, service.ContractReviewReq{
		OrgID:      t.orgID,
		Files:      files,
		Position:   args.Position,
		Focus:      args.Focus,
		Background: args.Background,
		OutputName: args.OutputName,
		Ins:        t.ins,
		Progress:   t.progress,
	})
	if err != nil {
		return "", err
	}
	return legal.FormatReviewResult(result, reportPath), nil
}
