<template>
  <div class="chat-page">
    <!-- 消息区 -->
    <div ref="scrollRef" class="chat-scroll" @scroll="onChatScroll">
      <div class="chat-column">
        <!-- 空状态：欢迎区 + 建议话题 -->
        <div v-if="messages.length === 0" class="chat-hero">
          <span class="brand-mark hero-mark">
            <el-icon :size="22"><MagicStick /></el-icon>
          </span>
          <h1 class="hero-title">有什么可以帮忙的？</h1>
          <p class="hero-sub">向 Agent 描述你的任务，或从一个话题开始</p>
          <div class="hero-chips">
            <button
              v-for="s in suggestions"
              :key="s.label"
              class="hero-chip"
              type="button"
              @click="sendMessage(s.label)"
            >
              <el-icon :size="13"><component :is="s.icon" /></el-icon>
              <span>{{ s.label }}</span>
            </button>
          </div>
        </div>

        <!-- 消息列表：用户 = 右侧灰底气泡，AI = 全宽（Codex 风格） -->
        <template v-else>
          <div
            v-for="m in messages"
            :key="m.key"
            class="msg"
            :class="m.role === 'user' ? 'msg-user' : 'msg-ai'"
          >
            <!-- 用户消息：气泡 + 附件 chips -->
            <div v-if="m.role === 'user'" class="user-part">
              <div v-if="m.files?.length" class="msg-files">
                <FilesCard
                  v-for="f in m.files"
                  :key="f.fileId"
                  :name="f.name"
                  :file-size="f.size"
                  :file-type="fileTypeOf(f.name)"
                  max-width="220px"
                  @click="openPreview(f)"
                />
              </div>
              <div v-if="m.content" class="user-bubble">{{ m.content }}</div>
            </div>

            <!-- AI 消息：思考段 + 工具步骤（Codex 式行级折叠）+ Markdown 正文 + 产物文件 -->
            <div v-else class="ai-body">
              <template v-for="seg in m.segments" :key="seg.tid || seg.id">
                <!-- 思考段：流式中灰字实时展示，段结束自动收起为"思考过程"一行 -->
                <div v-if="seg.kind === 'thinking'" class="proc-block">
                  <button class="block-head" type="button" @click="toggleSeg(seg)">
                    <span class="think-dot" :class="{ active: isThinkingActive(m, seg) }" />
                    <span class="block-label">{{ isThinkingActive(m, seg) ? '思考中…' : '思考过程' }}</span>
                    <el-icon class="block-caret" :class="{ open: seg.open }" :size="12"><ArrowRight /></el-icon>
                  </button>
                  <div class="block-collapse" :class="{ collapsed: !seg.open }">
                    <div class="block-collapse-inner">
                      <div :ref="setBodyRef(seg)" class="think-text">{{ seg.content }}</div>
                    </div>
                  </div>
                </div>

                <!-- 工具步骤：状态图标 + 摘要一行；执行中展开实时输出，完成自动收起 -->
                <div v-else class="proc-block">
                  <button class="block-head" type="button" @click="toggleSeg(seg)">
                    <span class="step-status" :class="seg.status">
                      <el-icon v-if="seg.status === 'loading'" class="spin" :size="13"><Loading /></el-icon>
                      <el-icon v-else-if="seg.status === 'error'" :size="13"><CircleCloseFilled /></el-icon>
                      <el-icon v-else :size="13"><Select /></el-icon>
                    </span>
                    <span class="block-label step-label">{{ seg.title }}</span>
                    <el-icon class="block-caret" :class="{ open: seg.open }" :size="12"><ArrowRight /></el-icon>
                  </button>
                  <div class="block-collapse" :class="{ collapsed: !seg.open }">
                    <div class="block-collapse-inner">
                      <pre v-if="prettyJSON(seg.args)" class="step-args">{{ prettyJSON(seg.args) }}</pre>
                      <pre v-if="seg.thinkContent" :ref="setBodyRef(seg)" class="step-output">{{ seg.thinkContent }}</pre>
                    </div>
                  </div>
                </div>
              </template>

              <!-- 任务清单（write_todos 专卡） -->
              <div v-if="m.todos?.length" class="todo-card">
                <div v-for="(t, i) in m.todos" :key="i" class="todo-row">
                  <span class="todo-dot" :class="t.status" />
                  <span class="todo-text" :class="{ done: t.status === 'completed' }">{{ t.content }}</span>
                </div>
              </div>

              <div v-if="m.content" class="msg-text">
                <!-- 注意：XMarkdown 的正文 prop 是 markdown（不是 content，传 content 会静默渲染为空）。
                     流式期间绑定节流后的 displayContent（120ms 批量刷新），避免每个 delta 全量重解析 markdown 造成卡顿 -->
                <XMarkdown :markdown="m.displayContent ?? m.content" />
                <span v-if="m.streaming" class="caret" />
              </div>
              <!-- 还没收到任何内容：三点加载 -->
              <div v-else-if="m.pending && !m.segments.length" class="ai-loading">
                <span class="dot" /><span class="dot" /><span class="dot" />
              </div>

              <!-- 产物文件卡片 -->
              <div v-if="m.files?.length" class="msg-files">
                <FilesCard
                  v-for="f in m.files"
                  :key="f.fileId"
                  :name="f.name"
                  :file-size="f.size"
                  :file-type="fileTypeOf(f.name)"
                  max-width="240px"
                  @click="openPreview(f)"
                />
              </div>
            </div>
          </div>
        </template>
      </div>
    </div>

    <!-- 输入区（回到底部按钮锚定在输入区上方，随输入框增高自动上移，不会重叠） -->
    <div class="chat-input-wrap">
      <transition name="fade-up">
        <button v-if="!atBottom && messages.length" class="scroll-bottom-btn" type="button" title="回到底部" @click="scrollToBottom(true)">
          <el-icon :size="15"><ArrowDown /></el-icon>
        </button>
      </transition>
      <div class="chat-input-area">
      <div class="input-card" :class="{ 'is-focused': inputFocused }">
        <!-- 待发送附件 chips -->
        <div v-if="pendingFiles.length" class="pending-files">
          <div v-for="(f, i) in pendingFiles" :key="f.uid" class="pending-chip">
            <el-icon :size="13"><Document /></el-icon>
            <span class="pending-name" :title="f.name">{{ f.name }}</span>
            <span v-if="f.uploading" class="pending-status">上传中…</span>
            <el-icon v-else-if="f.error" class="pending-error"><CircleCloseFilled /></el-icon>
            <el-icon v-else class="pending-ok"><CircleCheckFilled /></el-icon>
            <el-icon class="pending-remove" @click="removePending(i)"><Close /></el-icon>
          </div>
        </div>

        <el-input
          v-model="inputText"
          type="textarea"
          :autosize="{ minRows: 1, maxRows: 10 }"
          resize="none"
          placeholder="向 Agent 发送消息…"
          @keydown="handleKeydown"
          @focus="inputFocused = true"
          @blur="inputFocused = false"
          @paste="handlePaste"
        />
        <div class="input-bar">
          <div class="input-left">
            <!-- 助理模式：固定标识 + 微信等通道共用此会话；普通模式：数字员工选择器 -->
            <template v-if="isAssistant">
              <span class="assistant-tag">
                <el-icon :size="12"><Service /></el-icon>
                <span>助理</span>
              </span>
            </template>
            <el-dropdown
              v-else
              trigger="click"
              popper-class="agent-menu"
              :disabled="streaming"
              @command="handleAgentSelect"
            >
              <button class="agent-picker" type="button" :class="{ unselected: !currentAgentId }" :disabled="streaming" title="切换数字员工">
                <span class="agent-badge" :class="{ named: !!currentAgentId }">
                  <el-icon :size="12"><MagicStick /></el-icon>
                </span>
                <span class="agent-name">{{ currentAgentName }}</span>
                <el-icon class="agent-caret" :size="11"><ArrowDown /></el-icon>
              </button>
              <template #dropdown>
                <el-dropdown-menu>
                  <div class="agent-menu-head">选择数字员工</div>
                  <el-dropdown-item v-for="a in agents" :key="a.id" :command="a.id">
                    <span class="agent-opt">
                      <span class="agent-opt-badge">{{ (a.name || '?').slice(0, 1) }}</span>
                      <span class="agent-opt-main">
                        <span class="agent-opt-name">{{ a.name }}</span>
                        <span v-if="a.description" class="agent-opt-desc">{{ a.description }}</span>
                      </span>
                      <el-icon v-if="String(currentAgentId) === String(a.id)" class="agent-opt-check" :size="14"><Select /></el-icon>
                    </span>
                  </el-dropdown-item>
                  <div v-if="!agents.length && agentsLoaded" class="agent-menu-empty">
                    暂无已发布的数字员工，可在「管理 · 数字员工」里创建
                  </div>
                </el-dropdown-menu>
              </template>
            </el-dropdown>
            <button class="attach-btn" type="button" title="添加附件" @click="fileInputRef?.click()">
              <el-icon :size="16"><Paperclip /></el-icon>
            </button>
            <span class="input-hint">Enter 发送 · Shift + Enter 换行</span>
          </div>
          <div class="input-right">
            <template v-if="isAssistant">
              <button class="text-btn" type="button" @click="resetAssistantContext">
                <el-icon :size="13"><Delete /></el-icon>清空上下文
              </button>
              <button class="text-btn" type="button" @click="assistantSettingsVisible = true">
                <el-icon :size="13"><Setting /></el-icon>设置
              </button>
            </template>
            <button
              v-if="!streaming"
              class="round-btn"
              type="button"
              title="发送"
              :disabled="!canSend"
              @click="handleSend"
            >
              <el-icon :size="16"><ArrowUp /></el-icon>
            </button>
            <button v-else class="round-btn" type="button" title="停止生成" @click="handleStop">
              <el-icon :size="13"><VideoPause /></el-icon>
            </button>
          </div>
        </div>
        <input
          ref="fileInputRef"
          type="file"
          multiple
          hidden
          @change="handleFileSelect"
        />
      </div>
      <p class="input-disclaimer">内容由 AI 生成，请注意甄别准确性</p>
      </div>
    </div>

    <!-- 文件预览弹窗（@file-viewer/vue3-full） -->
    <FilePreviewDialog v-model="previewVisible" :file="previewFile" />

    <!-- 助理设置（能力绑定 + 微信连接） -->
    <AssistantSettingsDialog v-model:visible="assistantSettingsVisible" />
  </div>
