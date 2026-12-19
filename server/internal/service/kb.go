package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ai-agent-go/server/internal/aiclient"
	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/logger"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/queue"
	"ai-agent-go/server/internal/repository"
	"ai-agent-go/server/internal/vector"
)

/*
 * 知识库服务：容器 CRUD、文档上传（入口自动入库）、检索编排。
 *
 * 入库流水线（上传即触发，无需手动）：
 *   存文件(files) → 建 kb_doc(pending) → 建 task(doc_parse) → 入队 docparse
 *   worker：解析 → 图片落库+VLM OCR → AI 定切片规则 → 切片(kb_chunks) → 向量化(pgvector)
 *
 * 检索：query 向量化 → pgvector ANN（collection kb:{kbID}，metadata 过滤租户）
 *   → 可选 rerank 重排 → 回表 kb_chunks 拼装（图片切片带原件 file_id）。
 *
 * 删除编排：kb/doc 软删时同步删向量与切片，清理 agent 挂载与授权行。
 */

type KbService struct {
	Kbs       repository.KbRepository
	Docs      repository.KbDocRepository
	Chunks    repository.KbChunkRepository
	Files     repository.FileRepository
	Providers repository.ModelProviderRepository
	Tasks     repository.TaskRepository
	Agents    repository.AgentRepository
	Grants    repository.GrantRepository
	Tx        repository.TxRunner
	Queue     *queue.Client
	Vector    vector.VectorStore
	FilesSvc  *FileService
	Models    *ModelProviderService
	Access    *AccessService
	Audit     *AuditService
	MaxUpload int64
}

// ---------- 配置 ----------

// KbChunkRules 切片规则（mode=auto 时由 AI 在解析时确定并写回 parse_meta）
type KbChunkRules struct {
	Mode         string `json:"mode"`                   // auto（AI 确定） | manual（手动）
	Method       string `json:"method,omitempty"`       // manual 时的切法：heading | paragraph | fixed
	TargetTokens int    `json:"targetTokens,omitempty"` // manual：目标 token 数
	Overlap      int    `json:"overlap,omitempty"`      // manual：重叠 token 数
}

// KbRetrieveConfig 检索参数
type KbRetrieveConfig struct {
	TopK           int     `json:"topK"`
	Rerank         bool    `json:"rerank"`
	ScoreThreshold float64 `json:"scoreThreshold"` // 余弦相似度下限（0=不过滤）
}

// KbConfig 知识库配置（kbs.config jsonb 的结构；ID 一律字符串防 JS 精度丢失）
type KbConfig struct {
	EmbeddingModelID string           `json:"embeddingModelId"`
	RerankModelID    string           `json:"rerankModelId,omitempty"`
	PdfMode          string           `json:"pdfMode,omitempty"` // auto | fast | vlm
	Chunk            KbChunkRules     `json:"chunk"`
	Retrieve         KbRetrieveConfig `json:"retrieve"`
}

// DefaultKbConfig 新建知识库的默认配置
func DefaultKbConfig() KbConfig {
	return KbConfig{
		PdfMode: "auto",
		Chunk:   KbChunkRules{Mode: "auto"},
		Retrieve: KbRetrieveConfig{
			TopK:           5,
			Rerank:         true,
			ScoreThreshold: 0.15,
		},
	}
}

func parseKbConfig(raw model.JSONB) KbConfig {
	cfg := DefaultKbConfig()
	if raw == "" {
		return cfg
	}
	_ = json.Unmarshal([]byte(raw), &cfg) // 格式损坏时回默认值
	cfg.normalize()
	return cfg
}

func (c *KbConfig) normalize() {
	if c.PdfMode != "fast" && c.PdfMode != "vlm" {
		c.PdfMode = "auto"
	}
	if c.Chunk.Mode != "manual" && c.Chunk.Mode != "auto" {
		c.Chunk.Mode = "auto"
	}
	switch c.Chunk.Method {
	case "heading", "paragraph", "fixed":
	default:
		c.Chunk.Method = "paragraph"
	}
	if c.Retrieve.TopK <= 0 || c.Retrieve.TopK > 50 {
		c.Retrieve.TopK = 5
	}
	if c.Retrieve.ScoreThreshold < 0 || c.Retrieve.ScoreThreshold > 0.95 {
		c.Retrieve.ScoreThreshold = 0.15
	}
}

