package docparse

import (
	"fmt"
	"path/filepath"
	"strings"
)

/*
 * parser：按扩展名分发解析器。统一入口 Parse。
 * 支持格式：pdf / docx / pptx / xlsx / txt / md / csv / png / jpg / jpeg / webp。
 * 纯文本与图片走轻量路径，Office 文档走 OOXML，PDF 走文本层+内嵌图双通道。
 */

// Parse 解析文档为块序列。
// fileName 用于识别类型；data 为完整文件字节（上传时已落对象存储，此处从存储读出）。
func Parse(fileName string, data []byte) ([]Block, error) {
	ext := strings.ToLower(filepath.Ext(fileName))
	switch ext {
	case ".pdf":
		return parsePDF(data)
	case ".docx":
		return parseDocx(data)
	case ".pptx":
		return parsePptx(data)
	case ".xlsx":
		return parseXlsx(data)
	case ".txt":
		return parsePlain(data, "text")
	case ".md":
		return parsePlain(data, "markdown")
	case ".csv":
		return parseCSV(data)
	case ".png", ".jpg", ".jpeg", ".webp":
		return parseSingleImage(data, ext)
	default:
		return nil, fmt.Errorf("不支持的文件类型: %s", ext)
	}
}

// parsePlain 纯文本/markdown：整篇一个文本块（切片交给 chunker）
func parsePlain(data []byte, kind string) ([]Block, error) {
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	if strings.TrimSpace(content) == "" {
		return nil, fmt.Errorf("文件内容为空")
	}
	return []Block{{Type: BlockText, Content: content}}, nil
}

// ParsePlainText 粘贴文本知识的解析入口（source=text 的文档走这里）
func ParsePlainText(content string) ([]Block, error) {
	return parsePlain([]byte(content), "text")
}

// parseSingleImage 单图文档：一个图片块（VLM 描述在流水线阶段回填）
func parseSingleImage(data []byte, ext string) ([]Block, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("图片内容为空")
	}
	return []Block{{
		Type:      BlockImage,
		Image:     data,
		ImageMime: imageMimeByExt(ext),
		ImageExt:  ext,
	}}, nil
}

// parseCSV CSV：按行窗口切成多个表格块（每个块带表头行，解决"一页放不下"）
func parseCSV(data []byte) ([]Block, error) {
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	lines := strings.Split(strings.TrimSpace(content), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
		return nil, fmt.Errorf("CSV 内容为空")
	}
	var rows [][]string
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		rows = append(rows, splitCSVLine(line))
	}
	return rowsToTableBlocks(rows, csvRowsPerBlock), nil
}

// csvRowsPerBlock CSV 表格块行窗口（每块重复表头）
const csvRowsPerBlock = 120

// splitCSVLine 简单 CSV 行切分（支持双引号包裹与转义）
func splitCSVLine(line string) []string {
	var cells []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '"':
			if inQuote && i+1 < len(line) && line[i+1] == '"' {
				cur.WriteByte('"')
				i++
			} else {
				inQuote = !inQuote
			}
		case c == ',' && !inQuote:
			cells = append(cells, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	cells = append(cells, cur.String())
	return cells
}

// rowsToTableBlocks 行列表 → 固定行窗口的表格块序列（每块带表头）
func rowsToTableBlocks(rows [][]string, per int) []Block {
	if len(rows) == 0 {
		return nil
	}
	header := rows[0]
	var blocks []Block
	for start := 0; start < len(rows); start += per {
		end := start + per
		if end > len(rows) {
			end = len(rows)
		}
		chunk := append([][]string{header}, rows[start:end]...)
		blocks = append(blocks, Block{Type: BlockTable, Content: RenderMarkdownTable(chunk)})
		if end >= len(rows) {
			break
		}
	}
	return blocks
}
