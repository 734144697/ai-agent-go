<template>
  <PageShell :title="kb?.name || '知识库'" :subtitle="kb?.description">
    <template #actions>
      <el-button @click="openShare(kbId)">
        <el-icon style="margin-right: 4px"><Share /></el-icon>共享
      </el-button>
      <el-button type="primary" :disabled="!kb" @click="uploadInput.click()">
        <el-icon style="margin-right: 4px"><Upload /></el-icon>上传文档
      </el-button>
    </template>

    <input
      ref="uploadInput"
      type="file"
      multiple
      hidden
      accept=".pdf,.docx,.pptx,.xlsx,.txt,.md,.csv,.png,.jpg,.jpeg,.webp"
      @change="onFilesChosen"
    />

    <div class="kb-detail">
      <!-- 左：文档列表 -->
      <div class="doc-panel">
        <div class="panel-head">
          <h3>文档</h3>
          <el-button link size="small" @click="addTextVisible = true">+ 粘贴文本</el-button>
        </div>
        <div
          class="dropzone"
          :class="{ dragging }"
          @dragover.prevent="dragging = true"
          @dragleave="dragging = false"
          @drop.prevent="onDrop"
          @click="uploadInput.click()"
        >
          <el-icon :size="18"><Upload /></el-icon>
          <span>拖拽文件到这里，或点击上传（自动解析入库）</span>
        </div>
        <div class="doc-list" v-loading="docsLoading">
          <div
            v-for="d in docs"
            :key="d.id"
            class="doc-item"
            :class="{ active: String(d.id) === activeDocId }"
            @click="openDoc(d.id)"
          >
            <el-icon :size="15" class="doc-icon"><Document /></el-icon>
            <div class="doc-info">
              <span class="doc-name">{{ d.name }}</span>
              <span class="doc-meta">
                {{ sizeText(d.fileSize) }}
                <template v-if="d.status === 'ready'"> · {{ d.chunkCount }} 切片 · {{ d.tokenCount }} tokens</template>
              </span>
            </div>
            <span class="doc-status">
              <el-tag v-if="d.status === 'ready'" type="success" size="small" effect="plain">已就绪</el-tag>
              <el-tag v-else-if="d.status === 'processing'" size="small" effect="plain" class="blink">解析中</el-tag>
              <el-tag v-else-if="d.status === 'pending'" size="small" effect="plain">排队中</el-tag>
              <el-tooltip v-else :content="d.error || '解析失败'" placement="top">
                <el-tag type="danger" size="small" effect="plain">失败</el-tag>
              </el-tooltip>
            </span>
            <el-dropdown class="doc-ops" trigger="click" @command="(cmd) => docCommand(cmd, d)">
              <span class="more-btn" @click.stop><el-icon :size="15"><MoreFilled /></el-icon></span>
              <template #dropdown>
                <el-dropdown-menu>
                  <el-dropdown-item command="reparse" :disabled="d.status === 'processing'">重新解析</el-dropdown-item>
                  <el-dropdown-item command="delete" divided>删除</el-dropdown-item>
                </el-dropdown-menu>
              </template>
            </el-dropdown>
          </div>
          <div v-if="!docsLoading && !docs.length" class="doc-empty">还没有文档</div>
        </div>
      </div>

      <!-- 右：切片 / 检索测试 -->
      <div class="content-panel">
        <el-tabs v-model="tab" class="content-tabs">
          <el-tab-pane label="切片" name="chunks">
            <div v-if="activeDoc" class="chunk-doc-head">
              「{{ activeDoc.name }}」共 {{ chunks.length }} 个切片
            </div>
            <div class="chunk-list">
              <div v-for="c in chunks" :key="c.id" class="chunk-card">
                <div class="chunk-head">
                  <el-tag size="small" effect="plain" :type="chunkTagType(c.chunkType)">
                    {{ chunkTypeLabel(c.chunkType) }}
                  </el-tag>
                  <span class="chunk-meta">#{{ c.seq }}<template v-if="c.page"> · 第 {{ c.page }} 页</template> · {{ c.tokenCount }} tk</span>
                </div>
                <!-- 图片切片：描述 + 原件 -->
                <div v-if="c.chunkType === 'image' && c.imageFileId" class="chunk-image">
                  <img :src="fileUrl(c.imageFileId)" loading="lazy" @click="previewImage(c)" />
                </div>
                <pre class="chunk-content">{{ c.content }}</pre>
              </div>
              <div v-if="!activeDoc" class="chunk-placeholder">左侧选择一个文档查看切片</div>
              <div v-else-if="!chunks.length" class="chunk-placeholder">暂无切片（文档可能还在解析）</div>
            </div>
          </el-tab-pane>

          <el-tab-pane label="检索测试" name="retrieve">
            <div class="retrieve-box">
              <el-input
                v-model="retrieveQuery"
                placeholder="输入查询内容，回车检索"
                clearable
                @keyup.enter="doRetrieve"
              >
                <template #append>
                  <el-button :loading="retrieving" @click="doRetrieve">检索</el-button>
                </template>
              </el-input>
            </div>
            <div class="hit-list">
              <div v-for="(h, i) in hits" :key="h.chunkId" class="chunk-card">
                <div class="chunk-head">
                  <span class="hit-rank">#{{ i + 1 }}</span>
                  <el-tag size="small" effect="plain" :type="chunkTagType(h.chunkType)">
                    {{ chunkTypeLabel(h.chunkType) }}
                  </el-tag>
                  <span class="chunk-meta">{{ h.docName }}<template v-if="h.page"> · 第 {{ h.page }} 页</template></span>
                  <span class="hit-score">{{ (h.score * 100).toFixed(1) }} 分</span>
                </div>
                <div v-if="h.chunkType === 'image' && h.imageFileId" class="chunk-image">
                  <img :src="fileUrl(h.imageFileId)" loading="lazy" @click="previewImage(h)" />
                </div>
                <pre class="chunk-content">{{ h.content }}</pre>
              </div>
              <div v-if="retrieved && !hits.length" class="chunk-placeholder">没有命中内容</div>
              <div v-if="!retrieved && !hits.length" class="chunk-placeholder">
                输入问题测试知识库检索效果；命中图片切片会同时展示图片原件
              </div>
            </div>
          </el-tab-pane>
        </el-tabs>
      </div>
    </div>

    <!-- 粘贴文本 -->
    <el-dialog v-model="addTextVisible" title="添加文本知识" width="560px">
      <el-form label-position="top">
        <el-form-item label="标题">
          <el-input v-model="textForm.name" placeholder="留空自动取首行" maxlength="200" />
        </el-form-item>
        <el-form-item label="内容" required>
          <el-input v-model="textForm.content" type="textarea" :rows="10" placeholder="支持 markdown" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="addTextVisible = false">取消</el-button>
        <el-button type="primary" :loading="textForm.saving" @click="saveText">添加并入库</el-button>
      </template>
    </el-dialog>

    <el-image-viewer v-if="viewerVisible" :url-list="[viewerUrl]" @close="viewerVisible = false" />

    <ShareDialog v-model="share.visible" resource-type="kb" :resource-id="share.id" />
  </PageShell>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Document, MoreFilled, Share, Upload } from '@element-plus/icons-vue'
