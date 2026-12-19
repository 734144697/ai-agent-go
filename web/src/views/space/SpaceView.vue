<template>
  <PageShell title="个人空间" subtitle="记忆、知识与文件都只属于你">
    <div class="space-tabs">
      <el-tabs v-model="activeTab" class="space-tabs-inner">
        <!-- ==================== 个人记忆 ==================== -->
        <el-tab-pane label="个人记忆" name="memory">
          <div class="tab-body" v-loading="memoryLoading">
            <div class="panel memory-intro">
              <div class="memory-intro-left">
                <span class="panel-icon"><el-icon :size="16"><MagicStick /></el-icon></span>
                <div>
                  <p class="intro-title">自动记忆</p>
                  <p class="intro-sub">开启后，AI 会在对话中自动沉淀值得长期记住的信息（偏好、事实、约定）；你随时可以在这里编辑。</p>
                </div>
              </div>
              <el-switch
                :model-value="memory.enabled"
                :loading="memorySwitching"
                @change="handleMemorySwitch"
              />
            </div>

            <div class="panel memory-content">
              <div class="panel-head">
                <span class="panel-title">记忆内容</span>
                <div class="panel-actions">
                  <template v-if="memoryEditing">
                    <el-button size="small" :disabled="!memoryDirty" @click="cancelMemoryEdit">放弃修改</el-button>
                    <el-button size="small" type="primary" :loading="memorySaving" :disabled="!memoryDirty" @click="saveMemory">
                      保存
                    </el-button>
                  </template>
                  <el-button v-else size="small" @click="startMemoryEdit">
                    <el-icon :size="13"><EditPen /></el-icon>&nbsp;编辑
                  </el-button>
                </div>
              </div>

              <!-- 编辑态：markdown 源码 -->
              <textarea
                v-if="memoryEditing"
                v-model="memoryDraft"
                class="memory-editor"
                spellcheck="false"
                placeholder="用 markdown 记录关于你的长期信息，AI 对话时会参考这些内容（每行一条更利于检索）"
              />
              <!-- 预览态：markdown 渲染 -->
              <div v-else class="memory-preview">
                <XMarkdown v-if="memory.content" :markdown="memory.content" />
                <div v-else class="empty-hint">
                  <el-icon :size="22"><MagicStick /></el-icon>
                  <p>还没有记忆内容</p>
                  <p class="sub">开启自动记忆后和 AI 聊聊，或点右上角「编辑」手动添加</p>
                </div>
              </div>
            </div>
          </div>
        </el-tab-pane>

        <!-- ==================== 个人知识 ==================== -->
        <el-tab-pane label="个人知识" name="knowledge">
          <div class="tab-body">
            <div
              class="dropzone"
              :class="{ dragging }"
              @dragover.prevent="dragging = true"
              @dragleave="dragging = false"
              @drop.prevent="onKnowledgeDrop"
              @click="knowledgeInput.click()"
            >
              <el-icon :size="18"><Upload /></el-icon>
              <span>拖拽文件到这里，或点击上传（自动解析，对话中 AI 会自动检索）</span>
              <span class="dropzone-sub">支持 pdf / docx / pptx / xlsx / txt / md / csv / 图片，单个 ≤ 100MB</span>
            </div>
            <input ref="knowledgeInput" type="file" multiple hidden accept=".pdf,.docx,.pptx,.xlsx,.txt,.md,.csv,.png,.jpg,.jpeg,.webp" @change="onKnowledgeSelect" />

            <div v-loading="docsLoading" class="doc-list panel">
              <div class="empty-hint" v-if="!docs.length && !docsLoading">
                <el-icon :size="22"><Collection /></el-icon>
                <p>还没有上传知识文档</p>
                <p class="sub">上传你的私有资料，AI 在对话中需要时会自动检索引用</p>
              </div>
              <div v-for="d in docs" :key="d.id" class="doc-row">
                <el-icon class="doc-icon" :size="15"><Document /></el-icon>
                <div class="doc-main">
                  <span class="doc-name" :title="d.name">{{ d.name }}</span>
                  <span class="doc-meta">
                    {{ formatSize(d.fileSize) }}
                    <template v-if="d.status === 'ready' && d.chunkCount"> · {{ d.chunkCount }} 片段</template>
                    <template v-if="d.status === 'ready' && d.tokenCount"> · {{ d.tokenCount }} tokens</template>
                  </span>
                </div>
                <el-tooltip :disabled="!d.error" :content="d.error" placement="top">
                  <el-tag
                    class="doc-status"
                    :type="docStatusType(d.status)"
                    size="small"
                    effect="light"
                  >
                    <el-icon v-if="d.status === 'pending' || d.status === 'processing'" class="spin-icon" :size="11"><Loading /></el-icon>
                    {{ docStatusText(d.status) }}
                  </el-tag>
                </el-tooltip>
                <span class="doc-time">{{ formatTime(d.updatedAt) }}</span>
                <div class="doc-actions">
                  <el-button v-if="d.status === 'failed'" link size="small" @click="reparseDoc(d)">重试</el-button>
                  <el-button v-if="d.fileId" link size="small" @click="downloadDoc(d)">下载</el-button>
                  <el-button link size="small" class="danger-btn" @click="removeDoc(d)">删除</el-button>
                </div>
              </div>
            </div>
          </div>
        </el-tab-pane>

        <!-- ==================== 文件夹 ==================== -->
        <el-tab-pane label="文件夹" name="files">
          <div class="tab-body">
            <div class="files-toolbar">
              <div class="purpose-filter">
                <button
                  v-for="f in purposeFilters"
                  :key="f.value"
                  class="filter-chip"
                  :class="{ active: purpose === f.value }"
                  type="button"
                  @click="switchPurpose(f.value)"
                >
                  {{ f.label }}
                </button>
              </div>
              <div class="toolbar-right">
                <el-button size="small" @click="fileInputSpace.click()">
                  <el-icon :size="13"><Upload /></el-icon>&nbsp;上传文件
                </el-button>
              </div>
            </div>
            <input ref="fileInputSpace" type="file" multiple hidden @change="onFileSelect" />

            <div class="panel file-table" v-loading="filesLoading">
              <div class="empty-hint" v-if="!files.items.length && !filesLoading">
                <el-icon :size="22"><FolderOpened /></el-icon>
                <p>这里还是空的</p>
                <p class="sub">聊天中上传的附件、AI 生成的文件和个人上传都会出现在这里</p>
              </div>
              <div v-for="f in files.items" :key="f.id" class="doc-row">
                <el-icon class="doc-icon" :size="15"><Document /></el-icon>
                <div class="doc-main">
                  <span class="doc-name" :title="f.name">{{ f.name }}</span>
                  <span class="doc-meta">{{ formatSize(f.size) }} · {{ formatTime(f.createdAt) }}</span>
                </div>
                <el-tag class="doc-status" :type="purposeTagType(f.purpose)" size="small" effect="light">
                  {{ purposeText(f.purpose) }}
                </el-tag>
                <div class="doc-actions">
                  <el-button link size="small" @click="openFilePreview(f)">预览</el-button>
                  <el-button link size="small" @click="downloadSpaceFile(f)">下载</el-button>
                  <el-button link size="small" @click="renameSpaceFile(f)">重命名</el-button>
                  <el-button link size="small" class="danger-btn" @click="removeSpaceFile(f)">删除</el-button>
                </div>
              </div>
            </div>

            <div class="pager" v-if="files.total > files.size">
              <el-pagination
                layout="prev, pager, next"
                :total="files.total"
                :page-size="files.size"
                :current-page="files.page"
                background
                small
                @current-change="loadFiles"
              />
            </div>
          </div>
        </el-tab-pane>
      </el-tabs>
    </div>

    <!-- 文件预览弹窗（复用聊天页组件） -->
    <FilePreviewDialog v-model="previewVisible" :file="previewFile" />
  </PageShell>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  Collection,
  Document,
  EditPen,
  FolderOpened,
  Loading,
  MagicStick,
  Upload,
} from '@element-plus/icons-vue'
import { XMarkdown } from 'vue-element-plus-x'
import PageShell from '@/components/PageShell.vue'
import FilePreviewDialog from '@/components/FilePreviewDialog.vue'
import { deleteKbDoc, reparseKbDoc, uploadKbDoc } from '@/api/kb'
import { getMemory, saveMemory as saveMemoryApi, setMemoryEnabled, getPersonalKb, listFiles, renameFile, deleteFile, uploadSpaceFile } from '@/api/space'
import { fileDownloadUrl, formatSize } from '@/utils/files'

