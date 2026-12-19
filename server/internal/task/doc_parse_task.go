package task

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"ai-agent-go/server/internal/aiclient"
	"ai-agent-go/server/internal/docparse"
	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/queue"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/service"
	"ai-agent-go/server/internal/storage"
	"ai-agent-go/server/internal/vector"
)

/*
 * doc_parse 任务（worker）：知识库文档解析入库流水线。
 *
 *   标记 running → 读 doc/kb/配置 → 取源字节 → 解析成块 →
 *   图片：落库(files)+VLM OCR 描述 → AI 切片规则 → 切片 → 批量向量化(pgvector) →
 *   doc=ready（计数+parse_meta 回填）；任何致命失败 → doc=failed + task=failed。
 *
 * 进度：解析20% → 图片40% → 切片50% → 向量化60~95% → 100%。
 * 失败清理：删已建切片 + 按 docId 删向量（幂等）。
 */

// VLM OCR 提示词
const vlmPrompt = `请把这张图片的内容转写为结构化的 markdown 文本，用于知识库检索：
- 若是表格/报表截图：输出完整 markdown 表格（保留行列结构）；
- 若是文字（扫描页/截图）：逐字转写，保留标题层级；
- 若是图表/流程图/照片：详细描述内容、关键数字与结论。
不要输出任何解释性废话，只输出转写结果。`

// vlmTextThreshold auto 模式下：页面文本少于该字符数视为"低文本页"，其图片走 OCR
const vlmTextThreshold = 200

type DocParseHandler struct {
	Docs      repository.KbDocRepository
	Kbs       repository.KbRepository
	Chunks    repository.KbChunkRepository
	Tasks     repository.TaskRepository
	Providers repository.ModelProviderRepository
	Store     storage.ObjectStore
	Vector    vector.VectorStore
	Files     *service.FileService
	Models    *service.ModelProviderService
}

// ProcessDocParse 实现 queue.DocParseProcessor
func (h *DocParseHandler) ProcessDocParse(ctx context.Context, p queue.DocParsePayload) error {
	ok, err := h.Tasks.TryMarkRunning(ctx, p.TaskID)
	if err != nil {
		return err
	}
	if !ok {
		return nil // 已被处理过（防重）
	}

	doc, err := h.Docs.GetByID(ctx, p.DocID)
	if err != nil {
		// 文档已被删除：任务直接结束（不重试）
		_ = h.Tasks.UpdateStatus(ctx, p.TaskID, model.TaskDone, "")
		return nil
	}
	kb, err := h.Kbs.GetByID(ctx, doc.KbID, doc.OrgID)
	if err != nil {
		return h.fail(ctx, p.TaskID, doc.ID, "知识库不存在")
	}

	// 配置解析
	cfg := parseKbJSON(kb.Config)

	fail := func(format string, args ...any) error {
		return h.fail(ctx, p.TaskID, doc.ID, fmt.Sprintf(format, args...))
	}

	// ① 源字节
	h.Docs.SetStatus(ctx, doc.ID, model.DocProcessing, "")
	_ = h.Tasks.UpdateProgress(ctx, p.TaskID, 10)
	source, err := h.sourceBytes(ctx, doc)
	if err != nil {
		return fail("读取源内容失败: %v", err)
	}

	// ② 解析成块
	var blocks []docparse.Block
	if doc.Source == model.DocSourceText {
		blocks, err = docparse.ParsePlainText(doc.Content)
	} else {
		blocks, err = docparse.Parse(doc.Name, source)
	}
	if err != nil {
		return fail("解析失败: %v", err)
	}
	stats := docparse.Stats(blocks)
	_ = h.Tasks.UpdateProgress(ctx, p.TaskID, 20)

	// ③ 图片处理：落库 + VLM 描述
	vlmClient := h.vlmClient(ctx, doc.OrgID, cfg.PdfMode)
	pageText := pageTextLens(blocks)
	imgFileIDs, err := h.processImages(ctx, doc, blocks, pageText, vlmClient, cfg.PdfMode)
	if err != nil {
		return fail("图片处理失败: %v", err)
	}
	_ = h.Tasks.UpdateProgress(ctx, p.TaskID, 45)

	// ④ 切片规则（AI 确定 / 手动）
	chatClient := h.chatClient(ctx, doc.OrgID)
	rules := docparse.DecideRules(ctx, chatClient, stats,
		cfg.Chunk.Mode == "manual",
		docparse.Rules{Method: cfg.Chunk.Method, TargetTokens: cfg.Chunk.TargetTokens, Overlap: cfg.Chunk.Overlap})
	_ = h.Tasks.UpdateProgress(ctx, p.TaskID, 50)

	// ⑤ 切片
	chunks := docparse.ChunkBlocks(blocks, rules)

	// ⑥ 切片落库 + 向量化
	err = h.persistChunks(ctx, p.TaskID, doc, kb, chunks, imgFileIDs, rules, stats)
	if err != nil {
		// 失败清理：切片 + 向量
		_ = h.Chunks.DeleteByDoc(context.WithoutCancel(ctx), doc.ID)
		_ = h.Vector.DeleteByFilter(context.WithoutCancel(ctx), kbCollection(doc.KbID), map[string]string{"docId": i64s(doc.ID)})
		return fail("%v", err)
	}

	// ⑦ 完成
	parseMeta := mustMetaJSON(rules, stats, cfg)
	doc.Status = model.DocReady
	doc.Error = ""
	doc.TokenCount = totalTokens(chunks)
	doc.ChunkCount = len(chunks)
	doc.ParseMeta = parseMeta
	if err := h.Docs.Update(ctx, doc); err != nil {
		return fail("更新文档状态失败: %v", err)
	}
	_ = h.Tasks.UpdateProgress(ctx, p.TaskID, 100)
	_ = h.Tasks.UpdateStatus(ctx, p.TaskID, model.TaskDone, "")
	logger.From(ctx).Info("doc parse done", "docId", doc.ID, "chunks", len(chunks), "tokens", doc.TokenCount)
	return nil
}

