package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/docparse"
	"ai-agent-go/server/internal/legal"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/sandbox"
)

/*
 * contract.go：合同审查工具的服务面（contract_review 内置工具后端）。
 *
 * 沙箱合同文件 → docparse 解析 → legal.Review 审查流水线 →
 * 报告 docx 上传 /workspace/outputs/（自动回收成文件卡片）。
 */

const (
	contractMaxSourceBytes = 100 << 20 // 单个合同文件上限
	contractOutputs        = "/workspace/outputs"
)

// ContractService 合同审查服务
type ContractService struct {
	Providers repository.ModelProviderRepository
	Models    *ModelProviderService
	Cfg       config.Config
}

// ContractReviewReq review_contract 入参
type ContractReviewReq struct {
	OrgID      model.ID
	Files      []string // 合同文件沙箱路径（附件在 /workspace/uploads/）
	Position   string   // 审查立场（如"甲方（采购方）"）
	Focus      string   // 特别关注点
	Background string   // 交易背景
	OutputName string   // 报告文件名（空=自动）
	Ins        sandbox.Instance
	Progress   func(string)
}

// chatLlm 嵌套 LLM（org 默认 chat → .env 兜底）
func (s *ContractService) chatLlm(ctx context.Context, orgID model.ID) (legal.Llm, error) {
	return nestedChatClient(ctx, orgID, s.Providers, s.Models, s.Cfg)
}

// ReviewContract 审查合同并产出报告；返回结果与报告沙箱路径
func (s *ContractService) ReviewContract(ctx context.Context, req ContractReviewReq) (*legal.ReviewResult, string, error) {
	if req.Ins == nil {
		return nil, "", fmt.Errorf("沙箱未就绪")
	}
	if len(req.Files) == 0 {
		return nil, "", fmt.Errorf("未指定合同文件（请让用户把合同作为聊天附件上传，或给出沙箱内路径）")
	}
	report := bidProgress(req.Progress)

	llm, err := s.chatLlm(ctx, req.OrgID)
	if err != nil {
		return nil, "", err
	}

	// 解析合同文本（部分失败继续，全失败报错）
	var docs []legal.DocInput
	var failed []string
	for _, p := range req.Files {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		name, data, err := s.downloadContract(ctx, req.Ins, p)
		if err != nil {
			failed = append(failed, p+"（读取失败）")
			continue
		}
		doc, err := parseContractDoc(name, data)
		if err != nil {
			failed = append(failed, name+"（"+err.Error()+"）")
			continue
		}
		if strings.TrimSpace(doc.Text) != "" {
			docs = append(docs, doc)
		}
	}
	if len(docs) == 0 {
		if len(failed) > 0 {
			return nil, "", fmt.Errorf("全部文件解析失败：%s", strings.Join(failed, "；"))
		}
		return nil, "", fmt.Errorf("合同内容为空")
	}
	if len(failed) > 0 {
		report("部分文件解析失败已跳过：%s", strings.Join(failed, "；"))
	}

	result, err := legal.Review(ctx, llm, docs, req.Position, req.Focus, req.Background, req.Progress)
	if err != nil {
		return nil, "", err
	}

	// 报告命名：合同名（或首个文件名）+ 日期
	name := SanitizeDocName(req.OutputName)
	if name == "" {
		name = SanitizeDocName(result.Info.ContractName)
	}
	if name == "" && len(req.Files) > 0 {
		name = SanitizeDocName(strings.TrimSuffix(filepath.Base(strings.TrimSpace(req.Files[0])), filepath.Ext(req.Files[0])))
	}
	if name == "" {
		name = "合同"
	}
	reportPath := fmt.Sprintf("%s/合同审查报告-%s-%s.docx", contractOutputs, name, time.Now().Format("20060102"))

	report("渲染审查报告…")
	docx := legal.RenderReport(result, reportPath)
	if err := req.Ins.MkdirAll(ctx, contractOutputs); err != nil {
		return nil, "", fmt.Errorf("创建输出目录失败: %w", err)
	}
	if err := req.Ins.Upload(ctx, reportPath, bytes.NewReader(docx)); err != nil {
		return nil, "", fmt.Errorf("报告写入沙箱失败: %w", err)
	}
	report("审查报告已生成：%s", reportPath)
	return result, reportPath, nil
}

// ---------- 内部 ----------

// downloadContract 沙箱合同 → 内存
func (s *ContractService) downloadContract(ctx context.Context, ins sandbox.Instance, p string) (string, []byte, error) {
	rc, err := ins.Download(ctx, p)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, contractMaxSourceBytes))
	if err != nil {
		return "", nil, fmt.Errorf("读取内容失败: %w", err)
	}
	return filepath.Base(p), data, nil
}

// parseContractDoc 合同文件 → 带页码标记的文本（图片块跳过——合同印章/签字页无审查价值）
func parseContractDoc(name string, data []byte) (legal.DocInput, error) {
	var doc legal.DocInput
	doc.FileName = name
	if len(data) > contractMaxSourceBytes {
		return doc, fmt.Errorf("文件超过 %dMB 上限", contractMaxSourceBytes>>20)
	}
	blocks, err := docparse.Parse(name, data)
	if err != nil {
		return doc, err
	}
	blocks = docparse.MergeConsecutiveTables(blocks)
	var b strings.Builder
	lastPage := -1
	for _, blk := range blocks {
		switch blk.Type {
		case docparse.BlockText, docparse.BlockTable:
			if blk.Page > 0 && blk.Page != lastPage {
				fmt.Fprintf(&b, "\n\n【第%d页】\n\n", blk.Page)
				lastPage = blk.Page
			}
			b.WriteString(blk.Content)
			b.WriteString("\n\n")
		}
	}
	doc.Text = strings.TrimSpace(b.String())
	if doc.Text == "" {
		return doc, fmt.Errorf("内容为空")
	}
	return doc, nil
}
