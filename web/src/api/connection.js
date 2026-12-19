import request from '@/utils/request'

/**
 * 系统连接接口（外部系统登录入口：网址 + 账号密码）：
 *   GET/POST /api/v1/system-connections       列表/创建
 *   PUT/DELETE /api/v1/system-connections/:id  编辑（密码留空=保留）/删除
 */

export function listSystemConnections() {
  return request.get('/v1/system-connections')
}
export function createSystemConnection(data) {
  return request.post('/v1/system-connections', data)
}
export function updateSystemConnection(id, data) {
  return request.put(`/v1/system-connections/${id}`, data)
}
export function deleteSystemConnection(id) {
  return request.delete(`/v1/system-connections/${id}`)
}
