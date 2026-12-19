import { showError } from './error'
import { useUserStore } from '@/stores/user'

/**
 * 统一 SSE 流式客户端（基于 fetch，因为原生 EventSource 无法携带
 * Authorization 请求头，也不支持 POST JSON body）。
 *
 * 与后端约定的流协议（Content-Type: text/event-stream）：
 *   data: {"event":"delta","content":"你"}        // 增量文本
 *   data: {"event":"thinking","content":"..."}    // 思考/推理过程（可选）
 *   data: {"event":"tool_call","name":"...","arguments":"..."}  // 工具调用（可选）
 *   data: {"event":"error","message":"..."}       // 流中错误
 *   data: {"event":"done","conversationId":"1"}   // 结束
 *
 * 兼容 OpenAI 风格的分隔符：data: [DONE]
 */

/** 解析一段 SSE 文本，产出事件对象数组 */
function parseSSEChunk(chunk) {
  const events = []
  for (const block of chunk.split('\n\n')) {
    const dataLines = block
      .split('\n')
      .filter((line) => line.startsWith('data:'))
      .map((line) => line.slice(5).trim())
    if (dataLines.length === 0) continue

    const payload = dataLines.join('\n')
    if (payload === '[DONE]') {
      events.push({ event: 'done' })
      continue
    }
    try {
      events.push(JSON.parse(payload))
    } catch {
      // 纯文本行按 delta 处理
      events.push({ event: 'delta', content: payload })
    }
  }
  return events
}

/**
 * 发起一次流式请求。
 *
 * @param {object} options
 * @param {string}   options.url        接口地址（自动拼 baseURL）
 * @param {string}   [options.method]   请求方法（默认 POST；GET 用于断线重连的 attach）
 * @param {object}   [options.body]     POST JSON 请求体
 * @param {number}   [options.timeout]  首字节超时（毫秒），默认 30s，0 表示不限制
 * @param {(ev:object)=>void} [options.onEvent]   每个事件的回调（含 delta/thinking/tool_call/done/error）
 * @returns {{ promise: Promise<void>, abort: ()=>void }}
 *          promise 在流正常结束或被中止时 resolve，异常时 reject（错误已统一提示）
 */
export function createSSEStream({ url, method = 'POST', body, timeout = 30000, onEvent = () => {} }) {
  const userStore = useUserStore()
  const controller = new AbortController()

  // 首字节超时：长时间连不上后端时给出明确提示
  let timeoutId = null
  if (timeout > 0) {
    timeoutId = setTimeout(() => controller.abort('timeout'), timeout)
  }

  const promise = (async () => {
    let response
    try {
      response = await fetch(`${import.meta.env.VITE_API_BASE_URL || '/api'}${url}`, {
        method,
        headers: {
          Accept: 'text/event-stream',
          ...(body ? { 'Content-Type': 'application/json' } : {}),
          ...(userStore.token ? { Authorization: `Bearer ${userStore.token}` } : {}),
        },
        body: body ? JSON.stringify(body) : undefined,
        signal: controller.signal,
      })
    } catch (err) {
      clearTimeout(timeoutId)
      if (controller.signal.aborted) return // 用户主动停止，不算错误
      showError('无法连接服务器，请检查网络')
      throw err
    }

    if (response.status === 401) {
      clearTimeout(timeoutId)
      showError('登录已过期，请重新登录')
      // 复用 request.js 的统一登出逻辑
      userStore.clearAuth()
      const { default: router } = await import('@/router')
      router.push({ path: '/login', query: { redirect: router.currentRoute.value.fullPath } })
      throw new Error('unauthorized')
    }

    if (!response.ok) {
      clearTimeout(timeoutId)
      let message = `请求失败（${response.status}）`
      try {
        const json = await response.json()
        message = json.message || message
      } catch { /* 保留默认 message */ }
      showError(message)
      throw new Error(message)
    }

    clearTimeout(timeoutId)

    // 流式读取并按行解析
    const reader = response.body.getReader()
    const decoder = new TextDecoder('utf-8')
    let buffer = ''

    try {
      for (;;) {
        const { done, value } = await reader.read()
        if (done) break
        buffer += decoder.decode(value, { stream: true })

        // 只处理完整的 "\n\n" 分隔块，残缺的留到下一轮
        const lastSep = buffer.lastIndexOf('\n\n')
        if (lastSep === -1) continue
        const ready = buffer.slice(0, lastSep)
        buffer = buffer.slice(lastSep + 2)

        for (const ev of parseSSEChunk(ready)) {
          if (ev.event === 'error') {
            showError(ev.message || '生成失败')
            throw new Error(ev.message || 'stream error')
          }
          onEvent(ev)
        }
      }
      // 流结束时残留的尾巴也处理一次
      if (buffer.trim()) {
        for (const ev of parseSSEChunk(buffer)) onEvent(ev)
      }
    } catch (err) {
      if (controller.signal.aborted) return // 主动停止
      throw err
    } finally {
      clearTimeout(timeoutId)
      try {
        reader.releaseLock()
      } catch { /* stream 已关闭 */ }
    }
  })()

  return {
    promise,
    abort: () => controller.abort(),
  }
}
