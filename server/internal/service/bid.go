package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ai-agent-go/server/internal/biddoc"
	"ai-agent-go/server/internal/config"
	"ai-agent-go/server/internal/docparse"
	"ai-agent-go/server/internal/docxgen"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/sandbox"
)

/*
 * bid.go：标书撰写工具的服务面（bid_writer 内置工具的后端）。
 *
 * 编排 biddoc 纯逻辑包与平台设施：
 *   - 沙箱文件下载（附件/招标文件）→ docparse 解析 → 图片提取 + VLM 描述 → biddoc.Extract；
 *   - 分析状态 JSON 持久化到沙箱 /workspace/.bid/（跨轮次复用）；
 *   - write：知识检索适配 → biddoc.DraftAll 逐章起草 → RenderDoc → docx 上传
 *     /workspace/outputs/（task 层 collectArtifacts 自动回收成文件卡片）。
 * agent 包只依赖本文件的窄接口（见 agent/bidtool.go）。
 */

// 沙箱内标书工作区（dot 目录：产物扫描会忽略，不产生多余文件卡片）
const (
	bidWorkDir   = "/workspace/.bid"
	bidAssetsDir = bidWorkDir + "/assets"
	bidAnalysis  = bidWorkDir + "/analysis.json"
	bidOutputs   = "/workspace/outputs"

	bidMaxSourceBytes = 100 << 20 // 单个解析文件上限
	bidMaxImages      = 12        // 单次分析收录图片上限（VLM 成本控制）
	bidMaxVLMBytes    = 3 << 20   // 走 VLM 描述的单图上限
	bidVLMWorkers     = 3
)

const bidVlmPrompt = "这是从投标相关文件中提取的一张图片。请用一句话（40字以内）说明它是什么类型的图片及主体内容（如：某公司营业执照扫描件 / 系统部署架构图 / 某产品实物照片 / 资质荣誉证书扫描件等）。"

// BidService 标书撰写服务
type BidService struct {
	Files     *FileService
	Kb        *KbService
	Providers repository.ModelProviderRepository
	Models    *ModelProviderService
	Cfg       config.Config
}

// BidAnalyzeReq analyze_tender 入参（agent 工具层组装）
type BidAnalyzeReq struct {
	OrgID, UserID, AgentID model.ID
	Files                  []string // 沙箱内文件路径（聊天附件在 /workspace/uploads/，见附件提示）
	Notes                  string   // 用户补充说明
	Ins                    sandbox.Instance
	Progress               func(string)
}

// BidWriteReq write_bid_document 入参
type BidWriteReq struct {
	OrgID, UserID, AgentID model.ID
	AnalysisPath           string                  // 分析文件路径（空=默认 /workspace/.bid/analysis.json）
	OutlineOverride        []biddoc.OutlineSection // 大纲覆盖（空=用分析产出的大纲）
	Extra                  string                  // 用户特别要求（透传每章起草）
	MustImages             []string                // 必须使用的图片 ID
	OutputName             string                  // 产物文件名（空=自动）
	Ins                    sandbox.Instance
	Progress               func(string)
}

// ---------- analyze ----------

// chatLlm 嵌套 LLM（org 默认 chat → .env 兜底，见 nestedllm.go）
func (s *BidService) chatLlm(ctx context.Context, orgID model.ID) (biddoc.Llm, error) {
	return nestedChatClient(ctx, orgID, s.Providers, s.Models, s.Cfg)
}

