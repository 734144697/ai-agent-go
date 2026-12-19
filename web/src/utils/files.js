import { useUserStore } from '@/stores/user'

/**
 * 文件访问工具：后端 /api/v1/files/:id/content 需要 JWT。
 * <img> 标签无法带 Authorization 头，用 query 参数 access_token 兜底（后端已支持）。
 */
export function fileUrl(fileId) {
  if (!fileId) return ''
  const token = useUserStore().token
  return `/api/v1/files/${fileId}/content?access_token=${encodeURIComponent(token)}`
}

/** 下载链接（带 token，用于 <a href>） */
export function fileDownloadUrl(fileId) {
  if (!fileId) return ''
  const token = useUserStore().token
  return `/api/v1/files/${fileId}/download?access_token=${encodeURIComponent(token)}`
}

/** 文件大小格式化（B/KB/MB/GB） */
export function formatSize(bytes) {
  if (!bytes && bytes !== 0) return ''
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / 1024 / 1024).toFixed(1)} MB`
  return `${(bytes / 1024 / 1024 / 1024).toFixed(2)} GB`
}

/** 按扩展名猜测展示用文件类型（FilesCard fileType 属性） */
export function fileTypeOf(name = '') {
  const ext = name.slice(name.lastIndexOf('.') + 1).toLowerCase()
  const map = {
    word: ['doc', 'docx', 'dot', 'dotx'],
    excel: ['xls', 'xlsx', 'csv', 'tsv', 'ods'],
    ppt: ['ppt', 'pptx'],
    pdf: ['pdf'],
    mark: ['md', 'markdown'],
    image: ['png', 'jpg', 'jpeg', 'gif', 'webp', 'svg', 'bmp', 'ico', 'heic'],
    audio: ['mp3', 'wav', 'flac', 'aac', 'ogg', 'm4a'],
    video: ['mp4', 'webm', 'mov', 'avi', 'mkv', 'm4v'],
    code: ['go', 'js', 'ts', 'py', 'java', 'c', 'cpp', 'h', 'hpp', 'rs', 'rb', 'php', 'sh', 'sql', 'json', 'yaml', 'yml', 'xml', 'html', 'css', 'vue'],
    database: ['db', 'sqlite', 'sqlite3'],
    zip: ['zip', 'rar', '7z', 'tar', 'gz', 'tgz', 'bz2', 'xz'],
  }
  for (const [type, exts] of Object.entries(map)) {
    if (exts.includes(ext)) return type
  }
  if (ext === 'txt') return 'txt'
  return 'file'
}
