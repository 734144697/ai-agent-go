import request from '@/utils/request'

/**
 * 会话/聊天相关接口（与后端约定）：
 *   GET  /api/v1/conversations?projectId=  -> [{ id, title, projectId, pinned, ... }]
 *        projectId 缺省=全部；"0"=仅快速会话
 *   POST /api/v1/conversations            { title, projectId, agentId } -> { id, title }
 *   GET  /api/v1/conversations/:id/messages -> [{ id, role, content, toolCalls, files, createdAt }]
 *   DELETE /api/v1/conversations/:id
 *
 * 流式对话走 POST /v1/chat/stream（SSE），见 utils/sse.js
 * 事件协议：start/thinking/delta/tool_start/tool_end/command/file/done/cancelled/error
 */

export function listConversations(projectId) {
  const params = projectId !== undefined ? { projectId } : {}
  return request.get('/v1/conversations', { params })
}

export function createConversation(data) {
  return request.post('/v1/conversations', data)
}

export function deleteConversation(id) {
  return request.delete(`/v1/conversations/${id}`)
}

export function getMessages(conversationId) {
  return request.get(`/v1/conversations/${conversationId}/messages`)
}

/** 停止生成：取消 worker 执行（已流出的部分结果落库，任务置 cancelled） */
export function cancelChat(taskId) {
  return request.post('/v1/chat/cancel', { taskId })
}

/** 查询会话进行中的任务（刷新/切回页面时判断是否需要附着恢复）→ { taskId, status } | null */
export function getActiveTask(conversationId) {
  return request.get(`/v1/conversations/${conversationId}/active-task`)
}

/** 上传聊天附件（purpose=chat；multipart 字段 file）→ { id, name, size } */
export function uploadChatFile(file) {
  const form = new FormData()
  form.append('file', file)
  form.append('purpose', 'chat')
  return request.post('/v1/files', form, {
    headers: { 'Content-Type': 'multipart/form-data' },
    timeout: 120000,
  })
}

/** 切换会话的智能体（下一轮消息生效；agentId 为空串=切回默认助手） */
export function switchConversationAgent(conversationId, agentId) {
  return request.put(`/v1/conversations/${conversationId}/agent`, { agentId: agentId || '' })
}