</template>

<script setup>
import { computed, nextTick, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  ArrowDown,
  ArrowUp,
  ChatDotRound,
  CircleCheckFilled,
  CircleCloseFilled,
  Close,
  Connection,
  Cpu,
  Delete,
  Document,
  EditPen,
  Loading,
  MagicStick,
  Paperclip,
  Select,
  Service,
  Setting,
  VideoPause,
} from '@element-plus/icons-vue'
import { FilesCard, XMarkdown } from 'vue-element-plus-x'
import { createSSEStream } from '@/utils/sse'
import { createConversation, cancelChat, getActiveTask, getMessages, switchConversationAgent, uploadChatFile } from '@/api/chat'
import { listPublishedAgents } from '@/api/agent'
import { getAssistantConversation, resetAssistant } from '@/api/assistant'
import { fileTypeOf } from '@/utils/files'
import { normalizeError } from '@/utils/error'
import { useConversationStore } from '@/stores/conversation'
import FilePreviewDialog from '@/components/FilePreviewDialog.vue'
import AssistantSettingsDialog from '@/components/AssistantSettingsDialog.vue'

// keep-alive（BasicLayout）include 按组件名匹配：缓存聊天页，切页回来流不中断、状态原样
defineOptions({ name: 'ChatView' })

const route = useRoute()
const router = useRouter()
const conversationStore = useConversationStore()

const conversationsId = ref(null)
const messages = reactive([])
const inputText = ref('')
const inputFocused = ref(false)
const streaming = ref(false)
const scrollRef = ref(null)

// 待发送附件：{ uid, name, size, fileId?, uploading, error }
const pendingFiles = reactive([])
const fileInputRef = ref(null)

// 预览弹窗
const previewVisible = ref(false)
const previewFile = ref(null)

const canSend = computed(
  () => (inputText.value.trim().length > 0 || pendingFiles.some((f) => f.fileId)) && !streaming.value,
)

// 空状态建议话题（点击直接发送）
const suggestions = [
  { label: '介绍一下你自己', icon: ChatDotRound },
  { label: '写一个 Go HTTP 服务示例', icon: Cpu },
  { label: '解释一下 MCP 协议', icon: Connection },
  { label: '帮我制定一个学习计划', icon: EditPen },
]

let activeStream = null // 当前进行中的 SSE 流 { promise, abort }
let msgSeq = 0
let stepSeq = 0
let selectSeq = 0 // 会话切换代际号：快速 A→B→A 时让前一次加载/恢复全部作废