const activeTab = ref('memory')

function formatTime(ms) {
  if (!ms) return ''
  const d = new Date(ms)
  const pad = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

/* ==================== 个人记忆 ==================== */

const memory = reactive({ enabled: true, content: '' })
const memoryLoading = ref(false)
const memorySwitching = ref(false)
const memoryEditing = ref(false)
const memoryDraft = ref('')
const memorySaving = ref(false)

const memoryDirty = computed(() => memoryDraft.value !== memory.content)

async function loadMemory() {
  memoryLoading.value = true
  try {
    const data = await getMemory()
    memory.enabled = !!data?.enabled
    memory.content = data?.content || ''
  } catch (err) {
    console.warn('[space] 加载记忆失败', err)
  } finally {
    memoryLoading.value = false
  }
}

async function handleMemorySwitch(val) {
  memorySwitching.value = true
  try {
    await setMemoryEnabled(val)
    memory.enabled = val
    ElMessage.success(val ? '已开启自动记忆' : '已关闭自动记忆')
  } catch (err) {
    console.warn('[space] 切换记忆开关失败', err)
  } finally {
    memorySwitching.value = false
  }
}

function startMemoryEdit() {
  memoryDraft.value = memory.content
  memoryEditing.value = true
}

function cancelMemoryEdit() {
  memoryDraft.value = memory.content
  memoryEditing.value = false
}

async function saveMemory() {
  memorySaving.value = true
  try {
    await saveMemoryApi(memoryDraft.value)
    memory.content = memoryDraft.value
    memoryEditing.value = false
    ElMessage.success('记忆已保存')
  } catch (err) {
    console.warn('[space] 保存记忆失败', err)
  } finally {
    memorySaving.value = false
  }
}

/* ==================== 个人知识 ==================== */

const kbId = ref('')
const docs = ref([])
const docsLoading = ref(false)
const dragging = ref(false)
const knowledgeInput = ref(null)
let pollTimer = null

async function loadKnowledge() {
  docsLoading.value = true
  try {
    const data = await getPersonalKb()
    kbId.value = String(data?.kbId || '')
    docs.value = data?.docs || []
  } catch (err) {
    console.warn('[space] 加载个人知识失败', err)
  } finally {
    docsLoading.value = false
  }
}

async function uploadKnowledgeFiles(files) {
  if (!kbId.value) await loadKnowledge()
  if (!kbId.value) return
  for (const f of files) {
    try {
      await uploadKbDoc(kbId.value, f)
      ElMessage.success(`「${f.name}」已上传，开始解析`)
    } catch (err) {
      console.warn('[space] 上传知识文档失败', f.name, err)
    }
  }
  await loadKnowledge()
  startPolling()
}

function onKnowledgeDrop(e) {
  dragging.value = false
  uploadKnowledgeFiles([...(e.dataTransfer?.files || [])])
}

function onKnowledgeSelect(e) {
  uploadKnowledgeFiles([...e.target.files])
  e.target.value = ''
}

// 有解析中/排队中文档时轮询刷新状态
function startPolling() {
  stopPolling()
  pollTimer = setInterval(async () => {
    const busy = docs.value.some((d) => d.status === 'processing' || d.status === 'pending')
    if (!busy) {
      stopPolling()
      return
    }
    try {
      const data = await getPersonalKb()
      docs.value = data?.docs || []
    } catch { /* 静默重试 */ }
  }, 2500)
}

function stopPolling() {
  if (pollTimer) clearInterval(pollTimer)
  pollTimer = null
}

function docStatusType(s) {
  return { pending: 'warning', processing: 'warning', ready: 'success', failed: 'danger' }[s] || 'info'
}

function docStatusText(s) {
  return { pending: '排队中', processing: '解析中', ready: '已就绪', failed: '失败' }[s] || s
}

async function reparseDoc(d) {
  try {
    await reparseKbDoc(kbId.value, d.id)
    ElMessage.success('已重新开始解析')
    await loadKnowledge()
    startPolling()
  } catch (err) {
    console.warn('[space] 重解析失败', err)
  }
}

function downloadDoc(d) {
  window.open(fileDownloadUrl(d.fileId), '_blank')
}

async function removeDoc(d) {
  try {
    await ElMessageBox.confirm(`确定删除「${d.name}」吗？解析出的知识将一并移除。`, '删除文档', {
      confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning',
    })
  } catch {
    return
  }
  try {
    await deleteKbDoc(kbId.value, d.id)
    ElMessage.success('文档已删除')
    await loadKnowledge()
  } catch (err) {
    console.warn('[space] 删除文档失败', err)
  }
}

/* ==================== 文件夹 ==================== */

const purposeFilters = [
  { label: '全部', value: '' },
  { label: '我上传的', value: 'uploaded' },
  { label: 'AI 生成', value: 'artifact' },
]
const purpose = ref('')
const files = reactive({ items: [], total: 0, page: 1, size: 20 })
const filesLoading = ref(false)
const fileInputSpace = ref(null)
const previewVisible = ref(false)
const previewFile = ref(null)

async function loadFiles(page = files.page) {
  filesLoading.value = true
  try {
    const params = { page, size: files.size }
    if (purpose.value) params.purpose = purpose.value
    const data = await listFiles(params)
    files.items = data?.items || []
    files.total = data?.total || 0
    files.page = page
  } catch (err) {
    console.warn('[space] 加载文件列表失败', err)
  } finally {
    filesLoading.value = false
  }
}

function switchPurpose(val) {
  if (purpose.value === val) return
  purpose.value = val
  loadFiles(1)
}

async function onFileSelect(e) {
  const list = [...e.target.files]
  e.target.value = ''
  for (const f of list) {
    try {
      await uploadSpaceFile(f)
      ElMessage.success(`「${f.name}」已上传`)
    } catch (err) {
      console.warn('[space] 上传文件失败', f.name, err)
    }
  }
  await loadFiles(1)
}

function purposeText(p) {
  return { chat: '聊天附件', artifact: 'AI 生成', other: '上传' }[p] || p
}

function purposeTagType(p) {
  return { chat: 'info', artifact: 'success', other: 'warning' }[p] || 'info'
}

function openFilePreview(f) {
  previewFile.value = { fileId: f.id, name: f.name, size: f.size, mime: f.mime }
  previewVisible.value = true
}

function downloadSpaceFile(f) {
  window.open(fileDownloadUrl(f.id), '_blank')
}

async function renameSpaceFile(f) {
  let name
  try {
    const res = await ElMessageBox.prompt('新的文件名', '重命名', {
      inputValue: f.name,
      confirmButtonText: '保存',
      cancelButtonText: '取消',
      inputPattern: /\S/,
      inputErrorMessage: '文件名不能为空',
    })
    name = res.value.trim()
  } catch {
    return
  }
  try {
    await renameFile(f.id, name)
    f.name = name
    ElMessage.success('已重命名')
  } catch (err) {
    console.warn('[space] 重命名失败', err)
  }
}

async function removeSpaceFile(f) {
  try {
    await ElMessageBox.confirm(`确定删除「${f.name}」吗？`, '删除文件', {
      confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning',
    })
  } catch {
    return
  }
  try {
    await deleteFile(f.id)
    ElMessage.success('文件已删除')
    await loadFiles()
  } catch (err) {
    console.warn('[space] 删除文件失败', err)
  }
}

/* ==================== 生命周期 ==================== */

onMounted(() => {
  loadMemory()
  loadKnowledge()
  loadFiles(1)
})

onBeforeUnmount(stopPolling)

// 记忆编辑有未保存改动时，离开页面先确认（tab 内切换同样拦截）
function guardMemoryDirty() {
  return new Promise((resolve) => {
    if (!memoryEditing.value || !memoryDirty.value) return resolve(true)
    ElMessageBox.confirm('记忆内容有未保存的修改，确定离开吗？', '未保存的修改', {
      confirmButtonText: '离开', cancelButtonText: '继续编辑', type: 'warning',
    })
      .then(() => resolve(true))
      .catch(() => resolve(false))
  })
}

onBeforeRouteLeave(async () => guardMemoryDirty())
</script>

<style scoped>
.space-tabs {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-height: 0;
}
.space-tabs-inner {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-height: 0;
}
.space-tabs-inner :deep(.el-tabs__header) {
  margin: 0;
  padding: 0 28px;
  border-bottom: 1px solid var(--app-border);
  background: #fff;
}
.space-tabs-inner :deep(.el-tabs__content) {
  flex: 1;
  overflow-y: auto;
  padding: 20px 28px 32px;
}
.space-tabs-inner :deep(.el-tab-pane) {
  max-width: 860px;
  margin: 0 auto;
}
.tab-body {
  display: flex;
  flex-direction: column;
  gap: 14px;
}

/* ---------- 通用面板 ---------- */
.panel {
  background: #fff;
  border: 1px solid var(--app-border);
  border-radius: 12px;
  padding: 16px 18px;
}
.panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 10px;
}
.panel-title {
  font-size: 14px;
  font-weight: 600;
  color: var(--app-text-1);
}
.panel-actions {
  display: flex;
  gap: 8px;
}

