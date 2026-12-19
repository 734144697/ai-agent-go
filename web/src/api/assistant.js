import request from '@/utils/request'

/**
 * 助理接口（跨网页与微信等外部 IM 的常驻助手）：
 *   GET  /v1/assistant/profile       { agentId, wechat: {status, wxId, error} }
 *   GET  /v1/assistant/conversation  { id, agentId }（懒建固定会话）
 *   POST /v1/assistant/reset         清空助理上下文
 *   POST /v1/assistant/wechat/connect    发起扫码（worker 写二维码）
 *   GET  /v1/assistant/wechat/status     { status, qrData, wxId, error }（轮询）
 *   DELETE /v1/assistant/wechat          断开微信
 *   GET/PUT /v1/org/assistant-defaults   企业默认绑定（org admin，模型配置权限组）
 *
 * 助理能力（技能/MCP/模型/压缩）复用 agent 接口：agentId 由 profile 提供，
 * GET /v1/agents/:id 详情 + PUT /v1/agents/:id + /v1/agents/:id/bindings 保存。
 */

export function getAssistantProfile() {
  return request.get('/v1/assistant/profile')
}

export function getAssistantConversation() {
  return request.get('/v1/assistant/conversation')
}

export function resetAssistant() {
  return request.post('/v1/assistant/reset')
}

export function connectAssistantWeChat() {
  return request.post('/v1/assistant/wechat/connect')
}

export function assistantWeChatStatus() {
  return request.get('/v1/assistant/wechat/status')
}

export function disconnectAssistantWeChat() {
  return request.delete('/v1/assistant/wechat')
}

export function getAssistantDefaults() {
  return request.get('/v1/org/assistant-defaults')
}

export function setAssistantDefaults(data) {
  return request.put('/v1/org/assistant-defaults', data)
}
