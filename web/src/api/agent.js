import request from '@/utils/request'

/**
 * 智能体（数字员工）接口：
 *   GET/POST /api/v1/agents       GET/PUT/DELETE /api/v1/agents/:id
 *   PUT /api/v1/agents/:id/status     { status: draft|published }
 *   PUT /api/v1/agents/:id/bindings   { kbIds, skillIds, mcps:[{mcpId, toolWhitelist}] }
 */

export function listAgents() {
  return request.get('/v1/agents')
}
export function getAgent(id) {
  return request.get(`/v1/agents/${id}`)
}
export function createAgent(data) {
  return request.post('/v1/agents', data)
}
export function updateAgent(id, data) {
  return request.put(`/v1/agents/${id}`, data)
}
export function deleteAgent(id) {
  return request.delete(`/v1/agents/${id}`)
}
export function setAgentStatus(id, status) {
  return request.put(`/v1/agents/${id}/status`, { status })
}
export function updateAgentBindings(id, data) {
  return request.put(`/v1/agents/${id}/bindings`, data)
}

/** 已发布智能体（聊天页 agent 选择器数据源） */
export function listPublishedAgents() {
  return request.get('/v1/agents/published')
}