// fail 任务失败：doc=failed + task=failed（错误信息截断到列宽）
func (h *DocParseHandler) fail(ctx context.Context, taskID, docID model.ID, msg string) error {
	logger.From(ctx).Warn("doc parse failed", "docId", docID, "err", msg)
	_ = h.Docs.SetStatus(ctx, docID, model.DocFailed, truncateStr(msg, 500))
	return h.Tasks.UpdateStatus(ctx, taskID, model.TaskFailed, truncateStr(msg, 500))
}

// sourceBytes 读取源内容字节（upload=对象存储；text=content 字段）
func (h *DocParseHandler) sourceBytes(ctx context.Context, doc *model.KbDoc) ([]byte, error) {
	if doc.Source == model.DocSourceText {
		return []byte(doc.Content), nil
	}
	if doc.FileID == nil {
		return nil, errs.BadRequest("文档缺少源文件")
	}
	// FileService 不直接暴露，这里经由 Files 仓储 + 存储（FileService 属 api 装配；worker 有自己的 Store）
	return readSource(ctx, h.Files, doc.FileID)
}

// processImages 图片块处理：落库 + VLM 描述回填（in-place 修改 blocks）
func (h *DocParseHandler) processImages(ctx context.Context, doc *model.KbDoc,
	blocks []docparse.Block, pageText map[int]int, vlm *aiclient.Client, pdfMode string) (map[string]model.ID, error) {

	fileIDs := map[string]model.ID{} // sha256(image bytes) → files.id
	imgIdx := 0
	for i := range blocks {
		b := &blocks[i]
		if b.Type != docparse.BlockImage || len(b.Image) == 0 {
			continue
		}
		imgIdx++
		sum := sha256.Sum256(b.Image)
		key := hex.EncodeToString(sum[:])

		// 1. 图片原件落库（内容寻址去重；同名规则：文档名_p页_序.ext）
		name := fmt.Sprintf("%s_img%02d%s", strings.TrimSuffix(doc.Name, extOf(doc.Name)), imgIdx, extOf(b.ImageExt))
		up, err := h.Files.SaveBytes(ctx, doc.OrgID, doc.CreatedBy, name, b.ImageMime, model.FilePurposeKbImg, b.Image)
		if err != nil {
			return nil, err
		}
		fileIDs[key] = up.File.ID

		// 2. VLM 描述（auto：低文本页的图才 OCR；vlm：全部；fast：占位）
		needOCR := true
		switch pdfMode {
		case "fast":
			needOCR = false
		case "auto", "":
			if pt, ok := pageText[b.Page]; ok && pt >= vlmTextThreshold {
				needOCR = false // 页面文本丰富，图多为插图，不强制 OCR
			}
		}
		if vlm == nil || !needOCR {
			b.Content = "[图片]（未启用 OCR 转写；检索时可通过文件原件查看）"
			continue
		}
		desc, err := describeImage(ctx, vlm, b.Image, b.ImageMime)
		if err != nil {
			logger.From(ctx).Warn("vlm ocr failed", "docId", doc.ID, "img", imgIdx, "err", err)
			b.Content = "[图片]（OCR 转写失败：" + truncateStr(err.Error(), 120) + "）"
			continue
		}
		b.Content = desc
	}
	return fileIDs, nil
}

