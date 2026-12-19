package softdoc

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

/*
 * scan.go：源代码扫描——软著材料的事实基础。
 *
 * 输入是内存文件集（service 从沙箱下载 zip 解压，或按扩展名过滤下载目录），
 * 输出 CodeScan：参与源程序文档的代码文件（入口优先）、语言分布、
 * 目录树摘要、manifest 清单（README/package.json 等，供 LLM 理解软件用途）。
 *
 * 安全：压缩包按条目清洗路径（ZipSlip——拒绝绝对路径与 ../ 上跳）；
 * 单文件/总数/总字节三重上限；代码文件只按文本读，绝不执行。
 */

// 扫描上限
const (
	scanMaxFiles = 8000      // 压缩包条目上限
	scanMaxBytes = 128 << 20 // 解压总字节上限
	scanMaxFile  = 2 << 20   // 单文件上限（超过的按跳过处理）
	treeMaxLines = 160
	manifestClip = 4000
)

// ScannedFile 内存中的一个文件
type ScannedFile struct {
	Path string
	Data []byte
}

// skipDirParts 目录黑名单（第三方/生成物/IDE）
var skipDirParts = map[string]bool{
	"node_modules": true, ".git": true, "dist": true, "build": true, "vendor": true,
	"target": true, "__pycache__": true, ".venv": true, "venv": true, ".idea": true,
	".vscode": true, "coverage": true, "out": true, "bin": true, "obj": true,
	"Pods": true, ".next": true, ".nuxt": true, ".pytest_cache": true, ".mvn": true,
	"gradle": true, ".gradle": true, ".terraform": true, "bower_components": true,
}

// codeExts 源程序文档收录的代码扩展名（→ 展示名）
var codeExts = map[string]string{
	".go": "Go", ".py": "Python", ".js": "JavaScript", ".ts": "TypeScript",
	".jsx": "JavaScript (JSX)", ".tsx": "TypeScript (TSX)", ".java": "Java",
	".c": "C", ".h": "C", ".cpp": "C++", ".cc": "C++", ".hpp": "C++",
	".cs": "C#", ".php": "PHP", ".rb": "Ruby", ".rs": "Rust", ".swift": "Swift",
	".kt": "Kotlin", ".scala": "Scala", ".vue": "Vue", ".sql": "SQL", ".sh": "Shell",
	".html": "HTML", ".htm": "HTML", ".css": "CSS", ".scss": "SCSS", ".less": "Less",
	".dart": "Dart", ".m": "Objective-C", ".mm": "Objective-C",
}

// manifestNames 清单文件（软件用途分析的素材）
var manifestNames = map[string]bool{
	"readme.md": true, "readme": true, "readme.txt": true, "readme.rst": true,
	"package.json": true, "pom.xml": true, "go.mod": true, "requirements.txt": true,
	"pyproject.toml": true, "cargo.toml": true, "composer.json": true,
	"dockerfile": true, "docker-compose.yml": true, "docker-compose.yaml": true,
	"setup.py": true, "makefile": true, "gemfile": true,
}

// ShouldDownload 沙箱目录模式下的下载过滤（代码/清单文件才下载，跳过黑名单目录）。
// service 层按此过滤后构造 ScannedFile 输入 ScanFiles。
func ShouldDownload(p string) bool {
	if skipPath(p) {
		return false
	}
	ext := strings.ToLower(filepath.Ext(p))
	if _, ok := codeExts[ext]; ok {
		return true
	}
	return manifestNames[strings.ToLower(path.Base(p))]
}

// ExtractArchive 解压 zip/tar.gz 字节 → 内存文件集（路径清洗 + 三重上限）
func ExtractArchive(name string, data []byte) ([]ScannedFile, error) {
	switch {
	case strings.HasSuffix(strings.ToLower(name), ".zip"):
		return extractZip(data)
	case strings.HasSuffix(strings.ToLower(name), ".tar.gz"),
		strings.HasSuffix(strings.ToLower(name), ".tgz"):
		return extractTarGz(data)
	default:
		return nil, fmt.Errorf("softdoc: 不支持的压缩包格式（支持 .zip / .tar.gz）: %s", name)
	}
}

func extractZip(data []byte) ([]ScannedFile, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("zip 包损坏: %w", err)
	}
	var out []ScannedFile
	var total int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		clean, ok := safeRelPath(f.Name)
		if !ok {
			continue // ZipSlip/异常路径：丢弃该条目
		}
		if len(out) >= scanMaxFiles {
			return out, nil
		}
		if int64(f.UncompressedSize64) > scanMaxFile {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		buf, err := io.ReadAll(io.LimitReader(rc, scanMaxFile+1))
		_ = rc.Close()
		if err != nil || len(buf) > scanMaxFile {
			continue
		}
		total += int64(len(buf))
		if total > scanMaxBytes {
			return out, nil
		}
		out = append(out, ScannedFile{Path: clean, Data: buf})
	}
	return out, nil
}