// kbCollection 向量 collection 名：每 KB 一个（支持不同 KB 用不同维度 embedding 模型）
func kbCollection(kbID model.ID) string { return "kb:" + strconv.FormatInt(kbID, 10) }

// ---------- CRUD ----------

type KbReq struct {
	Name        string    `json:"name" binding:"required"`
	Description string    `json:"description"`
	Config      *KbConfig `json:"config"`
}

func (s *KbService) List(ctx context.Context, userID model.ID) ([]model.Kb, error) {
	orgID, deptChain, isAdmin, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.Kbs.ListAccessible(ctx, orgID, userID, deptChain, isAdmin)
}

func (s *KbService) Get(ctx context.Context, userID, kbID model.ID) (*model.Kb, error) {
	kb, err := s.mustKb(ctx, userID, kbID)
	if err != nil {
		return nil, err
	}
	if err := s.requireRole(ctx, kb, userID, RankViewer); err != nil {
		return nil, err
	}
	return kb, nil
}

func (s *KbService) Create(ctx context.Context, userID model.ID, req KbReq) (*model.Kb, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	cfg := DefaultKbConfig()
	if req.Config != nil {
		cfg = *req.Config
		cfg.normalize()
	}
	if err := s.validateEmbeddingModel(ctx, orgID, cfg); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(cfg)
	kb := &model.Kb{
		OrgID:       orgID,
		OwnerUserID: userID,
		Name:        req.Name,
		Description: req.Description,
		Config:      model.JSONB(b),
		Status:      "active",
	}
	if err := s.Kbs.Create(ctx, kb); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "kb.create", "kb", kb.ID, kb.Name, nil)
	return kb, nil
}

// Update 更新基础信息与配置。已有文档时禁止更换 embedding 模型（维度会冲突，需重建）。
func (s *KbService) Update(ctx context.Context, userID, kbID model.ID, req KbReq) (*model.Kb, error) {
	kb, err := s.mustKb(ctx, userID, kbID)
	if err != nil {
		return nil, err
	}
	if err := s.requireRole(ctx, kb, userID, RankEditor); err != nil {
		return nil, err
	}
	orgID := kb.OrgID
	newCfg := parseKbConfig(kb.Config)
	if req.Config != nil {
		newCfg = *req.Config
		newCfg.normalize()
	}
	if err := s.validateEmbeddingModel(ctx, orgID, newCfg); err != nil {
		return nil, err
	}
	oldCfg := parseKbConfig(kb.Config)
	if oldCfg.EmbeddingModelID != newCfg.EmbeddingModelID {
		if n, err := s.Kbs.CountDocs(ctx, kb.ID); err != nil {
			return nil, err
		} else if n > 0 {
			return nil, errs.BadRequest("知识库已有文档，更换向量模型需先清空文档（不同维度会导致检索失效）")
		}
	}
	kb.Name = req.Name
	kb.Description = req.Description
	b, _ := json.Marshal(newCfg)
	kb.Config = model.JSONB(b)
	if err := s.Kbs.Update(ctx, kb); err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, orgID, "kb.update", "kb", kb.ID, kb.Name, nil)
	return kb, nil
}