import { useRoute } from 'vue-router'
import PageShell from '@/components/PageShell.vue'
import ShareDialog from '@/components/ShareDialog.vue'
import { fileUrl } from '@/utils/files'
import {
  addKbTextDoc, deleteKbDoc, getKbDoc, listKbs, listKbDocs, reparseKbDoc, retrieveKb, uploadKbDoc,
} from '@/api/kb'

const route = useRoute()
const kbId = route.params.id
const share = reactive({ visible: false, id: '' })

function openShare(id) {
  share.id = String(id)
  share.visible = true
}
const uploadInput = ref()

const kb = ref(null)
const docs = ref([])
const docsLoading = ref(false)
const activeDocId = ref('')
const chunks = ref([])
const tab = ref('chunks')
const dragging = ref(false)

// 检索测试
const retrieveQuery = ref('')
const retrieving = ref(false)
const hits = ref([])
const retrieved = ref(false)

// 文本知识
const addTextVisible = ref(false)
const textForm = reactive({ name: '', content: '', saving: false })

// 图片预览
const viewerVisible = ref(false)
const viewerUrl = ref('')

const activeDoc = computed(() => docs.value.find((d) => String(d.id) === activeDocId.value))

let pollTimer = null

onMounted(async () => {
  // 头部信息从列表里带出（避免增加单个查询接口）
  try {
    const list = (await listKbs()) || []
    kb.value = list.find((x) => String(x.id) === String(kbId)) || null
  } catch { /* 列表失败不影响详情主流程 */ }
  await loadDocs()
  startPolling()
})

