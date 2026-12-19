import request from '@/utils/request'

/**
 * 鉴权相关接口（与后端约定）：
 *   POST /api/v1/auth/login     { username, password } -> { token, user }
 *   POST /api/v1/auth/logout    无入参
 *   GET  /api/v1/auth/profile   -> user
 */

export function login(data) {
  return request.post('/v1/auth/login', data)
}

export function logout() {
  return request.post('/v1/auth/logout')
}

export function getProfile() {
  return request.get('/v1/auth/profile')
}
