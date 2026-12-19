import request from '@/utils/request'

/**
 * 技能接口：
 *   GET/POST /api/v1/skills    POST /api/v1/skills/upload（multipart zip）
 *   GET/PUT/DELETE /api/v1/skills/:id
 */

export function listSkills() {
  return request.get('/v1/skills')
}
export function getSkill(id) {
  return request.get(`/v1/skills/${id}`)
}
export function createSkill(data) {
  return request.post('/v1/skills', data)
}
export function updateSkill(id, data) {
  return request.put(`/v1/skills/${id}`, data)
}
export function deleteSkill(id) {
  return request.delete(`/v1/skills/${id}`)
}
export function uploadSkillZip(file) {
  const form = new FormData()
  form.append('file', file)
  return request.post('/v1/skills/upload', form, { timeout: 0 })
}