onBeforeUnmount(() => stopPolling())

// 有解析中/排队中文档时轮询刷新状态
function startPolling() {
  stopPolling()
  pollTimer = setInterval(async () => {
    const busy = docs.value.some((d) => d.status === 'processing' || d.status === 'pending')
    if (!busy) return
    await loadDocs(true)
  }, 2500)
}

function stopPolling() {
  if (pollTimer) clearInterval(pollTimer)
  pollTimer = null
}

async function loadDocs(silent) {
  if (!silent) docsLoading.value = true
  try {
    docs.value = (await listKbDocs(kbId)) || []
    const stillBusy = docs.value.some((d) => d.status === 'processing' || d.status === 'pending')
    if (!stillBusy) stopPolling()
  } catch (err) {
    if (!silent) console.warn('[kb] 文档列表加载失败', err)
  } finally {
    docsLoading.value = false
  }
}

async function openDoc(id) {
  activeDocId.value = String(id)
  tab.value = 'chunks'
  await loadChunks()
}

async function loadChunks() {
  if (!activeDocId.value) return
  try {
    const res = await getKbDoc(kbId, activeDocId.value)
    chunks.value = res?.chunks || []
  } catch {
    chunks.value = []
  }
}

// ---------- 上传 ----------

async function uploadFiles(files) {
  const arr = Array.from(files || [])
  for (const f of arr) {
    try {
      await uploadKbDoc(kbId, f)
      ElMessage.success(`「${f.name}」已上传，开始解析`)
      startPolling()
    } catch (err) {
      console.warn('[kb] 上传失败', err)
    }
  }
  await loadDocs()
}

function onFilesChosen(e) {
  uploadFiles(e.target.files)
  e.target.value = ''
}

function onDrop(e) {
  dragging.value = false
  uploadFiles(e.dataTransfer?.files)
}

async function docCommand(cmd, d) {
  if (cmd === 'reparse') {
    await reparseKbDoc(kbId, d.id)
    ElMessage.success('已重新入队解析')
    startPolling()
    await loadDocs()
  } else if (cmd === 'delete') {
    try {
      await ElMessageBox.confirm(`确定删除文档「${d.name}」吗？切片与向量会一并清理。`, '删除文档', {
        confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning',
      })
    } catch {
      return
    }
    await deleteKbDoc(kbId, d.id)
    if (String(d.id) === activeDocId.value) {
      activeDocId.value = ''
      chunks.value = []
    }
    ElMessage.success('已删除')
    await loadDocs()
  }
}

async function saveText() {
  if (!textForm.content.trim()) {
    ElMessage.warning('内容不能为空')
    return
  }
  textForm.saving = true
  try {
    await addKbTextDoc(kbId, { name: textForm.name, content: textForm.content })
    addTextVisible.value = false
    textForm.name = ''
    textForm.content = ''
    ElMessage.success('已添加，开始解析')
    startPolling()
    await loadDocs()
  } finally {
    textForm.saving = false
  }
}

// ---------- 检索 ----------

async function doRetrieve() {
  if (!retrieveQuery.value.trim()) return
  retrieving.value = true
  try {
    hits.value = (await retrieveKb(kbId, { query: retrieveQuery.value.trim() })) || []
    retrieved.value = true
    if (activeDocId.value === '') tab.value = 'retrieve'
  } finally {
    retrieving.value = false
  }
}

// ---------- 展示 ----------

function chunkTypeLabel(t) {
  return { text: '文本', table: '表格', image: '图片' }[t] || t
}