/* ---------- agent 选择器 ---------- */

const agents = ref([]) // 已发布智能体
const agentsLoaded = ref(false)
const currentAgentId = ref('') // '' = 未选择（普通会话必须先选数字员工）

const currentAgentName = computed(() => {
  const a = agents.value.find((x) => String(x.id) === String(currentAgentId.value))
  return a ? a.name : '选择数字员工'
})

async function loadAgents() {
  try {
    agents.value = (await listPublishedAgents()) || []
  } catch (err) {
    console.warn('[chat] 加载智能体列表失败', err)
  } finally {
    agentsLoaded.value = true
  }
}

// 切换 agent：已有会话即时落库（下一轮消息生效），无会话仅记本地（懒创建时带上）
async function handleAgentSelect(agentId) {
  const id = String(agentId || '')
  if (id === String(currentAgentId.value ?? '')) return
  if (!conversationsId.value || conversationsId.value.startsWith('local-')) {
    currentAgentId.value = id
    return
  }
  try {
    await switchConversationAgent(conversationsId.value, id)
    currentAgentId.value = id
    conversationStore.setConversationAgent(conversationsId.value, id || null)
    const a = agents.value.find((x) => String(x.id) === id)
    ElMessage.success(`已切换为「${a ? a.name : '默认助手'}」，下一条消息生效`)
  } catch (err) {
    console.warn('[chat] 切换智能体失败', err)
  }
}

// 从会话列表同步当前 agent（store 的列表带 agentId）
function syncAgentFromConversation(id) {
  const conv = conversationStore.conversations.find((c) => String(c.id) === String(id))
  currentAgentId.value = conv?.agentId ? String(conv.agentId) : ''
}

/* ---------- 助理模式（/chat?assistant=1：固定会话，网页与微信共用） ---------- */

const isAssistant = computed(() => route.query.assistant === '1')
const assistantSettingsVisible = ref(false)

// 加载助理固定会话（懒建；已加载过则 no-op）
async function loadAssistantConversation() {
  try {
    const data = await getAssistantConversation()
    const id = String(data?.id || '')
    if (id && id !== String(conversationsId.value ?? '')) selectConversation(id)
  } catch (err) {
    console.warn('[chat] 加载助理会话失败', err)
  }
}

// 清空助理上下文（按钮入口；聊天里发"清空上下文"同样生效）
async function resetAssistantContext() {
  try {
    await ElMessageBox.confirm('确定清空助理的聊天上下文吗？清空后从新话题继续。', '清空上下文', {
      confirmButtonText: '清空',
      cancelButtonText: '取消',
      type: 'warning',
    })
  } catch {
    return
  }
  try {
    await resetAssistant()
    ElMessage.success('已清空上下文')
    if (conversationsId.value) selectConversation(conversationsId.value) // 重新加载（消息已清）
  } catch (err) {
    console.warn('[chat] 清空助理上下文失败', err)
  }
}

// 会话列表是异步加载的：加载完成（或变化）后回补当前会话的 agent 回显
watch(
  () => conversationStore.conversations,
  () => {
    if (conversationsId.value && !streaming.value) {
      const conv = conversationStore.conversations.find((c) => String(c.id) === String(conversationsId.value))
      if (conv) currentAgentId.value = conv.agentId ? String(conv.agentId) : ''
    }
  },
)

// 智能滚动（Codex 式）：只有本来就贴着底部才跟随新内容；
// 用户向上翻阅时不再被拽回，右下角出现"回到底部"按钮
const atBottom = ref(true)

function onChatScroll() {
  const el = scrollRef.value
  if (!el) return
  atBottom.value = el.scrollHeight - el.scrollTop - el.clientHeight < 80
}

function scrollToBottom(force = false) {
  const el = scrollRef.value
  if (!el) return
  if (force || atBottom.value) el.scrollTop = el.scrollHeight
}

// 消息内容/过程段/附件变化时自动滚到底部（仅当用户在底部附近）
watch(
  () =>
    messages
      .map(
        (m) =>
          m.content.length +
          m.segments.reduce(
            (acc, s) => acc + (s.content?.length ?? 0) + (s.thinkContent?.length ?? 0),
            0,
          ) +
          m.files.length,
      )
      .join(','),
  () => nextTick(() => scrollToBottom()),
)
// 侧边栏切换会话时 query 变化但组件不重建（keep-alive），这里统一处理。
// 切到其他页面（/kb 等）时 route 变为该页面：不能误清空/误取消。
watch(
  () => [route.query.id, route.query.assistant],
  ([id, assistant]) => {
    if (route.path !== '/chat') return // 切到其他页面：组件被 keep-alive 缓存，流在后台继续
    if (assistant === '1') {
      loadAssistantConversation()
      return
    }
    if (id) {
      if (String(id) !== String(conversationsId.value ?? '')) selectConversation(id)
    } else if (conversationsId.value) {
      if (streaming.value) handleStop()
      conversationsId.value = null
      currentAgentId.value = ''
      messages.length = 0
    }
  },
)
onMounted(() => {
  loadAgents()
  if (isAssistant.value) {
    loadAssistantConversation()
  } else if (route.query.id) {
    selectConversation(route.query.id)
  }
})

async function selectConversation(id) {
  const seq = ++selectSeq // 本次切换的代际号，后续所有异步步骤都要校验它仍然最新
  // 切换会话：只断开本地流，不取消后端任务——切回来还能重新附着接着看
  if (streaming.value) detachStream()
  conversationsId.value = String(id)
  syncAgentFromConversation(id)
  messages.length = 0
  atBottom.value = true
  try {
    const data = await getMessages(id)
    if (seq !== selectSeq) return // 等待期间已切到别的会话，丢弃本次结果
    data?.forEach((m) => {
      // 中间过程还原：process（新格式，含思考段）优先，回退 toolCalls（旧格式）
      const raw = rawProcess(m)
      messages.push({
        key: `m${++msgSeq}`,
        role: m.role === 'user' ? 'user' : 'ai',
        content: m.content || '',
        taskId: '',
        segments: m.role === 'assistant' ? segmentsFromHistory(raw) : [],
        todos: m.role === 'assistant' ? todosFromHistory(raw) : [],
        files: m.files || [],
        streaming: false,
        pending: false,
      })
    })
    nextTick(() => scrollToBottom(true))
  } catch (err) {
    // 历史消息加载失败不打断输入，错误已由 request.js 统一提示
    console.warn('[chat] 加载历史消息失败', err)
  }
  // 恢复进行中的回复（刷新/切回页面后接着看，"刷新前所见=刷新后所见"）
  await resumeActiveTask(id, seq)
}