// AnalyzeTender 解析招标文件 → 结构化分析（含图片资产目录），状态存沙箱 .bid/
func (s *BidService) AnalyzeTender(ctx context.Context, req BidAnalyzeReq) (*biddoc.Analysis, string, error) {
	if req.Ins == nil {
		return nil, "", fmt.Errorf("沙箱未就绪")
	}
	if len(req.Files) == 0 {
		return nil, "", fmt.Errorf("未指定要解析的文件（请让用户把招标文件作为聊天附件上传，或给出沙箱内路径）")
	}
	report := bidProgress(req.Progress)

	llm, err := s.chatLlm(ctx, req.OrgID)
	if err != nil {
		return nil, "", err
	}
	if err := req.Ins.MkdirAll(ctx, bidAssetsDir); err != nil {
		return nil, "", fmt.Errorf("创建标书工作目录失败: %w", err)
	}

	var docs []biddoc.DocInput
	var images []bidExtractedImage
	var failed []string
	for _, path := range req.Files {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		report("解析文件：%s", filepath.Base(path))
		name, data, err := s.downloadSandbox(ctx, req.Ins, path)
		if err != nil {
			failed = append(failed, path+"（读取失败）")
			continue
		}
		doc, imgs, err := parseForBid(name, data)
		if err != nil {
			failed = append(failed, name+"（"+err.Error()+"）")
			continue
		}
		docs = append(docs, doc)
		images = append(images, imgs...)
	}
	if len(docs) == 0 && len(images) == 0 {
		if len(failed) > 0 {
			return nil, "", fmt.Errorf("全部文件解析失败：%s", strings.Join(failed, "；"))
		}
		return nil, "", fmt.Errorf("所有文件都没有可解析的内容")
	}
	notes := req.Notes
	if len(failed) > 0 {
		// 部分失败不阻断：分析模型可见，便于向用户说明
		notes = strings.TrimSpace(notes + "\n（注：以下附件解析失败已跳过：" + strings.Join(failed, "；") + "）")
	}

	// 图片资产：去重 → VLM 描述 → 上传沙箱 assets 目录
	assets := s.collectAssets(ctx, req.OrgID, req.Ins, images, report)

	analysis, err := biddoc.Extract(ctx, llm, docs, notes, req.Progress)
	if err != nil {
		return nil, "", err
	}
	analysis.Assets = assets

	if err := s.saveAnalysis(ctx, req.Ins, analysis); err != nil {
		return nil, "", err
	}
	report("分析完成，详情已存 %s", bidAnalysis)
	return analysis, bidAnalysis, nil
}

// ---------- plan / write ----------

// PlanBid write 两步确认的计划预览
func (s *BidService) PlanBid(ctx context.Context, ins sandbox.Instance, analysisPath string, outlineOverride []biddoc.OutlineSection) (*biddoc.WritePlan, error) {
	a, path, err := s.loadAnalysis(ctx, ins, analysisPath)
	if err != nil {
		return nil, err
	}
	outline := NormalizeOutline(outlineOverride)
	if len(outline) == 0 {
		outline = a.Outline
	}
	return &biddoc.WritePlan{
		ProjectName:  a.ProjectName,
		Sections:     outline,
		FileImages:   len(a.Assets),
		Missing:      a.Missing,
		AnalysisFile: path,
	}, nil
}