function chunkTagType(t) {
  return { text: '', table: 'warning', image: 'success' }[t] || 'info'
}

function sizeText(n) {
  if (!n) return '-'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${(n / 1024 / 1024).toFixed(1)} MB`
}

function previewImage(c) {
  viewerUrl.value = fileUrl(c.imageFileId)
  viewerVisible.value = true
}
</script>

<style scoped>
.kb-detail {
  display: flex;
  gap: 16px;
  height: 100%;
  min-height: 0;
}

/* 左：文档面板 */
.doc-panel {
  width: 340px;
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.panel-head h3 {
  margin: 0;
  font-size: 14px;
  color: var(--app-text-1);
}
.dropzone {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 14px;
  border: 1.5px dashed var(--app-border);
  border-radius: 10px;
  color: var(--app-text-3);
  font-size: 12.5px;
  cursor: pointer;
  transition: border-color 0.15s, background 0.15s;
  background: var(--app-bg);
}
.dropzone:hover,
.dropzone.dragging {
  border-color: var(--app-text-2);
  background: var(--app-hover);
}
.doc-list {
  flex: 1;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.doc-item {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 10px;
  border-radius: 10px;
  cursor: pointer;
  border: 1px solid transparent;
}
.doc-item:hover {
  background: var(--app-hover);
}
.doc-item.active {
  background: var(--app-active);
}
.doc-icon {
  color: var(--app-text-3);
  flex-shrink: 0;
}
.doc-info {
  flex: 1;
  min-width: 0;
}
.doc-name {
  display: block;
  font-size: 13px;
  color: var(--app-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.doc-meta {
  display: block;
  margin-top: 2px;
  font-size: 11.5px;
  color: var(--app-text-3);
}
.doc-status {
  flex-shrink: 0;
}
.doc-ops {
  flex-shrink: 0;
  opacity: 0;
}
.doc-item:hover .doc-ops {
  opacity: 1;
}
.more-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border-radius: 6px;
  color: var(--app-text-3);
}
.more-btn:hover {
  background: rgba(0, 0, 0, 0.08);
}
.doc-empty {
  padding: 30px 0;
  text-align: center;
  color: var(--app-text-3);
  font-size: 13px;
}
.blink {
  animation: blink 1.2s infinite;
}
@keyframes blink {
  50% { opacity: 0.45; }
}

/* 右：内容面板 */
.content-panel {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
.content-tabs {
  height: 100%;
  display: flex;
  flex-direction: column;
}
.content-tabs :deep(.el-tabs__content) {
  flex: 1;
  overflow: hidden;
}
.content-tabs :deep(.el-tab-pane) {
  height: 100%;
  overflow-y: auto;
}
.chunk-doc-head {
  margin-bottom: 10px;
  font-size: 13px;
  color: var(--app-text-3);
}
.chunk-list,
.hit-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding-bottom: 20px;
}
.chunk-card {
  border: 1px solid var(--app-border);
  border-radius: 10px;
  padding: 12px 14px;
}
.chunk-head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
}
.chunk-meta {
  font-size: 12px;
  color: var(--app-text-3);
}
.chunk-content {
  margin: 0;
  font-family: inherit;
  font-size: 13px;
  line-height: 1.7;
  color: var(--app-text-1);
  white-space: pre-wrap;
  word-break: break-word;
  max-height: 260px;
  overflow-y: auto;
}
.chunk-image {
  margin: 8px 0;
}
.chunk-image img {
  max-width: 320px;
  max-height: 200px;
  border-radius: 8px;
  border: 1px solid var(--app-border);
  cursor: zoom-in;
  display: block;
}
.chunk-placeholder {
  padding: 40px 0;
  text-align: center;
  color: var(--app-text-3);
  font-size: 13px;
}
.retrieve-box {
  margin-bottom: 14px;
}
.hit-rank {
  font-size: 12px;
  color: var(--app-text-1);
  font-weight: 600;
}
.hit-score {
  margin-left: auto;
  font-size: 12px;
  color: var(--app-text-2);
  font-variant-numeric: tabular-nums;
}
</style>