func extractTarGz(data []byte) ([]ScannedFile, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("tar.gz 包损坏: %w", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	var out []ScannedFile
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean, ok := safeRelPath(hdr.Name)
		if !ok {
			continue
		}
		if len(out) >= scanMaxFiles || hdr.Size > scanMaxFile {
			continue
		}
		buf, err := io.ReadAll(io.LimitReader(tr, scanMaxFile+1))
		if err != nil || len(buf) > scanMaxFile {
			continue
		}
		total += int64(len(buf))
		if total > scanMaxBytes {
			return out, nil
		}
		out = append(out, ScannedFile{Path: clean, Data: buf})
	}
	return out, nil
}

// safeRelPath 清洗归档内路径：拒绝绝对路径与上跳，返回 posix 相对路径
func safeRelPath(p string) (string, bool) {
	p = strings.ReplaceAll(p, "\\", "/")
	if p == "" || strings.HasPrefix(p, "/") {
		return "", false
	}
	if strings.Contains(p, ":") && !strings.Contains(p, "/") { // windows 盘符
		return "", false
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	if skipPath(clean) {
		return "", false
	}
	return clean, true
}

// skipPath 目录黑名单命中
func skipPath(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if skipDirParts[seg] {
			return true
		}
		if strings.HasPrefix(seg, ".") && len(seg) > 1 && !strings.HasPrefix(seg, "...") {
			// 通用隐藏目录（.github/.husky 等一并跳过，除常见必要项外无损失）
			switch seg {
			case ".github", ".husky", ".circleci":
				return true
			}
		}
	}
	return false
}

// ScanFiles 扫描文件集 → 代码画像
func ScanFiles(root string, files []ScannedFile) *CodeScan {
	scan := &CodeScan{Root: root, Languages: map[string]int{}}
	var codeFiles []CodeFile
	treeSet := map[string]bool{}

	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f.Path))
		base := strings.ToLower(path.Base(f.Path))

		// manifest 收集
		if manifestNames[base] {
			if len(scan.Manifests) < 12 {
				scan.Manifests = append(scan.Manifests, Manifest{
					Path:    f.Path,
					Content: clipRunesStr(decodeText(f.Data), manifestClip),
				})
			}
		}

		// 代码文件
		if _, isCode := codeExts[ext]; !isCode {
			continue
		}
		if isMinified(f.Path, f.Data) {
			continue
		}
		lines := countLines(f.Data)
		if lines == 0 {
			continue
		}
		cf := CodeFile{Path: f.Path, Lines: lines, Ext: ext, Size: int64(len(f.Data))}
		codeFiles = append(codeFiles, cf)
		scan.Languages[ext] += lines
		scan.TotalLines += lines
		if isMainFile(f.Path) {
			scan.MainFiles = append(scan.MainFiles, f.Path)
		}

		// 目录树摘要（顶层 + 二级）
		if segs := strings.Split(strings.TrimPrefix(strings.TrimPrefix(f.Path, root), "/"), "/"); len(segs) > 0 {
			l1 := segs[0]
			if l1 != "" && !treeSet[l1] {
				treeSet[l1] = true
				scan.Tree = append(scan.Tree, l1)
			}
			if len(segs) > 1 && len(segs[0]) > 0 {
				l2 := segs[0] + "/" + segs[1]
				if !treeSet[l2] {
					treeSet[l2] = true
					scan.Tree = append(scan.Tree, "  "+l2)
				}
			}
		}
	}

	sort.Slice(scan.Tree, func(i, j int) bool { return scan.Tree[i] < scan.Tree[j] })
	if len(scan.Tree) > treeMaxLines {
		scan.Tree = scan.Tree[:treeMaxLines]
	}

	// 源程序文档排序：入口优先 → 路径浅 → 行数多
	sort.SliceStable(codeFiles, func(i, j int) bool {
		mi, mj := isMainFile(codeFiles[i].Path), isMainFile(codeFiles[j].Path)
		if mi != mj {
			return mi
		}
		di, dj := strings.Count(codeFiles[i].Path, "/"), strings.Count(codeFiles[j].Path, "/")
		if di != dj {
			return di < dj
		}
		return codeFiles[i].Lines > codeFiles[j].Lines
	})
	scan.Files = codeFiles
	return scan
}

// isMainFile 入口文件启发式
func isMainFile(p string) bool {
	base := strings.ToLower(path.Base(p))
	for _, pref := range []string{"main.", "app.", "index.", "server.", "manage.", "wsgi.", "application."} {
		if strings.HasPrefix(base, pref) {
			return true
		}
	}
	return strings.Contains(p, "/cmd/") || strings.Contains(p, "src/main/")
}

// isMinified 生成物/压缩文件识别：文件名 .min. 或平均行长 > 200
func isMinified(p string, data []byte) bool {
	if strings.Contains(strings.ToLower(path.Base(p)), ".min.") {
		return true
	}
	lines := countLines(data)
	return lines > 20 && len(data)/lines > 200
}

// countLines 行数（末行无换行也计数）
func countLines(data []byte) int {
	n := 0
	for _, b := range data {
		if b == '\n' {
			n++
		}
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n
}

// decodeText 尽量按 UTF-8 读（坏字节替换，保证不 panic）
func decodeText(data []byte) string {
	return strings.ToValidUTF8(string(data), "�")
}

func clipRunesStr(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}
