package docparse

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

/*
 * xlsx 解析：excelize 流式行遍历。
 *   - 每个工作表 → 表格块序列（行窗口切分，每块重复表头——"一页放不下"的大表）
 *   - 合并单元格：值回填到区域内每个格子（检索语义完整）
 *   - 公式单元格取缓存计算值（GetCellValue 语义）
 *   - 工作表内嵌图 → 图片块
 * Page = 工作表序号（1-based）。
 */

const (
	xlsxRowWindow    = 200 // 每个表格块的行数
	xlsxMaxCols      = 200 // 单行列数上限
	xlsxMaxCellChars = 2000
	xlsxMaxBlocks    = 400 // 块数上限（防爆内存；超大工作簿截断）
)

func parseXlsx(data []byte) ([]Block, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("xlsx 解析失败: %w", err)
	}
	defer f.Close()

	var blocks []Block
	sheets := f.GetSheetList()
	for i, sheet := range sheets {
		pageNo := i + 1
		// 合并单元格值回填表
		mergeFill := map[string]string{}
		if merges, err := f.GetMergeCells(sheet); err == nil {
			for _, mc := range merges {
				val := mc.GetCellValue()
				startCol, startRow, _ := excelize.CellNameToCoordinates(mc.GetStartAxis())
				endCol, endRow, _ := excelize.CellNameToCoordinates(mc.GetEndAxis())
				for r := startRow; r <= endRow; r++ {
					for c := startCol; c <= endCol; c++ {
						if name, err := excelize.CoordinatesToCellName(c, r); err == nil {
							mergeFill[name] = val
						}
					}
				}
			}
		}

		rows, err := f.Rows(sheet)
		if err != nil {
			continue
		}
		var grid [][]string
		var header []string
		headerRow := 0
		rowIdx := 0
		for rows.Next() {
			cols, err := rows.Columns()
			if err != nil {
				break
			}
			rowIdx++
			if len(cols) > xlsxMaxCols {
				cols = cols[:xlsxMaxCols]
			}
			// 截断超长单元格 + 应用合并单元格回填（按真实坐标）
			for j := range cols {
				if v, ok := mergeFill[cellName(j+1, rowIdx)]; ok && strings.TrimSpace(cols[j]) == "" {
					cols[j] = v
				}
				if len(cols[j]) > xlsxMaxCellChars {
					cols[j] = cols[j][:xlsxMaxCellChars] + "…"
				}
			}
			nonEmpty := 0
			for _, c := range cols {
				if strings.TrimSpace(c) != "" {
					nonEmpty++
				}
			}
			if nonEmpty == 0 {
				continue // 跳过全空行
			}
			if header == nil {
				// 首个非空行作表头（记行号，供表头名展示）；数据行数从下一行起
				header = dedupHeader(cols)
				headerRow = rowIdx
				continue
			}
			cols = alignCols(cols, len(header))
			grid = append(grid, cols)
			if len(grid) >= xlsxRowWindow {
				blocks = append(blocks, xlsxTableBlock(sheet, pageNo, headerRow, header, grid))
				grid = nil
				if len(blocks) >= xlsxMaxBlocks {
					rows.Close()
					return blocks, nil
				}
			}
		}
		rows.Close()
		if len(grid) > 0 {
			blocks = append(blocks, xlsxTableBlock(sheet, pageNo, headerRow, header, grid))
		}
		// 工作表内嵌图
		if pics, err := f.GetPictures(sheet, ""); err == nil {
			for _, p := range pics {
				if len(p.File) == 0 {
					continue
				}
				ext := "." + strings.TrimPrefix(strings.ToLower(p.Extension), ".")
				if ext == "." {
					ext = ".png"
				}
				blocks = append(blocks, Block{
					Type: BlockImage, Page: pageNo, Image: p.File,
					ImageMime: imageMimeByExt(ext), ImageExt: ext,
				})
			}
		}
	}
	if len(blocks) == 0 {
		return nil, fmt.Errorf("xlsx 未解析出内容")
	}
	return blocks, nil
}

// xlsxTableBlock 生成一个带表头的工作表表格块（标题注明起始行号）
func xlsxTableBlock(sheet string, page, headerRow int, header []string, rows [][]string) Block {
	var sb strings.Builder
	sb.WriteString("## " + sheet)
	if headerRow > 0 {
		sb.WriteString(fmt.Sprintf("（表头第%d行起）", headerRow))
	}
	sb.WriteString("\n")
	table := append([][]string{header}, rows...)
	sb.WriteString(RenderMarkdownTable(table))
	return Block{Type: BlockTable, Page: page, Content: sb.String()}
}

// dedupHeader 表头去空（补"列N"）与重名（补序号）
func dedupHeader(cols []string) []string {
	out := make([]string, len(cols))
	seen := map[string]int{}
	for j, c := range cols {
		c = strings.TrimSpace(c)
		if c == "" {
			c = "列" + strconv.Itoa(j+1)
		}
		if n, dup := seen[c]; dup {
			seen[c] = n + 1
			c = fmt.Sprintf("%s(%d)", c, n+1)
		} else {
			seen[c] = 1
		}
		out[j] = c
	}
	return out
}

// alignCols 数据行对齐到表头列数（缺补空、多截断）
func alignCols(cols []string, n int) []string {
	for j := range cols {
		if len(cols[j]) > xlsxMaxCellChars {
			cols[j] = cols[j][:xlsxMaxCellChars] + "…"
		}
	}
	if len(cols) < n {
		pad := make([]string, n-len(cols))
		return append(cols, pad...)
	}
	if len(cols) > n {
		return cols[:n]
	}
	return cols
}

func cellName(col, row int) string {
	name, _ := excelize.CoordinatesToCellName(col, row)
	return name
}