// Delete 软删 + 级联清理（向量/切片/挂载/授权）
func (s *KbService) Delete(ctx context.Context, userID, kbID model.ID) error {
	kb, err := s.mustKb(ctx, userID, kbID)
	if err != nil {
		return err
	}
	if err := s.requireRole(ctx, kb, userID, rankOwner); err != nil {
		return err
	}
	cleanupCtx := context.WithoutCancel(ctx) // 删除编排不因请求中断而半途而废
	err = s.Tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.Chunks.DeleteByKb(ctx, kb.ID); err != nil {
			return err
		}
		if err := s.Kbs.Delete(ctx, kb.ID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	// 向量与关系清理（幂等，尽力而为）
	_ = s.Vector.DeleteByFilter(cleanupCtx, kbCollection(kb.ID), map[string]string{"kbId": strconv.FormatInt(kb.ID, 10)})
	_ = s.Agents.DeleteKbBindings(cleanupCtx, kb.ID)
	s.Audit.Record(ctx, kb.OrgID, "kb.delete", "kb", kb.ID, kb.Name, nil)
	return nil
}

// ---------- 文档（入口自动入库） ----------

// 允许上传的扩展名（复杂文档 + 纯文本 + 图片）
var kbAllowedExt = map[string]string{
	".pdf": "application/pdf", ".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".txt":  "text/plain", ".md": "text/markdown", ".csv": "text/csv",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp",
}

type addDocResult struct {
	Doc    *model.KbDoc `json:"doc"`
	TaskID string       `json:"taskId"`
}

// AddDocFromUpload 上传文档：存文件 → 建 doc(pending) → 入队 doc_parse（入口自动入库）
func (s *KbService) AddDocFromUpload(ctx context.Context, userID, kbID model.ID, fileName string, fileSize int64, contentType string, r io.Reader) (*addDocResult, error) {
	kb, err := s.mustKb(ctx, userID, kbID)
	if err != nil {
		return nil, err
	}
	if err := s.requireRole(ctx, kb, userID, RankEditor); err != nil {
		return nil, err
	}
	ext := strings.ToLower(filepath.Ext(fileName))
	mime, ok := kbAllowedExt[ext]
	if !ok {
		return nil, errs.BadRequest("不支持的文件类型：" + ext + "（支持 pdf/docx/pptx/xlsx/txt/md/csv/png/jpg/webp）")
	}
	if contentType == "" || contentType == "application/octet-stream" {
		contentType = mime
	}
	if fileSize > s.MaxUpload {
		return nil, errs.BadRequest(fmt.Sprintf("文件超过大小上限（%dMB）", s.MaxUpload/(1<<20)))
	}

	up, err := s.FilesSvc.Save(ctx, kb.OrgID, userID, fileName, contentType, model.FilePurposeKb, fileSize, r)
	if err != nil {
		return nil, err
	}
	// 图片直接作为文档（内容=整图，走 VLM 描述）
	doc := &model.KbDoc{
		OrgID:     kb.OrgID,
		KbID:      kb.ID,
		Name:      up.File.Name,
		Source:    model.DocSourceUpload,
		FileID:    &up.File.ID,
		Sha256:    up.Sha,
		FileSize:  up.File.Size,
		Status:    model.DocPending,
		CreatedBy: userID,
	}
	res, err := s.createDocAndEnqueue(ctx, kb, doc, userID)
	if err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, kb.OrgID, "kb.doc.add", "kb_doc", doc.ID, doc.Name, map[string]string{"kb": kb.Name})
	return res, nil
}

// AddDocFromText 粘贴文本知识（source=text，原文存 content）
func (s *KbService) AddDocFromText(ctx context.Context, userID, kbID model.ID, name, content string) (*addDocResult, error) {
	kb, err := s.mustKb(ctx, userID, kbID)
	if err != nil {
		return nil, err
	}
	if err := s.requireRole(ctx, kb, userID, RankEditor); err != nil {
		return nil, err
	}
	if strings.TrimSpace(content) == "" {
		return nil, errs.BadRequest("内容不能为空")
	}
	if name == "" {
		name = firstLineTitle(content)
	}
	doc := &model.KbDoc{
		OrgID:     kb.OrgID,
		KbID:      kb.ID,
		Name:      truncate(name, 200),
		Source:    model.DocSourceText,
		Content:   content,
		FileSize:  int64(len(content)),
		Status:    model.DocPending,
		CreatedBy: userID,
	}
	res, err := s.createDocAndEnqueue(ctx, kb, doc, userID)
	if err != nil {
		return nil, err
	}
	s.Audit.Record(ctx, kb.OrgID, "kb.doc.add_text", "kb_doc", doc.ID, doc.Name, nil)
	return res, nil
}