// resumeActiveTask 查会话进行中的任务，有则附着到事件流（后端回放 + 实时续传）
async function resumeActiveTask(id, seq) {
  if (seq !== selectSeq) return
  if (streaming.value) return
  try {
    const task = await getActiveTask(id)
    if (seq !== selectSeq) return // 查询期间用户已切走
    if (task?.taskId) attachStream(String(task.taskId))
  } catch (err) {
    // 查询失败不影响正常使用：生成仍在后端进行，完成后从历史消息可见
    console.warn('[chat] 查询进行中任务失败', err)
  }
}

// attachStream 重新附着：后端先回放刷新前已发生的事件（思考/工具步骤/增量全量还原，
// handleStreamEvent 与实时流共用一套状态机），再续传实时事件直到终态。
// 流的收尾带所有权守卫：只有"当前活跃流"才允许清理全局 streaming 状态——
// 切换会话后旧流的 abort 收尾是异步的，会晚于新流启动，不加守卫会误伤新流。
function attachStream(taskId) {
  const aiMsg = reactive({
    key: `m${++msgSeq}`,
    role: 'ai',
    content: '',
    taskId, // 停止生成时调 /chat/cancel 用
    segments: [],
    todos: [],
    files: [],
    streaming: true,
    pending: true,
  })
  messages.push(aiMsg)
  atBottom.value = true
  streaming.value = true
  const stream = createSSEStream({
    url: `/v1/chat/attach/${taskId}`,
    method: 'GET',
    onEvent(ev) {
      handleStreamEvent(aiMsg, ev)
    },
  })
  activeStream = stream
  stream.promise
    .catch((err) => {
      const { message } = normalizeError(err)
      aiMsg.content = aiMsg.content || `恢复失败：${message}`
    })
    .finally(() => {
      if (activeStream === stream) {
        activeStream = null
        streaming.value = false
      }
      finalizeMessage(aiMsg)
    })
}

// detachStream 断开本地流但保留后端任务（切换会话时用；回来时 resumeActiveTask 重新附着）
function detachStream() {
  activeStream?.abort()
  activeStream = null
  streaming.value = false
  finalizeMessage(messages[messages.length - 1])
}

/* ---------- 工具步骤（Codex 式行级折叠） ---------- */

// 工具名 → 步骤标题
const stepTitles = {
  execute: '执行命令',
  read_file: '读取文件',
  write_file: '写入文件',
  edit_file: '编辑文件',
  glob: '查找文件',
  grep: '搜索内容',
  ls: '列出目录',
  skill: '加载技能',
  write_todos: '更新任务清单',
  task: '委派子任务',
  browser_list_connections: '查看系统连接',
  browser_login: '登录系统',
  browser_navigate: '打开网页',
  browser_snapshot: '读取页面结构',
  browser_click: '点击页面元素',
  browser_fill: '填写输入框',
  browser_fill_secret: '填写登录凭据',
  browser_read_page: '读取页面内容',
  browser_find: '查找页面元素',
  browser_screenshot: '网页截图',
  browser_wait: '等待页面加载',
  browser_scroll: '滚动页面',
  analyze_tender: '解析招标文件',
  write_bid_document: '撰写标书',
  write_copyright_docs: '生成软著材料',
  review_contract: '审查合同',
}

function stepTitle(name) {
  return stepTitles[name] || `调用工具 ${name}`
}

// 从工具参数提取展示摘要（execute 显示命令、read/write 显示文件名、browser 显示网址/元素/文本）
function argSummary(name, args) {
  try {
    const parsed = JSON.parse(args || '{}')
    if (parsed.command) return parsed.command
    if (parsed.file_path) return parsed.file_path
    if (parsed.filePath) return parsed.filePath
    if (parsed.skill) return parsed.skill
    if (name === 'analyze_tender' && parsed.files?.length) return parsed.files.join('、')
    if (name === 'write_bid_document' && parsed.output_name) return parsed.output_name
    if (name === 'write_copyright_docs' && (parsed.source_path || parsed.software_name)) return parsed.software_name || parsed.source_path
    if (name === 'review_contract' && parsed.files?.length) return parsed.files.join('、')
    if (name === 'browser_navigate' && parsed.url) return parsed.url
    if (name === 'browser_login' && parsed.connection_id) return `连接 ${parsed.connection_id}`
    if ((name === 'browser_click' || name === 'browser_fill_secret') && parsed.ref) return `元素 ${parsed.ref}`
    if (name === 'browser_fill' && parsed.ref) return `${parsed.ref} ← ${parsed.text || ''}`
    if (name === 'browser_find' && parsed.text) return parsed.text
    if (name === 'browser_wait' && parsed.text) return parsed.text
  } catch {
    /* ignore */
  }
  return ''
}

// 构造一个工具步骤段（thinkContent = 命令输出/工具结果；与 worker 的 segRecord 对应）。
// Codex 式折叠交互：执行中（loading）默认展开看实时输出，完成自动收起；
// 用户手动点开过（userToggled）则尊重用户选择不自动收。
function makeStep(name, args, status = 'loading', thinkContent = '') {
  const summary = argSummary(name, args)
  return {
    id: `s${++stepSeq}`,
    kind: 'tool', // 段类型：thinking | tool
    rawName: name,
    title: summary ? `${stepTitle(name)} · ${truncate(summary, 80)}` : stepTitle(name),
    args: args || '',
    status,
    thinkContent,
    open: status === 'loading', // 进行中展开（实时输出），历史/完成态收起
    userToggled: false,
    isCanExpand: true,
    isDefaultExpand: false,
  }
}

// rawProcess 历史消息的中间过程原始数组（process 新格式优先，toolCalls 旧格式回退）
function rawProcess(m) {
  return Array.isArray(m.process) && m.process.length ? m.process : m.toolCalls
}

// 历史还原：过程段数组 → 前端 segments（thinking 段 + tool 步骤，顺序保持；全部收起态）
function segmentsFromHistory(raw) {
  if (!Array.isArray(raw)) return []
  const segs = []
  for (const r of raw) {
    if (!r) continue
    if (r.type === 'thinking') {
      segs.push({ kind: 'thinking', tid: `t${++stepSeq}`, content: r.content || '', open: false, closed: true })
    } else if (r.type === 'tool' || r.name) {
      const step = makeStep(r.name, r.args, 'success', r.result || '')
      if (r.status === 'cancelled') markCancelled(step)
      segs.push(step)
    }
  }
  return segs
}

