import { ElMessage } from 'element-plus'

/**
 * 统一错误提示出口：所有需要给用户看错误的地方都走这里，
 * 短时间内的相同错误只弹一次，避免流式/循环请求把消息刷屏。
 */
let lastMessage = ''
let lastTime = 0
const DEDUP_INTERVAL = 800

export function showError(message, { silent = false } = {}) {
  const now = Date.now()
  const msg = message || '操作失败，请稍后重试'

  if (msg === lastMessage && now - lastTime < DEDUP_INTERVAL) return
  lastMessage = msg
  lastTime = now

  if (!silent) ElMessage.error(msg)
}

/**
 * 把任意抛出的东西归一化为 { code, message }，
 * 业务代码 catch 到的 err 一律先经过它再决定怎么提示。
 */
export function normalizeError(err) {
  if (!err) return { code: -1, message: '未知错误' }
  if (err.isApiError) return { code: err.code, message: err.message }
  if (err.message) return { code: -1, message: err.message }
  return { code: -1, message: String(err) }
}
