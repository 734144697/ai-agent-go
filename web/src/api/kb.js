import request from '@/utils/request'

/**
 * 知识库接口（与后端约定）：
 *   GET/POST /api/v1/kbs            PUT/DELETE /api/v1/kbs/:id
 *   GET  /api/v1/kbs/:id/docs                       文档列表
 *   POST /api/v1/kbs/:id/docs                       multipart 上传（入口自动入库）
 *   POST /api/v1/kbs/:id/docs/text                  { name, content } 文本知识
 *   GET/DELETE /api/v1/kbs/:id/docs/:docId          详情(含切片)/删除
 *   POST /api/v1/kbs/:id/docs/:docId/reparse        重解析
 *   POST /api/v1/kbs/:id/retrieve                   { query, topK } 检索测试
 * 检索结果里 imageFileId 指向图片原件，展示 URL 用 utils/files.js 的 fileUrl() 拼 token。
 */

export function listKbs() {
  return request.get('/v1/kbs')
}
export function createKb(data) {
  return request.post('/v1/kbs', data)
}
export function updateKb(id, data) {
  return request.put(`/v1/kbs/${id}`, data)
}
export function deleteKb(id) {
  return request.delete(`/v1/kbs/${id}`)
}

export function listKbDocs(kbId) {
  return request.get(`/v1/kbs/${kbId}/docs`)
}
export function uploadKbDoc(kbId, file, onProgress) {
  const form = new FormData()
  form.append('file', file)
  return request.post(`/v1/kbs/${kbId}/docs`, form, {
    timeout: 0, // 大文件上传不限时（进度条感知）
    onUploadProgress: onProgress,
  })
}
export function addKbTextDoc(kbId, data) {
  return request.post(`/v1/kbs/${kbId}/docs/text`, data)
}
export function getKbDoc(kbId, docId) {
  return request.get(`/v1/kbs/${kbId}/docs/${docId}`)
}
export function deleteKbDoc(kbId, docId) {
  return request.delete(`/v1/kbs/${kbId}/docs/${docId}`)
}
export function reparseKbDoc(kbId, docId) {
  return request.post(`/v1/kbs/${kbId}/docs/${docId}/reparse`)
}
export function retrieveKb(kbId, data) {
  return request.post(`/v1/kbs/${kbId}/retrieve`, data)
}