// 取消的步骤：error 图标 + 标题后缀承载
function markCancelled(step) {
  step.status = 'error'
  if (!step.title.includes('已取消')) step.title += ' · 已取消'
  step.cancelled = true
}

/* ---------- 过程块交互（Codex 式） ---------- */

// toggleSeg 用户手动展开/收起（此后不再被自动收起覆盖）
function toggleSeg(seg) {
  seg.open = !seg.open
  seg.userToggled = true
}

// isThinkingActive 该思考段是否还在流式进行（未被后续正文/工具关闭）
function isThinkingActive(m, seg) {
  return m.streaming && !seg.closed
}

// closeLastThinking 结束当前打开的思考段（正文/工具开始时调用，自动收起）
function closeLastThinking(ai) {
  const last = ai.segments[ai.segments.length - 1]
  if (last && last.kind === 'thinking') {
    last.closed = true
    if (!last.userToggled) last.open = false
  }
}

// prettyJSON 工具参数美化（解析失败原样返回）
function prettyJSON(s) {
  if (!s) return ''
  try {
    return JSON.stringify(JSON.parse(s), null, 2)
  } catch {
    return s
  }
}

// setBodyRef 过程块内容元素引用（实时输出自动贴底用）
function setBodyRef(seg) {
  return (el) => {
    seg.el = el
  }
}

// scrollSegEl 内容贴底跟随（用户在该块内向上翻阅后停止跟随）
function scrollSegEl(seg) {
  nextTick(() => {
    if (seg.el && seg.el.scrollHeight - seg.el.scrollTop - seg.el.clientHeight < 60) {
      seg.el.scrollTop = seg.el.scrollHeight
    }
  })
}

// 历史消息还原：write_todos 参数里的任务清单（兼容 process/toolCalls 两种数组）
function todosFromHistory(raw) {
  if (!Array.isArray(raw)) return []
  for (let i = raw.length - 1; i >= 0; i--) {
    if (raw[i]?.name === 'write_todos') {
      try {
        const parsed = JSON.parse(raw[i].args || '{}')
        if (Array.isArray(parsed.todos)) return parsed.todos
      } catch {
        /* ignore */
      }
    }
  }
  return []
}

function truncate(s, n) {
  if (!s) return ''
  return s.length > n ? `${s.slice(0, n)}…` : s
}

/* ---------- 附件上传 ---------- */

function handleFileSelect(e) {
  addPendingFiles([...e.target.files])
  e.target.value = '' // 允许重复选择同一文件
}

function handlePaste(e) {
  const files = [...(e.clipboardData?.files || [])]
  if (files.length) {
    e.preventDefault()
    addPendingFiles(files)
  }
}

function addPendingFiles(files) {
  for (const file of files) {
    const item = reactive({
      uid: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      name: file.name,
      size: file.size,
      fileId: null,
      uploading: true,
      error: false,
    })
    pendingFiles.push(item)
    uploadChatFile(file)
      .then((res) => {
        item.fileId = res.id
        item.uploading = false
      })
      .catch(() => {
        item.uploading = false
        item.error = true
      })
  }
}

function removePending(i) {
  pendingFiles.splice(i, 1)
}

/* ---------- 发送与流式接收 ---------- */

// Enter 发送；输入法组合中 / 按住 Shift、Ctrl、Meta 时不发送
function handleKeydown(e) {
  if (e.key !== 'Enter' || e.shiftKey || e.ctrlKey || e.metaKey || e.altKey) return
  if (e.isComposing) return
  e.preventDefault()
  handleSend()
}

function handleSend() {
  if (streaming.value) return
  const content = inputText.value.trim()
  const ready = pendingFiles.filter((f) => f.fileId && !f.error)
  const uploading = pendingFiles.some((f) => f.uploading)
  if ((!content && !ready.length) || uploading) return
  inputText.value = ''
  const fileIds = ready.map((f) => f.fileId)
  const fileSnapshots = ready.map((f) => ({ fileId: f.fileId, name: f.name, size: f.size, mime: '' }))
  pendingFiles.length = 0
  sendMessage(content, fileIds, fileSnapshots)
}

async function sendMessage(content, fileIds = [], fileSnapshots = []) {
  if (streaming.value) return

  // 普通会话必须先选数字员工（默认助手已下线）；助理会话恒有专属 agent
  if (!isAssistant.value && !currentAgentId.value) {
    ElMessage.warning('请先选择数字员工')
    return
  }

  // 无会话时先创建（失败则用临时 id，后端就绪前消息不落库）
  if (!conversationsId.value) {
    try {
      // 标题留空：后端默认"新会话"，首轮对话后由 AI 自动命名（done 事件带 title 回来）
      const payload = {}
      if (route.query.project) payload.projectId = String(route.query.project)
      if (currentAgentId.value) payload.agentId = currentAgentId.value // 顶部选择的 agent
      const conv = await createConversation(payload)
      conversationsId.value = String(conv.id)
      currentAgentId.value = conv.agentId ? String(conv.agentId) : ''
      conversationStore.addConversation(conv)
      router.replace({ path: '/chat', query: { id: conversationsId.value, ...(route.query.project ? { project: String(route.query.project) } : {}) } })
    } catch (err) {
      conversationsId.value = `local-${Date.now()}`
      console.warn('[chat] 创建会话失败，使用本地临时会话', err)
    }
  }

  // 用户消息（含附件快照）+ AI 占位
  messages.push({
    key: `m${++msgSeq}`,
    role: 'user',
    content,
    segments: [],
    todos: [],
    files: fileSnapshots,
  })
  const aiMsg = reactive({
    key: `m${++msgSeq}`,
    role: 'ai',
    content: '',
    taskId: '', // start 事件带回（停止生成时调 /chat/cancel）
    segments: [], // 中间过程段：thinking | tool（与 worker 落库的 process 对称）
    todos: [],
    files: [],
    streaming: true,
    pending: true,
  })
  messages.push(aiMsg)
  atBottom.value = true

  streaming.value = true
  const stream = createSSEStream({
    url: '/v1/chat/stream',
    body: { conversationId: conversationsId.value, content, fileIds },
    onEvent(ev) {
      handleStreamEvent(aiMsg, ev)
    },
  })
  activeStream = stream
  stream.promise
    .catch((err) => {
      const { message } = normalizeError(err)
      aiMsg.content = aiMsg.content || `生成失败：${message}`
    })
    .finally(() => {
      // 所有权守卫：切换会话后旧流的收尾不碰新流的全局状态
      if (activeStream === stream) {
        activeStream = null
        streaming.value = false
      }
      finalizeMessage(aiMsg)
    })
}

