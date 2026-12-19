import request from '@/utils/request'

/**
 * 资源协作授权接口（kb/mcp/skill/agent 通用）：
 *   POST   /api/v1/grants?resourceType&resourceId  { granteeType, granteeId, role }
 *   GET    /api/v1/grants?resourceType&resourceId
 *   DELETE /api/v1/grants/:id
 */

export function listGrants(resourceType, resourceId) {
  return request.get('/v1/grants', { params: { resourceType, resourceId } })
}
export function addGrant(data) {
  return request.post('/v1/grants', data)
}
export function removeGrant(id) {
  return request.delete(`/v1/grants/${id}`)
}