/* ---------- 个人记忆 ---------- */
.memory-intro {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
}
.memory-intro-left {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}
.panel-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  border-radius: 10px;
  background: var(--app-hover);
  color: var(--app-text-1);
  flex-shrink: 0;
}
.intro-title {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--app-text-1);
}
.intro-sub {
  margin: 2px 0 0;
  font-size: 12.5px;
  color: var(--app-text-3);
  line-height: 1.5;
}
.memory-editor {
  width: 100%;
  min-height: 320px;
  padding: 14px 16px;
  border: 1px solid var(--app-border);
  border-radius: 10px;
  background: #fafafa;
  font-family: ui-monospace, 'SF Mono', Menlo, Consolas, monospace;
  font-size: 13px;
  line-height: 1.7;
  color: var(--app-text-1);
  resize: vertical;
  outline: none;
  box-sizing: border-box;
}
.memory-editor:focus {
  border-color: #d0d0d0;
  background: #fff;
}
.memory-preview {
  min-height: 200px;
  font-size: 14px;
}
.memory-preview :deep(.markdown-body) {
  font-size: 14px !important;
  color: var(--app-text-1) !important;
  background: transparent !important;
}

/* ---------- 空态 ---------- */
.empty-hint {
  padding: 42px 0;
  text-align: center;
  color: var(--app-text-3);
  font-size: 13.5px;
}
.empty-hint .el-icon {
  display: block;
  margin: 0 auto 8px;
  color: #c4c4c4;
}
.empty-hint p {
  margin: 0;
}
.empty-hint .sub {
  margin-top: 4px;
  font-size: 12.5px;
  color: #b8b8b8;
}