// SSE 事件 → 消息状态机（Codex 交互的核心）。
// 段聚合与 worker 的落库逻辑对称：思考在正文/工具后另起一段，保证刷新还原后所见一致。
function handleStreamEvent(ai, ev) {
  switch (ev.event) {
    case 'start':
      ai.taskId = ev.taskId ?? ''
      break
    case 'delta':
      closeLastThinking(ai) // 正文开始：思考段收起
      ai.content += ev.content ?? ''
      ai.pending = false
      scheduleContentFlush(ai) // markdown 渲染节流
      break
    case 'thinking': {
      const segs = ai.segments
      const last = segs[segs.length - 1]
      let seg
      if (last && last.kind === 'thinking' && !last.closed) {
        last.content += ev.content ?? ''
        seg = last
      } else {
        seg = { kind: 'thinking', tid: `t${++stepSeq}`, content: ev.content ?? '', open: true, closed: false }
        segs.push(seg)
      }
      ai.pending = false
      scrollSegEl(seg)
      break
    }
    case 'tool_start': {
      closeLastThinking(ai)
      ai.pending = false
      const step = makeStep(ev.name, ev.arguments)
      ai.segments.push(step)
      // write_todos：解析任务清单渲染专卡
      if (ev.name === 'write_todos') {
        try {
          const parsed = JSON.parse(ev.arguments || '{}')
          if (Array.isArray(parsed.todos)) ai.todos = parsed.todos
        } catch {
          /* ignore */
        }
      }
      break
    }
    case 'command': {
      // execute 输出实时追加到最后一个工具段
      for (let i = ai.segments.length - 1; i >= 0; i--) {
        const s = ai.segments[i]
        if (s.kind === 'tool') {
          s.thinkContent += ev.content ?? ''
          scrollSegEl(s)
          break
        }
      }
      break
    }
    case 'tool_end': {
      // 找最后一个同名且未完成的工具段回填结果（完成后自动收起，Codex 式）
      for (let i = ai.segments.length - 1; i >= 0; i--) {
        const s = ai.segments[i]
        if (s.kind === 'tool' && s.rawName === ev.name && s.status === 'loading') {
          s.status = 'success'
          if (ev.content) s.thinkContent = ev.content
          if (!s.userToggled) s.open = false
          return
        }
      }
      // 没匹配到 start（历史/重放场景）：补一个完成态步骤
      if (ev.name) ai.segments.push(makeStep(ev.name, '', 'success', ev.content || ''))
      break
    }
    case 'file': {
      // AI 产物文件
      if (ev.file) ai.files.push(ev.file)
      break
    }
    case 'done':
      // 兜底自愈：增量事件丢失时（pubsub 至多一次投递），用 done 携带的完整正文补齐
      if (!ai.content && ev.content) ai.content = ev.content
      // 首轮对话 AI 自动命名：即时同步侧边栏标题
      if (ev.title) applyGeneratedTitle(ev.title)
      finalizeMessage(ai)
      break
    case 'cancelled':
      // 用户取消：worker 已保存部分结果（所见即所存），未完成步骤标记"已取消"
      if (!ai.content && ev.content) ai.content = ev.content
      if (ev.title) applyGeneratedTitle(ev.title)
      finalizeMessage(ai, true)
      break
    default:
      break
  }
}

// finalizeMessage 收尾单条消息（loading 态、步骤状态）。全局流状态（streaming/activeStream）
// 只由流的所有者（promise 收尾 / handleStop / detachStream）清理，避免旧流误伤新流。
// scheduleContentFlush 流式正文渲染节流：delta 到达 displayContent 至少间隔 120ms，
// 结束时（finalizeMessage）立即冲刷为全量，最终内容与落库一致
function scheduleContentFlush(ai) {
  if (ai._flushTimer) return
  ai._flushTimer = setTimeout(() => {
    ai._flushTimer = null
    ai.displayContent = ai.content
  }, 120)
}

function finalizeMessage(ai, cancelled = false) {
  const target = ai || messages[messages.length - 1]
  if (!target) return
  closeLastThinking(target) // 流结束时未闭合的思考段一并收起
  if (target._flushTimer) {
    clearTimeout(target._flushTimer)
    target._flushTimer = null
  }
  target.displayContent = target.content
  target.pending = false
  target.streaming = false
  for (const s of target.segments || []) {
    if (s.kind !== 'tool' || s.status !== 'loading') continue
    if (cancelled) markCancelled(s)
    else s.status = 'success'
  }
}

// applyGeneratedTitle 首轮 AI 命名结果同步到侧边栏（store 响应式，全局可见）
function applyGeneratedTitle(title) {
  if (conversationsId.value && !conversationsId.value.startsWith('local-')) {
    conversationStore.renameConversation(conversationsId.value, title)
  }
}

function handleStop() {
  const st = activeStream
  const target = messages[messages.length - 1]
  const taskId = target?.taskId
  activeStream = null
  streaming.value = false
  st?.abort()
  finalizeMessage(target, true)
  // 通知后端取消：worker 保存部分结果 + 释放会话互斥锁（立即可重发）
  if (taskId) cancelChat(taskId).catch(() => {})
}

/* ---------- 预览 ---------- */

function openPreview(file) {
  previewFile.value = file
  previewVisible.value = true
}
</script>

<style scoped>
.chat-page {
  position: relative;
  height: 100%;
  display: flex;
  flex-direction: column;
  background: var(--app-bg);
}

