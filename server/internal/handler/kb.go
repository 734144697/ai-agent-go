package handler

import (
	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/resp"
	"ai-agent-go/server/internal/service"
)

// ---------- 知识库 ----------

func (h *Handler) ListKbs(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	list, err := h.Kb.List(c.Request.Context(), userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	type item struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Config      string `json:"config"`
		Status      string `json:"status"`
		OwnerID     string `json:"ownerId"`
		UpdatedAt   int64  `json:"updatedAt"`
	}
	out := make([]item, 0, len(list))
	for _, k := range list {
		out = append(out, item{
			ID: idStr(k.ID), Name: k.Name, Description: k.Description,
			Config: string(k.Config), Status: k.Status, OwnerID: idStr(k.OwnerUserID),
			UpdatedAt: k.UpdatedAt.UnixMilli(),
		})
	}
	resp.OK(c, out)
}

func (h *Handler) CreateKb(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var req service.KbReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("知识库名称不能为空"))
		return
	}
	kb, err := h.Kb.Create(c.Request.Context(), userID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"id": idStr(kb.ID), "name": kb.Name})
}

func (h *Handler) UpdateKb(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("知识库 ID 缺失"))
		return
	}
	var req service.KbReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	if _, err := h.Kb.Update(c.Request.Context(), userID, id.ID, req); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

func (h *Handler) DeleteKb(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("知识库 ID 缺失"))
		return
	}
	if err := h.Kb.Delete(c.Request.Context(), userID, id.ID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// ---------- 文档 ----------

func (h *Handler) ListKbDocs(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("知识库 ID 缺失"))
		return
	}
	docs, err := h.Kb.ListDocs(c.Request.Context(), userID, id.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, kbDocItems(docs))
}

// GetPersonalKb 个人知识库（个人空间"个人知识"tab）：懒创建 + 文档列表。
// 上传/删除/重解析由前端拿 kbId 走既有 /kbs/:id/docs 系列接口。
func (h *Handler) GetPersonalKb(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	kb, err := h.Kb.EnsurePersonal(c.Request.Context(), userID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	docs, err := h.Kb.ListDocs(c.Request.Context(), userID, kb.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"kbId": idStr(kb.ID), "docs": kbDocItems(docs)})
}

// kbDocItems 文档列表的对外序列化（ListKbDocs 与 GetPersonalKb 共用）
func kbDocItems(docs []model.KbDoc) []gin.H {
	out := make([]gin.H, 0, len(docs))
	for _, d := range docs {
		out = append(out, gin.H{
			"id":         idStr(d.ID),
			"name":       d.Name,
			"source":     d.Source,
			"fileId":     idPtrStr(d.FileID),
			"fileSize":   d.FileSize,
			"tokenCount": d.TokenCount,
			"chunkCount": d.ChunkCount,
			"status":     d.Status,
			"error":      d.Error,
			"updatedAt":  d.UpdatedAt.UnixMilli(),
		})
	}
	return out
}

// UploadKbDoc 上传文档（入口自动入库：存文件 → 建 doc → 自动入队解析）
func (h *Handler) UploadKbDoc(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("知识库 ID 缺失"))
		return
	}
	fh, err := c.FormFile("file")
	if err != nil {
		resp.Handle(c, errs.BadRequest("缺少文件"))
		return
	}
	src, err := fh.Open()
	if err != nil {
		resp.Handle(c, errs.BadRequest("读取文件失败"))
		return
	}
	defer src.Close()
	res, err := h.Kb.AddDocFromUpload(c.Request.Context(), userID, id.ID, fh.Filename, fh.Size, fh.Header.Get("Content-Type"), src)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"docId": idStr(res.Doc.ID), "taskId": res.TaskID, "name": res.Doc.Name})
}

type addTextDocReq struct {
	Name    string `json:"name"`
	Content string `json:"content" binding:"required"`
}

// AddKbTextDoc 粘贴文本知识
func (h *Handler) AddKbTextDoc(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("知识库 ID 缺失"))
		return
	}
	var req addTextDocReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("内容不能为空"))
		return
	}
	res, err := h.Kb.AddDocFromText(c.Request.Context(), userID, id.ID, req.Name, req.Content)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, gin.H{"docId": idStr(res.Doc.ID), "taskId": res.TaskID, "name": res.Doc.Name})
}

// GetKbDoc 文档详情 + 切片
func (h *Handler) GetKbDoc(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("知识库 ID 缺失"))
		return
	}
	docID, err := parseIDParam(c, "docId")
	if err != nil {
		resp.Handle(c, errs.BadRequest("文档 ID 缺失"))
		return
	}
	doc, chunks, err := h.Kb.DocDetail(c.Request.Context(), userID, id.ID, docID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	type chunkItem struct {
		ID          string  `json:"id"`
		Seq         int     `json:"seq"`
		ChunkType   string  `json:"chunkType"`
		Content     string  `json:"content"`
		Page        int     `json:"page"`
		ImageFileID *string `json:"imageFileId,omitempty"`
		TokenCount  int     `json:"tokenCount"`
	}
	out := make([]chunkItem, 0, len(chunks))
	for _, ch := range chunks {
		out = append(out, chunkItem{
			ID: idStr(ch.ID), Seq: ch.Seq, ChunkType: ch.ChunkType, Content: ch.Content,
			Page: ch.PageNo, ImageFileID: idPtrStr(ch.ImageFileID), TokenCount: ch.TokenCount,
		})
	}
	resp.OK(c, gin.H{
		"doc": gin.H{
			"id": idStr(doc.ID), "name": doc.Name, "source": doc.Source, "fileId": idPtrStr(doc.FileID),
			"fileSize": doc.FileSize, "tokenCount": doc.TokenCount, "chunkCount": doc.ChunkCount,
			"status": doc.Status, "error": doc.Error, "parseMeta": string(doc.ParseMeta),
		},
		"chunks": out,
	})
}

func (h *Handler) DeleteKbDoc(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("知识库 ID 缺失"))
		return
	}
	docID, err := parseIDParam(c, "docId")
	if err != nil {
		resp.Handle(c, errs.BadRequest("文档 ID 缺失"))
		return
	}
	if err := h.Kb.DeleteDoc(c.Request.Context(), userID, id.ID, docID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

func (h *Handler) ReparseKbDoc(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("知识库 ID 缺失"))
		return
	}
	docID, err := parseIDParam(c, "docId")
	if err != nil {
		resp.Handle(c, errs.BadRequest("文档 ID 缺失"))
		return
	}
	if err := h.Kb.Reparse(c.Request.Context(), userID, id.ID, docID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// RetrieveKb 检索测试（命中含图片原件引用）
func (h *Handler) RetrieveKb(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("知识库 ID 缺失"))
		return
	}
	var req service.RetrieveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("查询内容不能为空"))
		return
	}
	hits, err := h.Kb.Retrieve(c.Request.Context(), userID, id.ID, req)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, hits)
}
