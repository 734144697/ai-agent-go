import request from '@/utils/request'

/**
 * MCP 连接与工具接口：
 *   GET/POST /api/v1/mcps      GET/PUT/DELETE /api/v1/mcps/:id
 *   POST /api/v1/mcps/:id/test          测试连接
 *   POST /api/v1/mcps/:id/sync-tools    同步工具列表（整组重建）
 *   GET  /api/v1/mcps/:id/tools         工具列表
 *   PUT  /api/v1/mcps/:id/tools/:toolId { enabled }
 */

export function listMcps() {
  return request.get('/v1/mcps')
}
export function getMcp(id) {
  return request.get(`/v1/mcps/${id}`)
}
export function createMcp(data) {
  return request.post('/v1/mcps', data)
}
export function updateMcp(id, data) {
  return request.put(`/v1/mcps/${id}`, data)
}
export function deleteMcp(id) {
  return request.delete(`/v1/mcps/${id}`)
}
export function testMcp(id) {
  return request.post(`/v1/mcps/${id}/test`)
}
export function syncMcpTools(id) {
  return request.post(`/v1/mcps/${id}/sync-tools`)
}
export function listMcpTools(id) {
  return request.get(`/v1/mcps/${id}/tools`)
}
export function setMcpToolEnabled(mcpId, toolId, enabled) {
  return request.put(`/v1/mcps/${mcpId}/tools/${toolId}`, { enabled })
}