/* ---------- 输入框内 agent 选择器 ---------- */
.agent-picker {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 28px;
  padding: 0 8px 0 4px;
  border: none;
  border-radius: 8px;
  background: transparent;
  color: var(--app-text-2);
  font-size: 12.5px;
  font-weight: 500;
  cursor: pointer;
  transition: background 0.12s ease, color 0.12s ease;
}
.agent-picker:hover:not(:disabled) {
  background: var(--app-hover);
  color: var(--app-text-1);
}
.agent-picker:disabled {
  opacity: 0.55;
  cursor: default;
}
.agent-picker.unselected .agent-name {
  color: #e6a23c;
}
.agent-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  border-radius: 6px;
  background: var(--app-hover);
  color: var(--app-text-2);
  flex-shrink: 0;
}
.agent-badge.named {
  background: var(--app-text-1);
  color: #fff;
}
.agent-name {
  max-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.agent-caret {
  color: var(--app-text-3);
}

/* 助理模式标识 + 输入区右侧文字按钮 */
.assistant-tag {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 24px;
  padding: 0 9px;
  border-radius: 7px;
  background: #eef4ff;
  color: #4a7de0;
  font-size: 12.5px;
  font-weight: 600;
  user-select: none;
}
.input-right {
  display: flex;
  align-items: center;
  gap: 8px;
}
.text-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 30px;
  padding: 0 10px;
  border: none;
  border-radius: 8px;
  background: transparent;
  color: var(--app-text-3);
  font-size: 12.5px;
  cursor: pointer;
  transition: background 0.12s ease, color 0.12s ease;
}
.text-btn:hover {
  background: var(--app-hover);
  color: var(--app-text-1);
}

/* 回到底部悬浮按钮：锚定在输入区上方（输入框增高时自动上移，不会重叠） */
.chat-input-wrap {
  position: relative;
}
.scroll-bottom-btn {
  position: absolute;
  bottom: 100%;
  left: 50%;
  transform: translateX(-50%);
  margin-bottom: 10px;
  width: 32px;
  height: 32px;
  display: flex;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--app-border);
  border-radius: 50%;
  background: #fff;
  color: var(--app-text-2);
  box-shadow: 0 4px 14px rgba(0, 0, 0, 0.08);
  cursor: pointer;
  z-index: 5;
  transition: color 0.12s ease;
}
.scroll-bottom-btn:hover {
  color: var(--app-text-1);
}
.fade-up-enter-active,
.fade-up-leave-active {
  transition: opacity 0.15s ease, transform 0.15s ease;
}
.fade-up-enter-from,
.fade-up-leave-to {
  opacity: 0;
  transform: translateX(-50%) translateY(6px);
}

/* ---------- 消息区 ---------- */
.chat-scroll {
  flex: 1;
  overflow-y: auto;
}
.chat-column {
  max-width: 760px;
  min-height: 100%;
  margin: 0 auto;
  padding: 32px 24px 20px;
  display: flex;
  flex-direction: column;
}

/* ---------- 空状态 ---------- */
.chat-hero {
  margin: auto;
  padding: 40px 0 60px;
  text-align: center;
}
.hero-mark {
  width: 46px;
  height: 46px;
  border-radius: 14px;
}
.hero-title {
  margin: 18px 0 8px;
  font-size: 26px;
  font-weight: 600;
  letter-spacing: -0.02em;
  color: var(--app-text-1);
}
.hero-sub {
  margin: 0 0 28px;
  font-size: 14px;
  color: var(--app-text-3);
}
.hero-chips {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 10px;
}
.hero-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 8px 14px;
  border: 1px solid var(--app-border);
  border-radius: 999px;
  background: #fff;
  color: var(--app-text-2);
  font-size: 13px;
  cursor: pointer;
  transition: background 0.15s ease, color 0.15s ease, border-color 0.15s ease,
    transform 0.05s ease;
}
.hero-chip:hover {
  background: var(--app-hover);
  border-color: #d9d9d9;
  color: var(--app-text-1);
}
.hero-chip:active {
  transform: scale(0.97);
}

/* ---------- 消息 ---------- */
.msg {
  animation: msg-in 0.25s ease both;
}
.msg-user {
  display: flex;
  justify-content: flex-end;
  margin: 14px 0;
}
.user-part {
  max-width: 78%;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 8px;
}
.user-bubble {
  padding: 10px 16px;
  background: var(--app-bubble);
  border-radius: 18px 18px 6px 18px;
  white-space: pre-wrap;
  word-break: break-word;
  font-size: 15px;
  line-height: 1.65;
  color: var(--app-text-1);
}
.msg-ai {
  margin: 18px 0 26px;
}
.ai-body {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
/* ---------- 过程块（思考段 / 工具步骤，Codex 式行级折叠） ---------- */
.proc-block {
  display: flex;
  flex-direction: column;
}
.block-head {
  display: flex;
  align-items: center;
  gap: 8px;
  align-self: flex-start;
  max-width: 100%;
  height: 27px;
  padding: 0 8px;
  margin-left: -8px; /* 与消息正文左缘对齐 */
  border: none;
  border-radius: 7px;
  background: transparent;
  font-size: 12.5px;
  color: var(--app-text-3);
  cursor: pointer;
  user-select: none;
  transition: background 0.12s ease, color 0.12s ease;
}
.block-head:hover {
  background: var(--app-hover);
  color: var(--app-text-1);
}
.block-label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.block-caret {
  flex-shrink: 0;
  transition: transform 0.15s ease;
}
.block-caret.open {
  transform: rotate(90deg);
}

/* 思考段状态点：进行中脉冲呼吸 */
.think-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #c8c8c8;
  flex-shrink: 0;
}
.think-dot.active {
  background: var(--app-text-1);
  animation: think-pulse 1.2s ease-in-out infinite;
}

/* 工具步骤状态图标 */
.step-status {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: #9aa0a6;
}
.step-status.error {
  color: #f56c6c;
}
.spin {
  animation: spin 0.9s linear infinite;
}

/* 折叠动画：grid-template-rows 0fr↔1fr（正常文档流，无绝对定位，滚动不抖） */
.block-collapse {
  display: grid;
  grid-template-rows: 1fr;
  transition: grid-template-rows 0.18s ease;
}
.block-collapse.collapsed {
  grid-template-rows: 0fr;
}
.block-collapse-inner {
  min-height: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.think-text {
  max-height: 200px;
  overflow-y: auto;
  padding: 2px 0 2px 2px;
  font-size: 12.5px;
  line-height: 1.65;
  color: var(--app-text-3);
  white-space: pre-wrap;
  word-break: break-word;
}
.step-args,
.step-output {
  margin: 0;
  padding: 10px 12px;
  background: #f7f7f7;
  border: 1px solid var(--app-border);
  border-radius: 10px;
  font-family: ui-monospace, 'SF Mono', Menlo, Consolas, monospace;
  font-size: 12px;
  line-height: 1.55;
  color: var(--app-text-2);
  white-space: pre-wrap;
  word-break: break-word;
  max-width: 100%;
}
.step-output {
  max-height: 280px;
  overflow-y: auto;
}

@keyframes think-pulse {
  0%,
  100% {
    opacity: 0.35;
  }
  50% {
    opacity: 1;
  }
}
@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

/* 任务清单卡片（write_todos） */
.todo-card {
  border: 1px solid var(--app-border);
  border-radius: 12px;
  padding: 10px 14px;
  background: #fafafa;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.todo-row {
  display: flex;
  align-items: baseline;
  gap: 8px;
  font-size: 13.5px;
}
.todo-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: #c8c8c8;
  flex-shrink: 0;
  transform: translateY(-1px);
}
.todo-dot.completed {
  background: var(--app-text-1);
}
.todo-dot.in_progress {
  background: #f5a623;
}
.todo-text {
  color: var(--app-text-1);
}
.todo-text.done {
  color: var(--app-text-3);
  text-decoration: line-through;
}