/* ---------- 上传区（个人知识） ---------- */
.dropzone {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 26px 16px;
  border: 1.5px dashed #d4d4d4;
  border-radius: 12px;
  background: #fff;
  color: var(--app-text-3);
  font-size: 13.5px;
  cursor: pointer;
  transition: border-color 0.15s ease, color 0.15s ease, background 0.15s ease;
}
.dropzone:hover,
.dropzone.dragging {
  border-color: var(--app-text-1);
  color: var(--app-text-1);
  background: var(--app-hover);
}
.dropzone-sub {
  font-size: 12px;
  color: #b8b8b8;
}

/* ---------- 列表行（文档/文件通用） ---------- */
.doc-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-height: 80px;
  padding: 10px 12px;
}
.doc-row {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 10px;
  border-radius: 9px;
  transition: background 0.12s ease;
}
.doc-row:hover {
  background: var(--app-hover);
}
.doc-icon {
  color: var(--app-text-3);
  flex-shrink: 0;
}
.doc-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.doc-name {
  font-size: 13.5px;
  color: var(--app-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.doc-meta {
  font-size: 12px;
  color: var(--app-text-3);
}
.doc-status {
  flex-shrink: 0;
}
.doc-time {
  flex-shrink: 0;
  width: 110px;
  text-align: right;
  font-size: 12px;
  color: var(--app-text-3);
  font-variant-numeric: tabular-nums;
}
.doc-actions {
  flex-shrink: 0;
  display: flex;
  gap: 2px;
  opacity: 0;
  transition: opacity 0.12s ease;
}
.doc-row:hover .doc-actions {
  opacity: 1;
}
.danger-btn {
  color: #f56c6c;
}
.spin-icon {
  animation: spin 0.9s linear infinite;
  margin-right: 3px;
  vertical-align: -2px;
}
@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

/* ---------- 文件夹 ---------- */
.files-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}
.purpose-filter {
  display: flex;
  gap: 6px;
}
.filter-chip {
  padding: 6px 14px;
  border: 1px solid var(--app-border);
  border-radius: 999px;
  background: #fff;
  color: var(--app-text-2);
  font-size: 12.5px;
  cursor: pointer;
  transition: all 0.12s ease;
}
.filter-chip:hover {
  border-color: #d0d0d0;
  color: var(--app-text-1);
}
.filter-chip.active {
  background: var(--app-text-1);
  border-color: var(--app-text-1);
  color: #fff;
}
.pager {
  display: flex;
  justify-content: center;
  padding: 6px 0 0;
}
</style>
