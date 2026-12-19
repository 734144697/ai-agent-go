import axios from 'axios'
import { ElMessage } from 'element-plus'
import { showError } from './error'
import { useUserStore } from '@/stores/user'

/**
 * 统一 HTTP 请求封装
 *
 * 与后端约定的响应结构：
 *   成功: { code: 0, message: "ok", data: ... }
 *   失败: { code: 非0, message: "错误描述" }
 *   未登录/过期: HTTP 401
 *
 * 所有拦截器抛出的错误都带有 isApiError 标记，业务方 catch 后
 * 只需要处理自己的逻辑，提示已经由这里统一弹出。
 */

// 白名单：这些请求出错时不弹全局提示（比如登录接口自己处理）
const SILENT_URLS = ['/auth/login']

const service = axios.create({
  baseURL: import.meta.env.VITE_API_BASE_URL || '/api',
  timeout: 30000,
})

// ---- 请求拦截器：统一注入 token ----
service.interceptors.request.use((config) => {
  const userStore = useUserStore()
  if (userStore.token) {
    config.headers.Authorization = `Bearer ${userStore.token}`
  }
  return config
})

// ---- 响应拦截器：统一错误处理 + 数据解包 ----
service.interceptors.response.use(
  (response) => {
    const { code, message, data } = response.data ?? {}

    // 兼容非标准结构（如直接返回文件流）
    if (code === undefined) return response.data

    if (code === 0) return data

    // 业务错误
    const err = new Error(message || '请求失败')
    err.isApiError = true
    err.code = code
    err.handled = SILENT_URLS.some((u) => response.config.url?.includes(u))
    if (!err.handled) showError(err.message)
    return Promise.reject(err)
  },
  (error) => {
    // HTTP 层错误
    const status = error.response?.status
    const err = new Error(error.message || '网络异常')
    err.isApiError = true
    err.code = status ?? -1
    // 静默名单里的接口（如登录）由页面自行展示错误
    err.handled = SILENT_URLS.some((u) => error.config?.url?.includes(u))

    if (status === 401) {
      handleUnauthorized()
    } else if (!err.handled) {
      err.handled = true
      showError(
        error.response?.data?.message ||
          {
            400: '请求参数错误',
            403: '没有权限执行该操作',
            404: '请求的资源不存在',
            500: '服务器开小差了，请稍后重试',
            502: '服务暂不可用，请稍后重试',
            503: '服务暂不可用，请稍后重试',
            504: '请求超时，请稍后重试',
          }[status] ||
          '网络异常，请检查网络连接',
      )
    }
    return Promise.reject(err)
  },
)

/**
 * 401 统一处理：清凭证、跳登录页（带上原地址，登录后回跳）。
 * 放在独立函数并延迟 import 路由，避免 request <-> router 循环依赖。
 */
function handleUnauthorized() {
  const userStore = useUserStore()
  userStore.clearAuth()

  import('@/router').then(({ default: router }) => {
    const current = router.currentRoute.value
    if (current.path !== '/login') {
      ElMessage.error('登录已过期，请重新登录')
      router.push({ path: '/login', query: { redirect: current.fullPath } })
    }
  })
}

export default service