// WriteBid 逐章起草并渲染 docx，落 /workspace/outputs/（自动回收成文件卡片）
func (s *BidService) WriteBid(ctx context.Context, req BidWriteReq) (*biddoc.WriteResult, error) {
	if req.Ins == nil {
		return nil, fmt.Errorf("沙箱未就绪")
	}
	report := bidProgress(req.Progress)

	analysis, _, err := s.loadAnalysis(ctx, req.Ins, req.AnalysisPath)
	if err != nil {
		return nil, fmt.Errorf("读取招标分析失败（请先调用 analyze_tender）: %w", err)
	}
	outline := NormalizeOutline(req.OutlineOverride)

	llm, err := s.chatLlm(ctx, req.OrgID)
	if err != nil {
		return nil, err
	}
	kb := bidKbSource{s: s, orgID: req.OrgID, userID: req.UserID, agentID: req.AgentID}

	report("开始撰写：共 %d 章，逐章检索知识库素材并生成（预计 3-8 分钟）…", len(outlineOf(analysis, outline)))
	drafts, err := biddoc.DraftAll(ctx, llm, kb, analysis, biddoc.WriteOpts{
		Outline:    outline,
		Extra:      req.Extra,
		MustImages: req.MustImages,
		Progress:   req.Progress,
	})
	if err != nil {
		return nil, err
	}

	name := SanitizeDocName(req.OutputName)
	if name == "" {
		name = "标书-" + SanitizeDocName(analysis.ProjectName) + "-" + time.Now().Format("20060102")
	}
	if name == "标书--" || strings.Trim(name, "-") == "" {
		name = "标书-" + time.Now().Format("20060102")
	}
	outPath := bidOutputs + "/" + name + ".docx"

	report("渲染 Word 文档并嵌入图片…")
	resolver := s.imageResolver(ctx, req.Ins, analysis)
	res, docx := biddoc.RenderDoc(analysis, drafts, resolver, outPath)

	if err := req.Ins.MkdirAll(ctx, bidOutputs); err != nil {
		return nil, fmt.Errorf("创建输出目录失败: %w", err)
	}
	if err := req.Ins.Upload(ctx, outPath, bytes.NewReader(docx)); err != nil {
		return nil, fmt.Errorf("标书写入沙箱失败: %w", err)
	}
	// markdown 存档（dot 目录，不产生文件卡片，供后续迭代用）
	_ = req.Ins.Upload(ctx, bidWorkDir+"/"+name+".md", strings.NewReader(res.Markdown))

	report("标书已生成：%s", outPath)
	return res, nil
}

// ---------- 内部 ----------

// bidExtractedImage docparse 抽出的图片
type bidExtractedImage struct {
	Data    []byte
	Mime    string
	Ext     string
	SrcName string // 来源文件名（图注/资产名用）
}

// parseForBid 一份文件 → 文本输入 + 抽出图片
func parseForBid(name string, data []byte) (biddoc.DocInput, []bidExtractedImage, error) {
	var doc biddoc.DocInput
	doc.FileName = name
	if len(data) > bidMaxSourceBytes {
		return doc, nil, fmt.Errorf("文件超过 %dMB 上限", bidMaxSourceBytes>>20)
	}
	blocks, err := docparse.Parse(name, data)
	if err != nil {
		return doc, nil, err
	}
	blocks = docparse.MergeConsecutiveTables(blocks)

	isImageFile := false
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".webp":
		isImageFile = true
	}
	var b strings.Builder
	var images []bidExtractedImage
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
		case docparse.BlockImage:
			if len(blk.Image) == 0 {
				continue
			}
			imgName := name
			if !isImageFile {
				imgName = fmt.Sprintf("%s-图%d%s", strings.TrimSuffix(name, filepath.Ext(name)), len(images)+1, blk.ImageExt)
			}
			images = append(images, bidExtractedImage{
				Data: blk.Image, Mime: blk.ImageMime, Ext: blk.ImageExt, SrcName: imgName,
			})
		}
	}
	doc.Text = strings.TrimSpace(b.String())
	return doc, images, nil
}

// collectAssets 图片资产编目：sha256 去重 → 截断 → VLM 描述 → 上传沙箱
func (s *BidService) collectAssets(ctx context.Context, orgID model.ID, ins sandbox.Instance, images []bidExtractedImage, report func(string, ...any)) []biddoc.ImageAsset {
	seen := map[string]bool{}
	var uniq []bidExtractedImage
	for _, img := range images {
		sum := sha256.Sum256(img.Data)
		key := hex.EncodeToString(sum[:])
		if seen[key] {
			continue
		}
		seen[key] = true
		uniq = append(uniq, img)
	}
	if len(uniq) > bidMaxImages {
		uniq = uniq[:bidMaxImages]
	}
	if len(uniq) == 0 {
		return nil
	}

	descs := s.describeImages(ctx, orgID, uniq, report)

	var assets []biddoc.ImageAsset
	for i, img := range uniq {
		id := fmt.Sprintf("a%d", i+1)
		ext := strings.TrimPrefix(img.Ext, ".")
		if ext == "" {
			ext = extOfMimeService(img.Mime)
		}
		path := fmt.Sprintf("%s/%s.%s", bidAssetsDir, id, ext)
		if err := ins.Upload(ctx, path, bytes.NewReader(img.Data)); err != nil {
			continue // 单图失败不阻断
		}
		assets = append(assets, biddoc.ImageAsset{
			ID: id, Source: "file", Path: path,
			Name: filepath.Base(img.SrcName),
			Desc: descs[i],
		})
	}
	return assets
}

