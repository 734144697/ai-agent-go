import request from '@/utils/request'

/**
 * 模型配置接口（chat/vlm/embedding/rerank 四类）：
 *   GET/POST /api/v1/model-providers    PUT/DELETE /:id
 *   POST /api/v1/model-providers/:id/test       连通性测试
 *   PUT  /api/v1/model-providers/:id/default    { isDefault }
 */

export function listModelProviders() {
  return request.get('/v1/model-providers')
}
export function createModelProvider(data) {
  return request.post('/v1/model-providers', data)
}
export function updateModelProvider(id, data) {
  return request.put(`/v1/model-providers/${id}`, data)
}
export function deleteModelProvider(id) {
  return request.delete(`/v1/model-providers/${id}`)
}
export function testModelProvider(id) {
  return request.post(`/v1/model-providers/${id}/test`, {}, { timeout: 60000 })
}
export function setDefaultModelProvider(id, isDefault) {
  return request.put(`/v1/model-providers/${id}/default`, { isDefault })
}
