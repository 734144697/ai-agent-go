import request from '@/utils/request'

/**
 * 部门/角色/用户管理接口（组织管理，需 org admin 或对应功能权限）：
 *   GET    /api/v1/departments                     -> 部门树
 *   POST   /api/v1/departments                     { parentId, name, sortOrder, leaderUserId }
 *   PUT    /api/v1/departments/:id
 *   DELETE /api/v1/departments/:id                 （空部门才可删）
 *   GET/POST /api/v1/roles                         PUT/DELETE /api/v1/roles/:id
 *   GET/POST /api/v1/users   GET /users/options    PUT /users/:id | :id/status | :id/password
 */

export function getDeptTree() {
  return request.get('/v1/departments')
}
export function createDept(data) {
  return request.post('/v1/departments', data)
}
export function updateDept(id, data) {
  return request.put(`/v1/departments/${id}`, data)
}
export function deleteDept(id) {
  return request.delete(`/v1/departments/${id}`)
}

export function listRoles() {
  return request.get('/v1/roles')
}
export function createRole(data) {
  return request.post('/v1/roles', data)
}
export function updateRole(id, data) {
  return request.put(`/v1/roles/${id}`, data)
}
export function deleteRole(id) {
  return request.delete(`/v1/roles/${id}`)
}

export function listUsers(params) {
  return request.get('/v1/users', { params })
}
export function userOptions() {
  return request.get('/v1/users/options')
}
export function getUser(id) {
  return request.get(`/v1/users/${id}`)
}
export function createUser(data) {
  return request.post('/v1/users', data)
}
export function updateUser(id, data) {
  return request.put(`/v1/users/${id}`, data)
}
export function setUserStatus(id, status) {
  return request.put(`/v1/users/${id}/status`, { status })
}
export function resetUserPassword(id, password) {
  return request.put(`/v1/users/${id}/password`, { password })
}