// createDocAndEnqueue 建文档记录 + 任务记录 + 入队（doc/task 同事务，入队失败任务置 failed）
func (s *KbService) createDocAndEnqueue(ctx context.Context, kb *model.Kb, doc *model.KbDoc, userID model.ID) (*addDocResult, error) {
	task := &model.Task{
		OrgID:  kb.OrgID,
		UserID: userID,
		Type:   model.TaskTypeDocParse,
		Status: model.TaskQueued,
	}
	err := s.Tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.Docs.Create(ctx, doc); err != nil {
			return err
		}
		task.Payload = mustJSON(map[string]any{"docId": strconv.FormatInt(doc.ID, 10)})
		return s.Tasks.Create(ctx, task)
	})
	if err != nil {
		return nil, err
	}
	payload := queue.DocParsePayload{TaskID: task.ID, DocID: doc.ID, RequestID: requestIDFrom(ctx)}
	if err := s.Queue.EnqueueDocParse(ctx, payload); err != nil {
		s.Tasks.UpdateStatus(ctx, task.ID, model.TaskFailed, "入队失败: "+err.Error())
		return nil, errs.Internal("任务入队失败，请稍后重试")
	}
	return &addDocResult{Doc: doc, TaskID: strconv.FormatInt(task.ID, 10)}, nil
}

// ListDocs 文档列表（轮询状态用）
func (s *KbService) ListDocs(ctx context.Context, userID, kbID model.ID) ([]model.KbDoc, error) {
	kb, err := s.mustKb(ctx, userID, kbID)
	if err != nil {
		return nil, err
	}
	if err := s.requireRole(ctx, kb, userID, RankViewer); err != nil {
		return nil, err
	}
	return s.Docs.ListByKb(ctx, kb.ID)
}

// DocDetail 文档详情 + 切片（图片切片含 image_file_id，前端取原件）
func (s *KbService) DocDetail(ctx context.Context, userID, kbID, docID model.ID) (*model.KbDoc, []model.KbChunk, error) {
	kb, err := s.mustKb(ctx, userID, kbID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.requireRole(ctx, kb, userID, RankViewer); err != nil {
		return nil, nil, err
	}
	doc, err := s.Docs.GetByID(ctx, docID)
	if err != nil {
		return nil, nil, err
	}
	if doc.KbID != kb.ID {
		return nil, nil, repository.ErrKbDocNotFound
	}
	chunks, err := s.Chunks.ListByDoc(ctx, doc.ID, 2000)
	if err != nil {
		return nil, nil, err
	}
	return doc, chunks, nil
}

// DeleteDoc 软删文档 + 同步删切片与向量
func (s *KbService) DeleteDoc(ctx context.Context, userID, kbID, docID model.ID) error {
	kb, err := s.mustKb(ctx, userID, kbID)
	if err != nil {
		return err
	}
	if err := s.requireRole(ctx, kb, userID, RankEditor); err != nil {
		return err
	}
	doc, err := s.Docs.GetByID(ctx, docID)
	if err != nil {
		return err
	}
	cleanupCtx := context.WithoutCancel(ctx)
	err = s.Tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.Chunks.DeleteByDoc(ctx, doc.ID); err != nil {
			return err
		}
		return s.Docs.Delete(ctx, doc.ID)
	})
	if err != nil {
		return err
	}
	_ = s.Vector.DeleteByFilter(cleanupCtx, kbCollection(kb.ID), map[string]string{"docId": strconv.FormatInt(doc.ID, 10)})
	s.Audit.Record(ctx, kb.OrgID, "kb.doc.delete", "kb_doc", doc.ID, doc.Name, nil)
	return nil
}