// persistChunks 切片落库 + 分批向量化
func (h *DocParseHandler) persistChunks(ctx context.Context, taskID model.ID, doc *model.KbDoc, kb *model.Kb,
	chunks []docparse.Chunk, imgFileIDs map[string]model.ID, rules docparse.Rules, stats docparse.DocStats) error {

	if len(chunks) == 0 {
		return fmt.Errorf("文档没有可入库的内容")
	}
	// 1. 建 kb_chunks 行（拿到雪花 ID 供向量点用）
	rows := make([]model.KbChunk, 0, len(chunks))
	for i, c := range chunks {
		row := model.KbChunk{
			OrgID:      doc.OrgID,
			KbID:       doc.KbID,
			DocID:      doc.ID,
			Seq:        i + 1,
			ChunkType:  c.Type,
			Content:    c.Content,
			PageNo:     c.Page,
			TokenCount: docparse.TokenEstimate(c.Content),
		}
		if c.Image != nil {
			sum := sha256.Sum256(c.Image)
			if id, ok := imgFileIDs[hex.EncodeToString(sum[:])]; ok {
				row.ImageFileID = &id
			}
		}
		rows = append(rows, row)
	}
	if err := h.Chunks.BatchCreate(ctx, rows); err != nil {
		return fmt.Errorf("切片入库失败: %w", err)
	}

	// 2. embedding 客户端
	embedClient, err := h.embedClient(ctx, kb)
	if err != nil {
		return err
	}

	// 3. 分批向量化 upsert（32/批）
	const batch = 32
	orgKey, kbKey, docKey := i64s(doc.OrgID), i64s(doc.KbID), i64s(doc.ID)
	collection := kbCollection(doc.KbID)
	for start := 0; start < len(rows); start += batch {
		end := start + batch
		if end > len(rows) {
			end = len(rows)
		}
		texts := make([]string, 0, end-start)
		for _, r := range rows[start:end] {
			texts = append(texts, chunkEmbedText(r))
		}
		vecs, err := embedClient.Embed(ctx, texts)
		if err != nil {
			return fmt.Errorf("向量化失败: %w", err)
		}
		points := make([]vector.Point, 0, end-start)
		for j, r := range rows[start:end] {
			if len(vecs[j]) == 0 {
				continue
			}
			points = append(points, vector.Point{
				ID:      i64s(r.ID),
				Vector:  vecs[j],
				Content: r.Content,
				Metadata: map[string]any{
					"orgId": orgKey, "kbId": kbKey, "docId": docKey, "chunkId": i64s(r.ID),
				},
			})
		}
		if len(points) == 0 {
			continue
		}
		if err := h.Vector.EnsureCollection(ctx, collection, len(vecs[0])); err != nil {
			return fmt.Errorf("向量集合初始化失败: %w", err)
		}
		if err := h.Vector.Upsert(ctx, collection, points); err != nil {
			return fmt.Errorf("向量写入失败: %w", err)
		}
		progress := 60 + (end*35)/len(rows)
		_ = h.Tasks.UpdateProgress(ctx, taskID, progress)
	}
	return nil
}

// chunkEmbedText 送入 embedding 的文本（图片切片带类型标注，提升检索命中率）
func chunkEmbedText(r model.KbChunk) string {
	switch r.ChunkType {
	case "image":
		return "[图片内容] " + r.Content
	case "table":
		return "[表格] " + r.Content
	default:
		return r.Content
	}
}

