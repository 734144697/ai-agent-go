import request from '@/utils/request'

/**
 * 定时任务接口：
 *   GET/POST /api/v1/scheduled-tasks          列表/创建
 *   POST /api/v1/scheduled-tasks/preview      cron 预览（中文描述+未来3次）
 *   PUT/DELETE /api/v1/scheduled-tasks/:id    编辑/删除
 *   POST /api/v1/scheduled-tasks/:id/status   启停 { status: active|paused }
 *   POST /api/v1/scheduled-tasks/:id/run      立即试运行
 *   GET /api/v1/scheduled-runs                全部执行记录（分页，可按任务过滤）
 *   GET /api/v1/scheduled-runs/:id            记录详情（含本轮会话消息与产物）
 */

export function listScheduledTasks() {
  return request.get('/v1/scheduled-tasks')
}
export function createScheduledTask(data) {
  return request.post('/v1/scheduled-tasks', data)
}
export function previewScheduledCron(cronExpr, timezone) {
  return request.post('/v1/scheduled-tasks/preview', { cronExpr, timezone })
}
export function updateScheduledTask(id, data) {
  return request.put(`/v1/scheduled-tasks/${id}`, data)
}
export function deleteScheduledTask(id) {
  return request.delete(`/v1/scheduled-tasks/${id}`)
}
export function setScheduledTaskStatus(id, status) {
  return request.post(`/v1/scheduled-tasks/${id}/status`, { status })
}
export function runScheduledTaskNow(id) {
  return request.post(`/v1/scheduled-tasks/${id}/run`)
}
export function listScheduledRuns(params) {
  return request.get('/v1/scheduled-runs', { params })
}
export function getScheduledRun(id) {
  return request.get(`/v1/scheduled-runs/${id}`)
}