// Reparse 重解析：清理旧切片/向量 → 状态回 pending → 重新入队
func (s *KbService) Reparse(ctx context.Context, userID, kbID, docID model.ID) error {
	kb, err := s.mustKb(ctx, userID, kbID)
	if err != nil {
		return err
	}
	if err := s.requireRole(ctx, kb, userID, RankEditor); err != nil {
		return err
	}
	doc, err := s.Docs.GetByID(ctx, docID)
	if err != nil {
		return err
	}
	cleanupCtx := context.WithoutCancel(ctx)
	task := &model.Task{OrgID: kb.OrgID, UserID: userID, Type: model.TaskTypeDocParse, Status: model.TaskQueued}
	err = s.Tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.Chunks.DeleteByDoc(ctx, doc.ID); err != nil {
			return err
		}
		doc.Status = model.DocPending
		doc.Error = ""
		doc.TokenCount = 0
		doc.ChunkCount = 0
		doc.ParseMeta = ""
		if err := s.Docs.Update(ctx, doc); err != nil {
			return err
		}
		task.Payload = mustJSON(map[string]any{"docId": strconv.FormatInt(doc.ID, 10)})
		return s.Tasks.Create(ctx, task)
	})
	if err != nil {
		return err
	}
	_ = s.Vector.DeleteByFilter(cleanupCtx, kbCollection(kb.ID), map[string]string{"docId": strconv.FormatInt(doc.ID, 10)})
	if err := s.Queue.EnqueueDocParse(ctx, queue.DocParsePayload{TaskID: task.ID, DocID: doc.ID, RequestID: requestIDFrom(ctx)}); err != nil {
		s.Tasks.UpdateStatus(ctx, task.ID, model.TaskFailed, "入队失败: "+err.Error())
		return errs.Internal("任务入队失败，请稍后重试")
	}
	s.Audit.Record(ctx, kb.OrgID, "kb.doc.reparse", "kb_doc", doc.ID, doc.Name, nil)
	return nil
}

// ---------- 检索 ----------

// RetrieveHit 检索结果项（图片切片带原件信息，前端拼 URL 展示）
type RetrieveHit struct {
	ChunkID     string  `json:"chunkId"`
	DocID       string  `json:"docId"`
	DocName     string  `json:"docName"`
	Seq         int     `json:"seq"`
	ChunkType   string  `json:"chunkType"`
	Content     string  `json:"content"`
	Page        int     `json:"page"`
	Score       float64 `json:"score"`
	ImageFileID string  `json:"imageFileId,omitempty"`
	ImageName   string  `json:"imageName,omitempty"`
}

type RetrieveReq struct {
	Query string `json:"query" binding:"required"`
	TopK  int    `json:"topK"`
}