// embedClient 构造 embedding 客户端（kb 配置优先，回退默认）
func (h *DocParseHandler) embedClient(ctx context.Context, kb *model.Kb) (*aiclient.Client, error) {
	var p *model.ModelProvider
	var err error
	cfg := parseKbJSON(kb.Config)
	if cfg.EmbeddingModelID != "" {
		id, e := strconv.ParseInt(cfg.EmbeddingModelID, 10, 64)
		if e == nil {
			p, err = h.Providers.GetByID(ctx, id, kb.OrgID)
		}
	}
	if p == nil {
		p, err = h.Providers.GetDefault(ctx, kb.OrgID, model.ModelTypeEmbedding)
	}
	if err != nil || p == nil {
		return nil, errs.BadRequest("未配置向量（embedding）模型，请先在模型配置中添加")
	}
	return h.Models.BuildClient(ctx, p)
}

func (h *DocParseHandler) vlmClient(ctx context.Context, orgID model.ID, pdfMode string) *aiclient.Client {
	if pdfMode == "fast" {
		return nil
	}
	p, err := h.Providers.GetDefault(ctx, orgID, model.ModelTypeVLM)
	if err != nil {
		return nil
	}
	c, err := h.Models.BuildClient(ctx, p)
	if err != nil {
		return nil
	}
	return c
}

func (h *DocParseHandler) chatClient(ctx context.Context, orgID model.ID) *aiclient.Client {
	p, err := h.Providers.GetDefault(ctx, orgID, model.ModelTypeChat)
	if err != nil {
		return nil
	}
	c, err := h.Models.BuildClient(ctx, p)
	if err != nil {
		return nil
	}
	return c
}

// describeImage VLM 转写单张图片
func describeImage(ctx context.Context, client *aiclient.Client, data []byte, mime string) (string, error) {
	dataURL := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
	ctx2, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return client.Chat(ctx2, []aiclient.Message{aiclient.ImageMessage("user", vlmPrompt, dataURL)}, 0.1)
}

// pageTextLens 每页文本字符数（图片 OCR 决策用）
func pageTextLens(blocks []docparse.Block) map[int]int {
	m := map[int]int{}
	for _, b := range blocks {
		if b.Type == docparse.BlockText {
			m[b.Page] += len([]rune(b.Content))
		}
	}
	return m
}

func readSource(ctx context.Context, files *service.FileService, fileID *model.ID) ([]byte, error) {
	if files == nil || fileID == nil {
		return nil, errs.BadRequest("文档缺少源文件")
	}
	f, err := files.Get(ctx, *fileID)
	if err != nil {
		return nil, err
	}
	rc, err := files.Open(ctx, f)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != f.Size && f.Size > 0 {
		logger.From(ctx).Warn("file size mismatch", "want", f.Size, "got", len(data))
	}
	return data, nil
}

// ----- 小工具 -----

// kbConfigLite kb.config 的轻量解析（worker 侧用；与 service.KbConfig 字段一致）
type kbConfigLite struct {
	EmbeddingModelID string `json:"embeddingModelId"`
	PdfMode          string `json:"pdfMode"`
	Chunk            struct {
		Mode         string `json:"mode"`
		Method       string `json:"method"`
		TargetTokens int    `json:"targetTokens"`
		Overlap      int    `json:"overlap"`
	} `json:"chunk"`
}

func parseKbJSON(raw model.JSONB) kbConfigLite {
	var cfg kbConfigLite
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &cfg)
	}
	if cfg.PdfMode == "" {
		cfg.PdfMode = "auto"
	}
	if cfg.Chunk.Mode == "" {
		cfg.Chunk.Mode = "auto"
	}
	if cfg.Chunk.Method == "" {
		cfg.Chunk.Method = "paragraph"
	}
	if cfg.Chunk.TargetTokens <= 0 {
		cfg.Chunk.TargetTokens = 512
	}
	return cfg
}

func kbCollection(kbID model.ID) string { return "kb:" + i64s(kbID) }

func i64s(id model.ID) string { return strconv.FormatInt(id, 10) }

func extOf(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return strings.ToLower(name[i:])
	}
	return ".png"
}

func truncateStr(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func totalTokens(chunks []docparse.Chunk) int {
	n := 0
	for _, c := range chunks {
		n += docparse.TokenEstimate(c.Content)
	}
	return n
}

func mustMetaJSON(rules docparse.Rules, stats docparse.DocStats, cfg kbConfigLite) model.JSONB {
	b, _ := json.Marshal(map[string]any{
		"rules": rules,
		"stats": stats,
		"models": map[string]string{
			"embedding": cfg.EmbeddingModelID,
		},
	})
	return model.JSONB(b)
}
