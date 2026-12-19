import request from '@/utils/request'

/**
 * 个人空间接口（与后端约定）：
 *   个人记忆：GET /v1/memories → {enabled, content}；PUT /v1/memories {content}；
 *             PUT /v1/memories/enabled {enabled}
 *   个人知识：GET /v1/kbs/personal → {kbId, docs:[...]}（懒建个人库）
 *             上传/删除/重解析复用 api/kb.js 的 /v1/kbs/:kbId/docs 系列
 *   文件夹：  GET /v1/files?page&size&purpose（purpose: chat/artifact/other，缺省全部）
 *             PUT /v1/files/:id {name}；DELETE /v1/files/:id（软删）
 */

// ---------- 个人记忆 ----------

export function getMemory() {
  return request.get('/v1/memories')
}

export function saveMemory(content) {
  return request.put('/v1/memories', { content })
}

export function setMemoryEnabled(enabled) {
  return request.put('/v1/memories/enabled', { enabled })
}

// ---------- 个人知识 ----------

export function getPersonalKb() {
  return request.get('/v1/kbs/personal')
}

// ---------- 文件夹 ----------

export function listFiles(params) {
  return request.get('/v1/files', { params })
}

export function renameFile(id, name) {
  return request.put(`/v1/files/${id}`, { name })
}

export function deleteFile(id) {
  return request.delete(`/v1/files/${id}`)
}

/** 上传文件到个人空间（purpose=other，出现在"全部/上传"里） */
export function uploadSpaceFile(file, onProgress) {
  const form = new FormData()
  form.append('file', file)
  form.append('purpose', 'other')
  return request.post('/v1/files', form, {
    headers: { 'Content-Type': 'multipart/form-data' },
    timeout: 0,
    onUploadProgress: onProgress,
  })
}
