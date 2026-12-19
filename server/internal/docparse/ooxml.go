package docparse

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"path"
	"strings"
)

/*
 * ooxml：docx/pptx 共用的 OOXML（Office Open XML）zip 解析底座。
 * 两格式都是 zip + XML + 关系映射（.rels）+ media 目录，此处提供公共读取能力。
 */

// zipFile 打开的 zip 上下文
type zipFile struct {
	r *zip.Reader
}

func openZip(data []byte) (*zipFile, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	return &zipFile{r: zr}, nil
}

// read 读取指定条目（找不到返回 nil）
func (z *zipFile) read(name string) []byte {
	for _, f := range z.r.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				return nil
			}
			defer rc.Close()
			b, _ := io.ReadAll(rc)
			return b
		}
	}
	return nil
}

// list 按前缀列出条目名（排序）
func (z *zipFile) list(prefix string) []string {
	var names []string
	for _, f := range z.r.File {
		if strings.HasPrefix(f.Name, prefix) && !strings.HasSuffix(f.Name, "/") {
			names = append(names, f.Name)
		}
	}
	return names
}

// rels 解析 .rels 关系映射：rId → target（相对路径）
func parseRels(data []byte) map[string]string {
	out := map[string]string{}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if t, ok := tok.(xml.StartElement); ok && t.Name.Local == "Relationship" {
			id, target := "", ""
			for _, a := range t.Attr {
				switch a.Name.Local {
				case "Id":
					id = a.Value
				case "Target":
					target = a.Value
				}
			}
			if id != "" {
				out[id] = target
			}
		}
	}
	return out
}

// resolveRel rId → zip 内绝对路径（基于 rels 文件所在目录解析相对 target）
func resolveRel(rels map[string]string, relsDir, rid string) string {
	target, ok := rels[rid]
	if !ok || target == "" {
		return ""
	}
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(target, "/")
	}
	return path.Clean(path.Join(relsDir, target))
}

// imageMimeByExt 常见图片扩展名 → MIME
func imageMimeByExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	case ".webp":
		return "image/webp"
	case ".tiff", ".tif":
		return "image/tiff"
	case ".emf":
		return "image/emf"
	case ".wmf":
		return "image/wmf"
	default:
		return "application/octet-stream"
	}
}
