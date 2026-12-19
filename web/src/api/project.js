import request from '@/utils/request'

/**
 * 项目接口（Codex 式：项目 → 会话）：
 *   GET/POST /api/v1/projects    PUT/DELETE /api/v1/projects/:id
 * 会话接口扩展：GET /conversations?projectId=（缺省=全部；0=仅快速会话）
 *               POST /conversations { title, projectId, agentId }
 */

export function listProjects() {
  return request.get('/v1/projects')
}
export function createProject(data) {
  return request.post('/v1/projects', data)
}
export function updateProject(id, data) {
  return request.put(`/v1/projects/${id}`, data)
}
export function deleteProject(id) {
  return request.delete(`/v1/projects/${id}`)
}