// describeImages VLM 批量描述（无 VLM 配置时空描述，起草层用文件名兜底）
func (s *BidService) describeImages(ctx context.Context, orgID model.ID, images []bidExtractedImage, report func(string, ...any)) []string {
	report("识别 %d 张图片内容…", len(images))
	inputs := make([]ImageDescInput, len(images))
	for i, img := range images {
		inputs[i] = ImageDescInput{Data: img.Data, Mime: img.Mime, Ext: img.Ext}
	}
	return vlmDescribeImages(ctx, orgID, s.Providers, s.Models, inputs, bidVlmPrompt, bidMaxVLMBytes, bidVLMWorkers)
}

// imageResolver 渲染期图片取回：kb:<fileID>（知识库）/ aN（分析资产）/ 沙箱绝对路径
func (s *BidService) imageResolver(ctx context.Context, ins sandbox.Instance, a *biddoc.Analysis) docxgen.ImageResolver {
	assetByID := map[string]biddoc.ImageAsset{}
	for _, img := range a.Assets {
		assetByID[img.ID] = img
	}
	return func(id string) ([]byte, string, bool) {
		id = strings.TrimSpace(id)
		if fileID, ok := strings.CutPrefix(id, "kb:"); ok {
			fid, err := strconv.ParseInt(strings.TrimSpace(fileID), 10, 64)
			if err != nil || fid <= 0 {
				return nil, "", false
			}
			f, err := s.Files.Get(ctx, model.ID(fid))
			if err != nil {
				return nil, "", false
			}
			rc, err := s.Files.Open(ctx, f)
			if err != nil {
				return nil, "", false
			}
			defer func() { _ = rc.Close() }()
			data, err := io.ReadAll(io.LimitReader(rc, bidMaxSourceBytes))
			if err != nil || len(data) == 0 {
				return nil, "", false
			}
			ext := strings.TrimPrefix(filepath.Ext(f.Name), ".")
			if ext == "" {
				// 文件名无扩展名时按内容探测，避免 Content-Types 不匹配打不开图
				switch http.DetectContentType(data[:min(len(data), 512)]) {
				case "image/jpeg":
					ext = "jpeg"
				case "image/gif":
					ext = "gif"
				case "image/bmp":
					ext = "bmp"
				case "image/webp":
					ext = "webp"
				default:
					ext = "png"
				}
			}
			return data, ext, true
		}
		if asset, ok := assetByID[id]; ok && asset.Source == "file" && asset.Path != "" {
			_, data, err := s.downloadSandbox(ctx, ins, asset.Path)
			if err != nil || len(data) == 0 {
				return nil, "", false
			}
			return data, strings.TrimPrefix(filepath.Ext(asset.Path), "."), true
		}
		if strings.HasPrefix(id, "/workspace/") || strings.HasPrefix(id, "/mnt/") {
			_, data, err := s.downloadSandbox(ctx, ins, id)
			if err != nil || len(data) == 0 {
				return nil, "", false
			}
			return data, strings.TrimPrefix(filepath.Ext(id), "."), true
		}
		return nil, "", false
	}
}

// downloadSandbox 沙箱文件 → 内存（含大小上限）
func (s *BidService) downloadSandbox(ctx context.Context, ins sandbox.Instance, path string) (string, []byte, error) {
	rc, err := ins.Download(ctx, path)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, bidMaxSourceBytes))
	if err != nil {
		return "", nil, fmt.Errorf("读取内容失败: %w", err)
	}
	return filepath.Base(path), data, nil
}

