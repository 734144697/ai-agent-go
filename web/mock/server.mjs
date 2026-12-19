/**
 * 临时 Mock 服务：让前端在后端就绪前可以完整联调。
 * 启动：npm run mock（默认端口 8081，通过 MOCK_PORT 修改）
 * 实现的接口与 src/api/ 中的契约一致，后端就绪后直接停掉即可。
 */
import http from 'node:http'
import crypto from 'node:crypto'

const PORT = Number(process.env.MOCK_PORT || 8081)

const users = new Map() // token -> userInfo
const conversations = new Map() // id -> { id, title, updatedAt, messages: [] }
let convSeq = 2
conversations.set('1', {
  id: '1',
  title: '欢迎会话',
  updatedAt: Date.now(),
  messages: [
    { id: 'm1', role: 'user', content: '你好', createdAt: Date.now() },
    {
      id: 'm2',
      role: 'ai',
      content: '你好！当前是 Mock 模式，后端接入 eino 后这里就是真实的 AI 回复了。',
      createdAt: Date.now(),
    },
  ],
})

function sendJSON(res, status, body) {
  const data = JSON.stringify(body)
  res.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8' })
  res.end(data)
}

function ok(res, data = null) {
  sendJSON(res, 200, { code: 0, message: 'ok', data })
}

function readBody(req) {
  return new Promise((resolve) => {
    let raw = ''
    req.on('data', (c) => (raw += c))
    req.on('end', () => {
      try {
        resolve(JSON.parse(raw || '{}'))
      } catch {
        resolve({})
      }
    })
  })
}

function auth(req) {
  const token = (req.headers.authorization || '').replace(/^Bearer\s+/i, '')
  return users.get(token) || null
}

const server = http.createServer(async (req, res) => {
  const url = new URL(req.url, `http://localhost:${PORT}`)
  const path = url.pathname
  console.log(`${req.method} ${path}`)

  // ---------- 鉴权 ----------
  if (path === '/api/v1/auth/login' && req.method === 'POST') {
    const { username, password } = await readBody(req)
    if (!username || !password) {
      sendJSON(res, 400, { code: 400, message: '用户名或密码不能为空' })
      return
    }
    const token = `mock-token-${crypto.randomUUID()}`
    const user = { id: 1, username }
    users.set(token, user)
    ok(res, { token, user })
    return
  }

  if (path === '/api/v1/auth/logout' && req.method === 'POST') {
    const token = (req.headers.authorization || '').replace(/^Bearer\s+/i, '')
    users.delete(token)
    ok(res)
    return
  }

  if (path === '/api/v1/auth/profile' && req.method === 'GET') {
    const user = auth(req)
    if (!user) {
      sendJSON(res, 401, { code: 401, message: '未登录' })
      return
    }
    ok(res, user)
    return
  }

  // 除登录外的接口都要求 token
  const me = auth(req)
  const isChatStream = path === '/api/v1/chat/stream'
  if (!me && !isChatStream) {
    sendJSON(res, 401, { code: 401, message: '登录已过期' })
    return
  }

  // ---------- 会话 ----------
  if (path === '/api/v1/conversations' && req.method === 'GET') {
    ok(
      res,
      [...conversations.values()]
        .sort((a, b) => b.updatedAt - a.updatedAt)
        .map(({ id, title, updatedAt }) => ({ id, title, updatedAt })),
    )
    return
  }

  if (path === '/api/v1/conversations' && req.method === 'POST') {
    const { title } = await readBody(req)
    const conv = { id: String(++convSeq), title: title || '新会话', updatedAt: Date.now(), messages: [] }
    conversations.set(conv.id, conv)
    ok(res, { id: conv.id, title: conv.title })
    return
  }

  const convMatch = path.match(/^\/api\/v1\/conversations\/([^/]+)$/)
  if (convMatch && req.method === 'DELETE') {
    conversations.delete(convMatch[1])
    ok(res)
    return
  }

  const msgMatch = path.match(/^\/api\/v1\/conversations\/([^/]+)\/messages$/)
  if (msgMatch && req.method === 'GET') {
    ok(res, conversations.get(msgMatch[1])?.messages ?? [])
    return
  }

  // ---------- 流式对话（SSE） ----------
  if (isChatStream && req.method === 'POST') {
    const { conversationId, content } = await readBody(req)
    const conv = conversations.get(String(conversationId))
    if (conv) {
      conv.messages.push({ id: crypto.randomUUID(), role: 'user', content, createdAt: Date.now() })
    }

    res.writeHead(200, {
      'Content-Type': 'text/event-stream',
      'Cache-Control': 'no-cache',
      Connection: 'keep-alive',
    })

    const send = (obj) => res.write(`data: ${JSON.stringify(obj)}\n\n`)
    const reply =
      `收到你的消息：「${content}」。\n\n` +
      `当前处于 **Mock 模式**：登录、会话管理、SSE 流式输出都是真的，` +
      `只有回复内容是假的。\n\n等 eino 后端就绪后，把这段替换为真实的 agent 输出即可，前端无需改动。`

    // 先发一个 thinking 事件（脚手架暂不展示，仅演示协议）
    send({ event: 'thinking', content: '思考中...' })

    // 按小段推送，模拟打字机效果
    const CHUNK = 6
    let i = 0
    const timer = setInterval(() => {
      if (i >= reply.length) {
        clearInterval(timer)
        send({ event: 'done', conversationId: conversationId })
        if (conv) {
          conv.messages.push({
            id: crypto.randomUUID(),
            role: 'ai',
            content: reply,
            createdAt: Date.now(),
          })
          conv.updatedAt = Date.now()
        }
        res.end()
        return
      }
      send({ event: 'delta', content: reply.slice(i, i + CHUNK) })
      i += CHUNK
    }, 60)

    req.on('close', () => clearInterval(timer))
    return
  }

  sendJSON(res, 404, { code: 404, message: `Mock 未实现: ${req.method} ${path}` })
})

server.listen(PORT, () => {
  console.log(`Mock API ready → http://localhost:${PORT}（任意用户名密码均可登录）`)
})
