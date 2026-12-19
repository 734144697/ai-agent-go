package handler

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"ai-agent-go/server/internal/errs"
	"ai-agent-go/server/internal/middleware"
	"ai-agent-go/server/internal/resp"
	"ai-agent-go/server/internal/service"
)

/*
 * 文件接口：通用上传 + 内容读取/下载 + 个人空间（文件夹 tab）列表/重命名/删除。
 * 图片原件展示走 /files/:id/content?access_token=<jwt>（<img> 无法带 Authorization 头）。
 */

// personalFilePurposes 个人空间"文件夹"展示的用途（kb 源文件/解析图/技能包是系统内部资产，不在此列）
// uploaded = 我上传的（个人上传 + 聊天附件，用户心智里都是"我传的"）
var personalFilePurposes = map[string][]string{
	"":         {"chat", "artifact", "other"},
	"uploaded": {"chat", "other"},
	"artifact": {"artifact"},
}

// ListFiles 个人空间文件列表（?page&size&purpose：chat=聊天附件 artifact=AI产物 other=上传，缺省=全部）
func (h *Handler) ListFiles(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	purposes, ok := personalFilePurposes[strings.TrimSpace(c.Query("purpose"))]
	if !ok {
		resp.Handle(c, errs.BadRequest("非法的用途过滤"))
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	view, err := h.Files.ListByOwner(c.Request.Context(), userID, purposes, page, size)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, view)
}

type renameFileReq struct {
	Name string `json:"name" binding:"required"`
}

// RenameFile 重命名本人文件
func (h *Handler) RenameFile(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var p idParam
	if err := c.ShouldBindUri(&p); err != nil {
		resp.Handle(c, errs.BadRequest("文件 ID 缺失"))
		return
	}
	var req renameFileReq
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Handle(c, errs.BadRequest("参数不完整"))
		return
	}
	if err := h.Files.Rename(c.Request.Context(), p.ID, userID, req.Name); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// DeleteFile 软删本人文件（回收站语义）
func (h *Handler) DeleteFile(c *gin.Context) {
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	var p idParam
	if err := c.ShouldBindUri(&p); err != nil {
		resp.Handle(c, errs.BadRequest("文件 ID 缺失"))
		return
	}
	if err := h.Files.Delete(c.Request.Context(), p.ID, userID); err != nil {
		resp.Handle(c, err)
		return
	}
	resp.OK(c, nil)
}

// UploadFile 通用上传（purpose 参数限定用途；multipart 字段名 file）
func (h *Handler) UploadFile(c *gin.Context) {
	orgID, err := middleware.CurrentOrgID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	userID, err := middleware.CurrentUserID(c)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	fh, err := c.FormFile("file")
	if err != nil {
		resp.Handle(c, errs.BadRequest("缺少文件"))
		return
	}
	if fh.Size > h.Files.MaxSize {
		resp.Handle(c, errs.BadRequest(fmt.Sprintf("文件超过大小上限（%dMB）", h.Files.MaxSize/(1<<20))))
		return
	}
	purpose := c.DefaultPostForm("purpose", "other")
	src, err := fh.Open()
	if err != nil {
		resp.Handle(c, errs.BadRequest("读取文件失败"))
		return
	}
	defer src.Close()
	up, err := h.Files.Save(c.Request.Context(), orgID, userID, fh.Filename, fh.Header.Get("Content-Type"), purpose, fh.Size, src)
	if err != nil {
		resp.Handle(c, errs.BadRequest(err.Error()))
		return
	}
	resp.OK(c, gin.H{"id": idStr(up.File.ID), "name": up.File.Name, "size": up.File.Size})
}

// FileContent 文件内容（inline：图片展示/预览）
func (h *Handler) FileContent(c *gin.Context) {
	h.serveFile(c, false)
}

// FileDownload 文件下载（attachment）
func (h *Handler) FileDownload(c *gin.Context) {
	h.serveFile(c, true)
}

func (h *Handler) serveFile(c *gin.Context, download bool) {
	var id idParam
	if err := c.ShouldBindUri(&id); err != nil {
		resp.Handle(c, errs.BadRequest("文件 ID 缺失"))
		return
	}
	f, err := h.Files.Get(c.Request.Context(), id.ID)
	if err != nil {
		resp.Handle(c, err)
		return
	}
	rc, err := h.Files.Open(c.Request.Context(), f)
	if err != nil {
		resp.Handle(c, errs.NotFound("文件内容不存在"))
		return
	}
	defer rc.Close()

	mime := f.Mime
	if mime == "" || mime == "application/octet-stream" {
		mime = service.MimeByFileName(f.Name)
	}
	disposition := "inline"
	if download {
		disposition = "attachment"
	}
	c.Header("Content-Disposition", fmt.Sprintf(`%s; filename*=UTF-8''%s`, disposition, url.PathEscape(f.Name)))
	c.Header("Cache-Control", "private, max-age=86400")
	c.DataFromReader(200, f.Size, mime, rc, nil)
}