.msg-text {
  font-size: 15px;
  line-height: 1.75;
  color: var(--app-text-1);
  word-break: break-word;
}
.msg-text :deep(.markdown-body) {
  font-size: 15px !important;
  line-height: 1.75 !important;
  color: var(--app-text-1) !important;
  background: transparent !important;
}
.msg-text :deep(.markdown-body pre) {
  border-radius: 10px;
}
.msg-text :deep(.markdown-body table) {
  display: table;
  width: auto;
  max-width: 100%;
  border-collapse: collapse;
  font-size: 13.5px;
}
.msg-text :deep(.markdown-body img) {
  max-width: 100%;
  border-radius: 10px;
  cursor: zoom-in;
}
.caret {
  display: inline-block;
  width: 7px;
  height: 1.05em;
  margin-left: 2px;
  vertical-align: text-bottom;
  background: var(--app-text-1);
  animation: caret-blink 1s steps(2) infinite;
}

/* 消息附件/产物文件区 */
.msg-files {
  display: flex;
  flex-wrap: wrap;
  gap: 10px;
}
.msg-files :deep(.file-card) {
  cursor: pointer;
}

/* 加载动画 */
.ai-loading {
  display: inline-flex;
  gap: 4px;
  padding: 8px 0;
}
.dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #b3b3b3;
  animation: bounce 1.2s infinite ease-in-out;
}
.dot:nth-child(2) {
  animation-delay: 0.15s;
}
.dot:nth-child(3) {
  animation-delay: 0.3s;
}

/* ---------- 输入区 ---------- */
.chat-input-area {
  padding: 8px 24px 18px;
  background: linear-gradient(to top, var(--app-bg) 70%, transparent);
}
.input-card {
  max-width: 760px;
  margin: 0 auto;
  padding: 10px 14px 8px;
  background: #fff;
  border: 1px solid var(--app-border);
  border-radius: 22px;
  transition: box-shadow 0.15s ease, border-color 0.15s ease;
}
.input-card.is-focused {
  border-color: #d0d0d0;
  box-shadow: 0 0 0 4px rgba(0, 0, 0, 0.05);
}
.input-card :deep(.el-textarea__inner) {
  border: none;
  padding: 4px 0;
  box-shadow: none !important;
  font-size: 15px;
  line-height: 1.6;
}

/* 待发送附件 */
.pending-files {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 8px;
}
.pending-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 240px;
  padding: 5px 10px;
  border: 1px solid var(--app-border);
  border-radius: 10px;
  background: #fafafa;
  font-size: 12.5px;
  color: var(--app-text-1);
}
.pending-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.pending-status {
  color: var(--app-text-3);
}
.pending-ok {
  color: #4caf50;
}
.pending-error {
  color: #f56c6c;
}
.pending-remove {
  color: var(--app-text-3);
  cursor: pointer;
  flex-shrink: 0;
}
.pending-remove:hover {
  color: var(--app-text-1);
}

.input-bar {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-top: 4px;
}
.input-left {
  display: flex;
  align-items: center;
  gap: 10px;
}
.attach-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border: none;
  border-radius: 8px;
  background: transparent;
  color: var(--app-text-2);
  cursor: pointer;
  transition: background 0.12s ease, color 0.12s ease;
}
.attach-btn:hover {
  background: var(--app-hover);
  color: var(--app-text-1);
}
.input-hint {
  font-size: 12px;
  color: var(--app-text-3);
  user-select: none;
}
.round-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  border: none;
  border-radius: 50%;
  background: var(--app-text-1);
  color: #fff;
  cursor: pointer;
  transition: background 0.12s ease, transform 0.05s ease;
}
.round-btn:hover {
  background: #2e2e2e;
}
.round-btn:active {
  transform: scale(0.92);
}
.round-btn:disabled {
  background: #e9e9e9;
  color: #b3b3b3;
  cursor: default;
}
.input-disclaimer {
  max-width: 760px;
  margin: 8px auto 0;
  text-align: center;
  font-size: 12px;
  color: var(--app-text-3);
  user-select: none;
}

@keyframes msg-in {
  from {
    opacity: 0;
    transform: translateY(6px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}
@keyframes caret-blink {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0;
  }
}
@keyframes bounce {
  0%,
  80%,
  100% {
    transform: translateY(0);
    opacity: 0.5;
  }
  40% {
    transform: translateY(-4px);
    opacity: 1;
  }
}
</style>

<style>
/* agent 选择器下拉（teleport 到 body，scoped 够不着，走全局样式） */
.agent-menu {
  min-width: 260px;
}
.agent-menu .agent-menu-head {
  padding: 8px 14px 4px;
  font-size: 11.5px;
  font-weight: 600;
  letter-spacing: 0.05em;
  color: var(--app-text-3, #999);
}
.agent-menu .agent-menu-empty {
  padding: 10px 14px 12px;
  font-size: 12.5px;
  color: var(--app-text-3, #999);
}
.agent-menu .el-dropdown-menu__item {
  padding: 6px 10px;
  line-height: 1.4;
}
.agent-menu .agent-opt {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.agent-menu .agent-opt-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border-radius: 8px;
  background: var(--app-hover, #f0f0f0);
  color: var(--app-text-1, #333);
  font-size: 12px;
  font-weight: 600;
  flex-shrink: 0;
}
.agent-menu .agent-opt-badge.default {
  color: var(--app-text-3, #999);
}
.agent-menu .agent-opt-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}
.agent-menu .agent-opt-name {
  font-size: 13px;
  color: var(--app-text-1, #333);
}
.agent-menu .agent-opt-desc {
  font-size: 11.5px;
  color: var(--app-text-3, #999);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.agent-menu .agent-opt-check {
  color: var(--el-color-primary, #409eff);
  flex-shrink: 0;
}
</style>