// loadAnalysis 从沙箱读取分析状态
func (s *BidService) loadAnalysis(ctx context.Context, ins sandbox.Instance, path string) (*biddoc.Analysis, string, error) {
	if strings.TrimSpace(path) == "" {
		path = bidAnalysis
	}
	_, data, err := s.downloadSandbox(ctx, ins, path)
	if err != nil {
		return nil, path, fmt.Errorf("读取 %s 失败: %w", path, err)
	}
	var a biddoc.Analysis
	if err := json.Unmarshal(data, &a); err != nil {
		return nil, path, fmt.Errorf("%s 不是合法的分析文件: %w", path, err)
	}
	return &a, path, nil
}

// saveAnalysis 分析状态持久化（JSON + 人可读 markdown）
func (s *BidService) saveAnalysis(ctx context.Context, ins sandbox.Instance, a *biddoc.Analysis) error {
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	if err := ins.Upload(ctx, bidAnalysis, bytes.NewReader(data)); err != nil {
		return fmt.Errorf("分析结果保存失败: %w", err)
	}
	md := biddoc.FormatAnalyzeResult(a, bidAnalysis, len(a.Assets))
	_ = ins.Upload(ctx, bidWorkDir+"/analysis.md", strings.NewReader(md))
	return nil
}

// bidKbSource KbService → biddoc.KbSource（闭包身份）
type bidKbSource struct {
	s                      *BidService
	orgID, userID, agentID model.ID
}

func (k bidKbSource) Retrieve(ctx context.Context, query string, topK int) ([]biddoc.Hit, error) {
	if strings.TrimSpace(query) == "" {
		return nil, nil
	}
	hits, err := k.s.Kb.RetrieveForAgent(ctx, k.orgID, k.userID, k.agentID, query, topK)
	if err != nil {
		return nil, err
	}
	out := make([]biddoc.Hit, 0, len(hits))
	for _, h := range hits {
		imgID := ""
		if h.ImageFileID != nil {
			imgID = strconv.FormatInt(int64(*h.ImageFileID), 10)
		}
		out = append(out, biddoc.Hit{
			DocName: h.DocName, Content: h.Content, ChunkType: h.ChunkType,
			ImageFileID: imgID, ImageName: h.DocName, Score: h.Score,
		})
	}
	return out, nil
}

// NormalizeOutline 大纲覆盖清洗（编号/层级/字数），service 外也供工具层复用
func NormalizeOutline(in []biddoc.OutlineSection) []biddoc.OutlineSection {
	out := make([]biddoc.OutlineSection, 0, len(in))
	for _, sec := range in {
		sec.Title = strings.TrimSpace(sec.Title)
		if sec.Title == "" {
			continue
		}
		if sec.Level < 1 {
			sec.Level = 1
		}
		if sec.Level > 3 {
			sec.Level = 3
		}
		if sec.TargetWords <= 0 {
			sec.TargetWords = 800
		}
		if sec.TargetWords > 4000 {
			sec.TargetWords = 4000
		}
		sec.ID = fmt.Sprintf("s%d", len(out)+1)
		out = append(out, sec)
	}
	return out
}

// SanitizeDocName 产物文件名清洗（标书/软著/合同报告共用）
func SanitizeDocName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', '\n', '\r', '\t':
			continue
		}
		b.WriteRune(r)
	}
	out := strings.TrimSpace(b.String())
	if r := []rune(out); len(r) > 60 {
		return string(r[:60])
	}
	return out
}

// bidProgress progress 回调的 printf 风格包装（nil 安全）
func bidProgress(p func(string)) func(string, ...any) {
	if p == nil {
		return func(string, ...any) {}
	}
	return func(format string, args ...any) { p(fmt.Sprintf(format, args...)) }
}

// outlineOf 生效大纲
func outlineOf(a *biddoc.Analysis, override []biddoc.OutlineSection) []biddoc.OutlineSection {
	if len(override) > 0 {
		return override
	}
	return a.Outline
}