// Retrieve 知识库检索：向量化 → ANN → 重排 → 回表拼装（含图片原件引用）
func (s *KbService) Retrieve(ctx context.Context, userID, kbID model.ID, req RetrieveReq) ([]RetrieveHit, error) {
	kb, err := s.mustKb(ctx, userID, kbID)
	if err != nil {
		return nil, err
	}
	if err := s.requireRole(ctx, kb, userID, RankViewer); err != nil {
		return nil, err
	}
	cfg := parseKbConfig(kb.Config)
	topK := cfg.Retrieve.TopK
	if req.TopK > 0 && req.TopK <= 50 {
		topK = req.TopK
	}

	// 1. query 向量化（配置的 embedding 模型，无则该类型默认）
	embedClient, err := s.embeddingClient(ctx, kb.OrgID, cfg)
	if err != nil {
		return nil, err
	}
	embedCtx, cancel := context.WithTimeout(ctx, embedTimeout)
	defer cancel()
	vecs, err := embedClient.Embed(embedCtx, []string{req.Query})
	if err != nil {
		return nil, errs.Internal("向量化失败: " + err.Error())
	}

	// 2. ANN（预留 rerank 候选量）
	fetchN := topK
	if cfg.Retrieve.Rerank {
		fetchN = topK * 4
	}
	orgKey := strconv.FormatInt(kb.OrgID, 10)
	hits, err := s.Vector.Search(ctx, kbCollection(kb.ID), vecs[0], fetchN, map[string]string{"orgId": orgKey})
	if err != nil {
		return nil, errs.Internal("向量检索失败: " + err.Error())
	}
	if len(hits) == 0 {
		return []RetrieveHit{}, nil
	}

	// 3. 回表
	ids := make([]model.ID, 0, len(hits))
	for _, h := range hits {
		if id, err := strconv.ParseInt(h.ID, 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	chunks, err := s.Chunks.ListByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	byID := map[model.ID]model.KbChunk{}
	for _, c := range chunks {
		byID[c.ID] = c
	}
	type scored struct {
		chunk model.KbChunk
		score float64
	}
	scoredList := make([]scored, 0, len(hits))
	for _, h := range hits {
		id, err := strconv.ParseInt(h.ID, 10, 64)
		if err != nil {
			continue
		}
		c, ok := byID[id]
		if !ok {
			continue
		}
		scoredList = append(scoredList, scored{chunk: c, score: float64(h.Score)})
	}

	// 4. 重排（配置的 rerank 模型）
	if cfg.Retrieve.Rerank && len(scoredList) > 1 {
		if rerankClient, err := s.rerankClient(ctx, kb.OrgID, cfg); err == nil {
			docs := make([]string, len(scoredList))
			for i, it := range scoredList {
				docs[i] = it.chunk.Content
			}
			results, err := rerankClient.Rerank(ctx, req.Query, docs, topK)
			if err != nil {
				logger.From(ctx).Warn("rerank failed, fallback to vector order", "err", err)
			} else if len(results) > 0 {
				re := make([]scored, 0, len(results))
				for _, r := range results {
					if r.Index < 0 || r.Index >= len(scoredList) {
						continue
					}
					re = append(re, scored{chunk: scoredList[r.Index].chunk, score: r.Score})
				}
				scoredList = re
			}
		}
	}

	// 5. 阈值 + 截断 + 拼装（doc 名称批量取）
	if len(scoredList) > topK {
		scoredList = scoredList[:topK]
	}
	docNames := map[model.ID]string{}
	for _, it := range scoredList {
		if _, ok := docNames[it.chunk.DocID]; ok {
			continue
		}
		if d, err := s.Docs.GetByID(ctx, it.chunk.DocID); err == nil {
			docNames[d.ID] = d.Name
		} else {
			docNames[it.chunk.DocID] = ""
		}
	}
	out := make([]RetrieveHit, 0, len(scoredList))
	for _, it := range scoredList {
		if cfg.Retrieve.ScoreThreshold > 0 && it.score < cfg.Retrieve.ScoreThreshold {
			continue
		}
		hit := RetrieveHit{
			ChunkID:   strconv.FormatInt(it.chunk.ID, 10),
			DocID:     strconv.FormatInt(it.chunk.DocID, 10),
			DocName:   docNames[it.chunk.DocID],
			Seq:       it.chunk.Seq,
			ChunkType: it.chunk.ChunkType,
			Content:   it.chunk.Content,
			Page:      it.chunk.PageNo,
			Score:     it.score,
		}
		if it.chunk.ImageFileID != nil {
			hit.ImageFileID = strconv.FormatInt(*it.chunk.ImageFileID, 10)
			if f, err := s.Files.GetByID(ctx, *it.chunk.ImageFileID); err == nil {
				hit.ImageName = f.Name
			}
		}
		out = append(out, hit)
	}
	return out, nil
}

// ---------- 内部 ----------

const embedTimeout = 30 * time.Second

func (s *KbService) mustKb(ctx context.Context, userID, kbID model.ID) (*model.Kb, error) {
	// userID → orgID（租户隔离）→ 定向读取；跨租户 ID 直接查不到
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.Kbs.GetByID(ctx, kbID, orgID)
}

func (s *KbService) requireRole(ctx context.Context, kb *model.Kb, userID model.ID, min int) error {
	return s.Access.RequireRole(ctx, model.ResourceKb, kb.ID, kb.OrgID, kb.OwnerUserID, userID, min)
}

func (s *KbService) validateEmbeddingModel(ctx context.Context, orgID model.ID, cfg KbConfig) error {
	if cfg.EmbeddingModelID == "" {
		return nil // 允许空：检索/入库时回退默认 embedding 模型
	}
	id, err := strconv.ParseInt(cfg.EmbeddingModelID, 10, 64)
	if err != nil {
		return errs.BadRequest("向量模型 ID 非法")
	}
	p, err := s.Providers.GetByID(ctx, id, orgID)
	if err != nil {
		return errs.BadRequest("向量模型不存在")
	}
	if p.ModelType != model.ModelTypeEmbedding {
		return errs.BadRequest("所选模型不是 embedding 类型")
	}
	if p.Status != model.ProviderActive {
		return errs.BadRequest("向量模型已停用")
	}
	return nil
}

// embeddingClient 构造 embedding 客户端（配置指定优先，否则该类型默认）
func (s *KbService) embeddingClient(ctx context.Context, orgID model.ID, cfg KbConfig) (*aiclient.Client, error) {
	var p *model.ModelProvider
	var err error
	if cfg.EmbeddingModelID != "" {
		id, e := strconv.ParseInt(cfg.EmbeddingModelID, 10, 64)
		if e != nil {
			return nil, errs.BadRequest("向量模型 ID 非法")
		}
		p, err = s.Providers.GetByID(ctx, id, orgID)
	} else {
		p, err = s.Providers.GetDefault(ctx, orgID, model.ModelTypeEmbedding)
	}
	if err != nil {
		return nil, errs.BadRequest("未配置向量（embedding）模型，请先在模型配置中添加")
	}
	if p.Status != model.ProviderActive {
		return nil, errs.BadRequest("向量模型已停用")
	}
	return s.Models.BuildClient(ctx, p)
}

func (s *KbService) rerankClient(ctx context.Context, orgID model.ID, cfg KbConfig) (*aiclient.Client, error) {
	var p *model.ModelProvider
	var err error
	if cfg.RerankModelID != "" {
		id, e := strconv.ParseInt(cfg.RerankModelID, 10, 64)
		if e != nil {
			return nil, errs.BadRequest("重排模型 ID 非法")
		}
		p, err = s.Providers.GetByID(ctx, id, orgID)
	} else {
		return nil, errs.BadRequest("未配置重排模型")
	}
	if err != nil {
		return nil, errs.BadRequest("重排模型不存在")
	}
	return s.Models.BuildClient(ctx, p)
}

func firstLineTitle(s string) string {
	s = strings.TrimSpace(s)
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "# ")
		if line != "" {
			return line
		}
	}
	return "文本知识"
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func mustJSON(v any) model.JSONB {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return model.JSONB(b)
}

func requestIDFrom(ctx context.Context) string { return logger.RequestIDFrom(ctx) }

/* ---------- 个人知识库（个人空间"个人知识"tab 的后盾） ---------- */

// EnsurePersonal 取（无则懒创建）该用户的个人知识库。
// agent 检索时自动带上个人库；上传/解析/删除复用既有 /kbs/:id/docs 系列接口。
func (s *KbService) EnsurePersonal(ctx context.Context, userID model.ID) (*model.Kb, error) {
	orgID, _, _, err := s.Access.ViewerInfo(ctx, userID)
	if err != nil {
		return nil, err
	}
	kb, err := s.Kbs.GetPersonalByOwner(ctx, orgID, userID)
	if err != nil {
		return nil, err
	}
	if kb != nil {
		return kb, nil
	}
	cfg := DefaultKbConfig()
	if err := s.validateEmbeddingModel(ctx, orgID, cfg); err != nil {
		return nil, err
	}
	kb = &model.Kb{
		OrgID:       orgID,
		OwnerUserID: userID,
		Name:        "个人知识库",
		Description: "个人空间上传的私有知识，对话中 agent 会自动检索",
		Personal:    true,
		Config:      mustJSON(cfg),
		Status:      "active",
	}
	if err := s.Kbs.Create(ctx, kb); err != nil {
		// 并发懒创建撞唯一索引：重查拿已建的那份
		if existing, e := s.Kbs.GetPersonalByOwner(ctx, orgID, userID); e == nil && existing != nil {
			return existing, nil
		}
		return nil, err
	}
	return kb, nil
}

// AgentSearchHit agent 运行时检索命中（search_knowledge 工具的产出）
type AgentSearchHit struct {
	KbID    model.ID `json:"kbId,string"`
	DocName string   `json:"docName"`
	Content string   `json:"content"`
	Score   float64  `json:"score"`
	// 图片切片补充（chunk_type=image 时）：原件文件 ID，标书撰写工具据此取回图片嵌入文档；
	// 其余工具忽略这些字段即可
	ChunkType   string    `json:"chunkType,omitempty"`
	ImageFileID *model.ID `json:"imageFileId,string,omitempty"`
}

// RetrieveForAgent agent 运行时检索：个人知识库 ∪ agent 挂载的知识库，按分数合并取 topK。
// worker 内调用（无 HTTP 用户上下文）：kb 集合来自运行时信任的挂载关系与 owner 身份，
// 跳过 HTTP 层的 requireRole（挂载时已校验过授权）。
func (s *KbService) RetrieveForAgent(ctx context.Context, orgID, userID, agentID model.ID, query string, topK int) ([]AgentSearchHit, error) {
	if strings.TrimSpace(query) == "" {
		return nil, nil
	}
	if topK <= 0 || topK > 20 {
		topK = 5
	}

	// ① kb 集合：个人库 + agent 挂载库
	kbIDs := map[model.ID]bool{}
	if personal, err := s.Kbs.GetPersonalByOwner(ctx, orgID, userID); err == nil && personal != nil {
		kbIDs[personal.ID] = true
	}
	if agentID != 0 {
		if ids, err := s.Agents.ListKbIDs(ctx, agentID); err == nil {
			for _, id := range ids {
				kbIDs[id] = true
			}
		}
	}
	if len(kbIDs) == 0 {
		return nil, nil
	}

	// ② 逐库检索：embedding 模型按配置分组（同模型只向量化一次 query）
	embedCache := map[string]*aiclient.Client{}
	orgKey := strconv.FormatInt(orgID, 10)
	var merged []AgentSearchHit
	for kbID := range kbIDs {
		kb, err := s.Kbs.GetByID(ctx, kbID, orgID)
		if err != nil || kb.Status != "active" {
			continue
		}
		cfg := parseKbConfig(kb.Config)
		client, ok := embedCache[cfg.EmbeddingModelID]
		if !ok {
			client, err = s.embeddingClient(ctx, orgID, cfg)
			if err != nil {
				continue // 该库无可用向量模型：跳过（不阻断其他库）
			}
			embedCache[cfg.EmbeddingModelID] = client
		}
		embedCtx, cancel := context.WithTimeout(ctx, embedTimeout)
		vecs, err := client.Embed(embedCtx, []string{query})
		cancel()
		if err != nil || len(vecs) == 0 || len(vecs[0]) == 0 {
			continue
		}
		hits, err := s.Vector.Search(ctx, kbCollection(kb.ID), vecs[0], topK*2, map[string]string{"orgId": orgKey})
		if err != nil || len(hits) == 0 {
			continue
		}

		// 回表拿切片内容与文档名
		ids := make([]model.ID, 0, len(hits))
		for _, h := range hits {
			if id, e := strconv.ParseInt(h.ID, 10, 64); e == nil {
				ids = append(ids, id)
			}
		}
		chunks, err := s.Chunks.ListByIDs(ctx, ids)
		if err != nil {
			continue
		}
		chunkByID := map[model.ID]model.KbChunk{}
		for _, c := range chunks {
			chunkByID[c.ID] = c
		}
		docNames := map[model.ID]string{}
		for _, h := range hits {
			id, e := strconv.ParseInt(h.ID, 10, 64)
			if e != nil {
				continue
			}
			c, ok := chunkByID[id]
			if !ok {
				continue
			}
			name, ok := docNames[c.DocID]
			if !ok {
				if doc, err := s.Docs.GetByID(ctx, c.DocID); err == nil {
					name = doc.Name
				}
				docNames[c.DocID] = name
			}
			merged = append(merged, AgentSearchHit{
				KbID: kb.ID, DocName: name, Content: c.Content, Score: float64(h.Score),
				ChunkType: c.ChunkType, ImageFileID: c.ImageFileID,
			})
		}
	}

	// ③ 分数排序取 topK（跨库统一排序）
	sortAgentHits(merged)
	if len(merged) > topK {
		merged = merged[:topK]
	}
	return merged, nil
}

// sortAgentHits 按相关度降序（agent 检索命中的跨库合并排序）
func sortAgentHits(hits []AgentSearchHit) {
	for i := 1; i < len(hits); i++ {
		for j := i; j > 0 && hits[j].Score > hits[j-1].Score; j-- {
			hits[j], hits[j-1] = hits[j-1], hits[j]
		}
	}
}
