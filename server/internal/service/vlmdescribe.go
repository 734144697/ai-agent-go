package service

import (
	"context"
	"encoding/base64"
	"io"
	"strings"
	"sync"

	"ai-agent-go/server/internal/aiclient"
	"ai-agent-go/server/internal/model"
	"ai-agent-go/server/internal/repository"
)

/*
 * vlmdescribe.go：VLM 图片描述的共用实现（标书附件图片 / 软著界面截图）。
 * 无 vlm 供应商时返回空描述（调用方用文件名兜底），永不阻断主流程。
 */

// ImageDescInput 待描述图片
type ImageDescInput struct {
	Data []byte
	Mime string // 可空（按扩展名推断）
	Ext  string // 可空
}

// vlmDescribeImages 批量 VLM 描述（并发 workers；单图超限/失败 → 该项空串）
func vlmDescribeImages(ctx context.Context, orgID model.ID, providers repository.ModelProviderRepository, models *ModelProviderService, imgs []ImageDescInput, prompt string, maxBytes int, workers int) []string {
	descs := make([]string, len(imgs))
	if len(imgs) == 0 || prompt == "" {
		return descs
	}
	p, err := providers.GetDefault(ctx, orgID, model.ModelTypeVLM)
	if err != nil || p == nil {
		return descs
	}
	client, err := models.BuildClient(ctx, p)
	if err != nil {
		return descs
	}
	if workers <= 0 {
		workers = 3
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, workers)
	for i, img := range imgs {
		if len(img.Data) == 0 || (maxBytes > 0 && len(img.Data) > maxBytes) {
			continue
		}
		wg.Add(1)
		go func(i int, img ImageDescInput) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			mime := img.Mime
			if mime == "" {
				mime = mimeOfExtService(img.Ext)
			}
			dataURL := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(img.Data)
			out, err := client.Chat(ctx, []aiclient.Message{aiclient.ImageMessage("user", prompt, dataURL)}, 0.1)
			if err != nil {
				return
			}
			descs[i] = clipStr(out, 200)
		}(i, img)
	}
	wg.Wait()
	return descs
}

func clipStr(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

func mimeOfExtService(ext string) string {
	switch strings.ToLower(strings.TrimPrefix(ext, ".")) {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	case "bmp":
		return "image/bmp"
	}
	return "image/png"
}

// extOfMimeService MIME → 扩展名
func extOfMimeService(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png":
		return "png"
	case "image/jpeg", "image/jpg":
		return "jpeg"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	case "image/bmp":
		return "bmp"
	}
	return "png"
}

// readAllLimited 限量读取（io.ReadAll + 上限）
func readAllLimited(r io.Reader, limit int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, limit))
}
