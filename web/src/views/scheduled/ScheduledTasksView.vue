<template>
  <PageShell title="定时任务" subtitle="让助理或数字员工按周期自动执行；每次执行都是全新上下文">
    <template #actions>
      <el-button type="primary" @click="openCreate">
        <el-icon style="margin-right: 4px"><Plus /></el-icon>新建任务
      </el-button>
    </template>

    <div class="sched-wrap" v-loading="loading">
      <el-tabs v-model="tab">
        <!-- ======== 任务列表 ======== -->
        <el-tab-pane label="任务" name="tasks">
          <el-table :data="tasks" size="default">
            <el-table-column label="名称" min-width="150">
              <template #default="{ row }">
                <span class="t-name">{{ row.name }}</span>
                <el-tag v-if="row.createdVia === 'chat'" size="small" effect="plain" class="src-tag">聊天创建</el-tag>
              </template>
            </el-table-column>
            <el-table-column label="执行内容" min-width="220" show-overflow-tooltip>
              <template #default="{ row }">
                <span class="muted">{{ row.prompt }}</span>
              </template>
            </el-table-column>
            <el-table-column label="周期" min-width="150">
              <template #default="{ row }">
                <span class="t-cron">{{ cronDesc(row.cronExpr) }}</span>
              </template>
            </el-table-column>
            <el-table-column label="下次执行" width="150">
              <template #default="{ row }">
                <span v-if="row.status === 'active' && row.nextRunAt">{{ fmtTime(row.nextRunAt) }}</span>
                <span v-else class="muted">—</span>
              </template>
            </el-table-column>
            <el-table-column label="最近执行" width="130">
              <template #default="{ row }">
                <el-tag v-if="row.lastStatus === 'success'" type="success" size="small" effect="plain">成功</el-tag>
                <el-tooltip v-else-if="row.lastStatus === 'failed'" :content="row.lastError || '失败'" placement="top">
                  <el-tag type="danger" size="small" effect="plain">失败</el-tag>
                </el-tooltip>
                <el-tag v-else-if="row.lastStatus === 'running'" size="small" effect="plain">执行中</el-tag>
                <span v-else class="muted">未执行</span>
              </template>
            </el-table-column>
            <el-table-column label="状态" width="80">
              <template #default="{ row }">
                <el-tag :type="row.status === 'active' ? 'success' : 'info'" size="small" effect="plain">
                  {{ row.status === 'active' ? '启用' : '暂停' }}
                </el-tag>
              </template>
            </el-table-column>
            <el-table-column label="操作" width="250" fixed="right">
              <template #default="{ row }">
                <el-button link size="small" @click="openRuns(row)">记录</el-button>
                <el-button link size="small" type="success" @click="runNow(row)">试运行</el-button>
                <el-button v-if="row.status === 'active'" link size="small" type="warning" @click="toggle(row, 'paused')">暂停</el-button>
                <el-button v-else link size="small" type="success" @click="toggle(row, 'active')">恢复</el-button>
                <el-button link size="small" @click="openEdit(row)">编辑</el-button>
                <el-button link size="small" type="danger" @click="remove(row)">删除</el-button>
              </template>
            </el-table-column>
            <template #empty><el-empty description="暂无定时任务；可在聊天里让助理创建，或点右上角新建" :image-size="80" /></template>
          </el-table>
        </el-tab-pane>

        <!-- ======== 执行记录（集中一个界面） ======== -->
        <el-tab-pane :label="`执行记录${runsTotal ? ' (' + runsTotal + ')' : ''}`" name="runs">
          <div class="runs-filter">
            <el-select v-model="runsTaskFilter" placeholder="全部任务" clearable style="width: 220px" @change="loadRuns(1)">
              <el-option v-for="t in tasks" :key="t.id" :label="t.name" :value="t.id" />
            </el-select>
            <el-button link @click="loadRuns(1)"><el-icon><Refresh /></el-icon></el-button>
          </div>
          <el-table :data="runs" size="default">
            <el-table-column label="任务" min-width="140">
              <template #default="{ row }">
                <span class="t-name">{{ taskName(row.taskId) }}</span>
              </template>
            </el-table-column>
            <el-table-column label="触发" width="80">
              <template #default="{ row }">
                <el-tag :type="row.trigger === 'manual' ? 'warning' : 'info'" size="small" effect="plain">
                  {{ row.trigger === 'manual' ? '手动' : '定时' }}
                </el-tag>
              </template>
            </el-table-column>
            <el-table-column label="状态" width="90">
              <template #default="{ row }">
                <el-tag v-if="row.status === 'success'" type="success" size="small" effect="plain">成功</el-tag>
                <el-tag v-else-if="row.status === 'running'" size="small" effect="plain">执行中</el-tag>
                <el-tag v-else type="danger" size="small" effect="plain">失败</el-tag>
              </template>
            </el-table-column>
            <el-table-column label="输出摘要" min-width="260" show-overflow-tooltip>
              <template #default="{ row }">
                <span class="muted">{{ row.output ? row.output.slice(0, 120) : (row.error || '—') }}</span>
              </template>
            </el-table-column>
            <el-table-column label="耗时" width="90">
              <template #default="{ row }">{{ fmtDuration(row.durationMs) }}</template>
            </el-table-column>
            <el-table-column label="执行时间" width="160">
              <template #default="{ row }">{{ fmtTime(row.startedAt) }}</template>
            </el-table-column>
            <el-table-column label="操作" width="80" fixed="right">
              <template #default="{ row }">
                <el-button link size="small" @click="openRunDetail(row)">详情</el-button>
              </template>
            </el-table-column>
            <template #empty><el-empty description="暂无执行记录" :image-size="80" /></template>
          </el-table>
          <el-pagination
            v-if="runsTotal > runsPageSize"
            layout="prev, pager, next"
            :total="runsTotal"
            :page-size="runsPageSize"
            :current-page="runsPage"
            @current-change="loadRuns"
            style="margin-top: 14px; justify-content: flex-end"
          />
        </el-tab-pane>
      </el-tabs>
    </div>

    <!-- ======== 新建/编辑弹窗 ======== -->
    <el-dialog v-model="dialog.visible" :title="dialog.id ? '编辑定时任务' : '新建定时任务'" width="640px" destroy-on-close>
      <el-form label-position="top" :model="dialog">
        <el-form-item label="任务名称" required>
          <el-input v-model="dialog.name" maxlength="128" placeholder="如：每日早报" />
        </el-form-item>
        <el-form-item label="执行内容（每次以全新上下文运行，需完整自包含）" required>
          <el-input
            v-model="dialog.prompt"
            type="textarea"
            :rows="4"
            maxlength="8000"
            show-word-limit
            placeholder="如：汇总今天的科技新闻，输出 5 条标题加一句话摘要"
          />
        </el-form-item>
        <el-form-item label="执行者">
          <el-select v-model="dialog.agentId" style="width: 100%">
            <el-option label="助理（默认）" value="" />
            <el-option v-for="a in agents" :key="a.id" :label="a.name" :value="String(a.id)" />
          </el-select>
          <div class="form-hint">用所选助理/数字员工的模型、技能与提示词执行</div>
        </el-form-item>
        <el-form-item label="执行周期" required>
          <div class="cron-row">
            <el-input v-model="dialog.cronExpr" placeholder="cron：分 时 日 月 周" style="flex: 1" @input="debouncedPreview" />
            <el-select v-model="cronPreset" placeholder="常用模板" style="width: 160px" @change="applyPreset">
              <el-option v-for="p in presets" :key="p.label" :label="p.label" :value="p.expr" />
            </el-select>
          </div>
          <div v-if="preview" class="cron-preview" :class="{ ok: !previewError, bad: !!previewError }">
            <template v-if="!previewError">
              <div class="pv-desc">{{ preview.desc }}</div>
              <div class="pv-next">接下来：{{ preview.nextRuns.join('；') }}</div>
            </template>
            <template v-else>{{ previewError }}</template>
          </div>
        </el-form-item>
        <el-form-item label="时区">
          <el-select v-model="dialog.timezone" style="width: 220px">
            <el-option v-for="tz in timezones" :key="tz" :label="tz" :value="tz" />
          </el-select>
        </el-form-item>
        <el-form-item>
          <el-switch v-model="dialog.notify" active-text="执行完成后推送到已连接的通道（如微信）" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialog.visible = false">取消</el-button>
        <el-button type="primary" :loading="dialog.saving" @click="save">保存</el-button>
      </template>
    </el-dialog>

    <!-- ======== 执行详情弹窗 ======== -->
    <el-dialog v-model="detail.visible" title="执行详情" width="720px" destroy-on-close>
      <div v-if="detail.run" class="detail-head">
        <span class="t-name">{{ taskName(detail.run.taskId) }}</span>
        <el-tag :type="detail.run.status === 'success' ? 'success' : 'danger'" size="small" effect="plain">
          {{ detail.run.status === 'success' ? '成功' : detail.run.status === 'running' ? '执行中' : '失败' }}
        </el-tag>
        <span class="muted">{{ detail.run.trigger === 'manual' ? '手动试运行' : '定时执行' }} · {{ fmtTime(detail.run.startedAt) }} · {{ fmtDuration(detail.run.durationMs) }}</span>
      </div>
      <div v-if="detail.run && detail.run.error" class="detail-error">{{ detail.run.error }}</div>
      <div class="detail-body">
        <div v-for="m in detail.messages" :key="m.id" class="detail-msg">
          <div class="msg-role">{{ m.role === 'user' ? '任务指令' : '执行输出' }}</div>
          <XMarkdown v-if="m.content" :content="m.content" />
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
    </el-dialog>

    <FilePreviewDialog v-model="previewVisible" :file="previewFile" />
  </PageShell>
</template>

<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Plus, Refresh } from '@element-plus/icons-vue'
import PageShell from '@/components/PageShell.vue'
import FilePreviewDialog from '@/components/FilePreviewDialog.vue'
import { FilesCard, XMarkdown } from 'vue-element-plus-x'
import { fileTypeOf } from '@/utils/files'
import {
  listScheduledTasks, createScheduledTask, updateScheduledTask, deleteScheduledTask,
  setScheduledTaskStatus, runScheduledTaskNow, listScheduledRuns, getScheduledRun,
  previewScheduledCron,
} from '@/api/scheduled'
import { listPublishedAgents } from '@/api/agent'

/* ---------- 状态 ---------- */
const loading = ref(false)
const tab = ref('tasks')
const tasks = ref([])
const agents = ref([])

// 执行记录
const runs = ref([])
const runsTotal = ref(0)
const runsPage = ref(1)
const runsPageSize = 20
const runsTaskFilter = ref('')

// 弹窗表单
const dialog = reactive({
  visible: false, saving: false, id: null,
  name: '', prompt: '', cronExpr: '', timezone: 'Asia/Shanghai',
  agentId: '', notify: true,
})
const preview = ref(null)
const previewError = ref('')

// 详情弹窗
const detail = reactive({ visible: false, run: null, messages: [] })
const previewVisible = ref(false)
const previewFile = ref(null)

const taskName = (id) => tasks.value.find((t) => String(t.id) === String(id))?.name || `任务 ${id}`

// 常用周期模板（防误配：选了就填）
const presets = [
  { label: '每天 9:00', expr: '0 9 * * *' },
  { label: '每天 18:30', expr: '30 18 * * *' },
  { label: '工作日 9:00', expr: '0 9 * * 1-5' },
  { label: '每周一 9:00', expr: '0 9 * * 1' },
  { label: '每月 1 日 9:00', expr: '0 9 1 * *' },
  { label: '每小时', expr: '0 * * * *' },
  { label: '每 30 分钟', expr: '*/30 * * * *' },
]
const cronPreset = ref('')
const timezones = ['Asia/Shanghai', 'UTC', 'Asia/Tokyo', 'Asia/Singapore', 'Europe/London', 'America/New_York']

/* ---------- 加载 ---------- */
async function load() {
  loading.value = true
  try {
    const [t, a] = await Promise.all([listScheduledTasks(), listPublishedAgents()])
    tasks.value = t.items || []
    agents.value = a || []
    await loadRuns(1)
  } finally {
    loading.value = false
  }
}

async function loadRuns(page = 1) {
  runsPage.value = page
  const params = { page, pageSize: runsPageSize }
  if (runsTaskFilter.value) params.taskId = runsTaskFilter.value
  const r = await listScheduledRuns(params)
  runs.value = r.items || []
  runsTotal.value = r.total || 0
}

onMounted(load)

/* ---------- cron 预览（防误配） ---------- */
let previewTimer = null
function debouncedPreview() {
  clearTimeout(previewTimer)
  previewTimer = setTimeout(doPreview, 400)
}
async function doPreview() {
  preview.value = null
  previewError.value = ''
  if (!dialog.cronExpr.trim()) return
  try {
    preview.value = await previewScheduledCron(dialog.cronExpr, dialog.timezone)
  } catch (e) {
    previewError.value = e?.message || '表达式不正确'
  }
}
function applyPreset(expr) {
  if (!expr) return
  dialog.cronExpr = expr
  doPreview()
}
// 表格里周期列的轻量本地描述（不请求后端）
function cronDesc(expr) {
  const p = presets.find((x) => x.expr === expr)
  return p ? p.label : expr
}

/* ---------- 新建/编辑 ---------- */
function openCreate() {
  Object.assign(dialog, {
    visible: true, saving: false, id: null,
    name: '', prompt: '', cronExpr: '', timezone: 'Asia/Shanghai',
    agentId: '', notify: true,
  })
  preview.value = null
  previewError.value = ''
  cronPreset.value = ''
}
function openEdit(row) {
  Object.assign(dialog, {
    visible: true, saving: false, id: row.id,
    name: row.name, prompt: row.prompt, cronExpr: row.cronExpr,
    timezone: row.timezone || 'Asia/Shanghai',
    agentId: row.agentId ? String(row.agentId) : '',
    notify: row.notify !== false,
  })
  doPreview()
}
async function save() {
  if (!dialog.name.trim() || !dialog.prompt.trim() || !dialog.cronExpr.trim()) {
    ElMessage.warning('请填写名称、执行内容与执行周期')
    return
  }
  dialog.saving = true
  try {
    const payload = {
      name: dialog.name.trim(),
      prompt: dialog.prompt.trim(),
      cronExpr: dialog.cronExpr.trim(),
      timezone: dialog.timezone,
      agentId: dialog.id ? dialog.agentId : dialog.agentId || undefined, // 编辑时空=切回助理；新建时空=助理
      notify: dialog.notify,
    }
    if (dialog.id) await updateScheduledTask(dialog.id, payload)
    else await createScheduledTask(payload)
    ElMessage.success(dialog.id ? '已更新' : '已创建')
    dialog.visible = false
    await load()
  } finally {
    dialog.saving = false
  }
}

/* ---------- 行操作 ---------- */
async function toggle(row, status) {
  await setScheduledTaskStatus(row.id, status)
  ElMessage.success(status === 'active' ? '已恢复' : '已暂停')
  await load()
}
async function runNow(row) {
  await runScheduledTaskNow(row.id)
  ElMessage.success('已触发，稍后在执行记录里查看结果')
  setTimeout(() => loadRuns(1), 1500)
  tab.value = 'runs'
}
async function remove(row) {
  await ElMessageBox.confirm(
    `删除「${row.name}」？其执行记录将一并删除。`,
    '删除定时任务',
    { type: 'warning', confirmButtonText: '删除', cancelButtonText: '取消' },
  )
  await deleteScheduledTask(row.id)
  ElMessage.success('已删除')
  await load()
}
function openRuns(row) {
  runsTaskFilter.value = row.id
  tab.value = 'runs'
  loadRuns(1)
}

/* ---------- 详情 ---------- */
async function openRunDetail(row) {
  const r = await getScheduledRun(row.id)
  detail.run = r.run
  detail.messages = r.messages || []
  detail.visible = true
}
function openPreview(file) {
  previewFile.value = file
  previewVisible.value = true
}

/* ---------- 格式化 ---------- */
function fmtTime(v) {
  if (!v) return '—'
  return new Date(v).toLocaleString('zh-CN', { hour12: false })
}
function fmtDuration(ms) {
  if (!ms) return '—'
  if (ms < 1000) return `${ms}ms`
  if (ms < 60000) return `${(ms / 1000).toFixed(1)}s`
  return `${Math.floor(ms / 60000)}分${Math.round((ms % 60000) / 1000)}秒`
}
</script>

<style scoped>
.sched-wrap {
  background: var(--el-bg-color);
  border: 1px solid var(--el-border-color-lighter);
  border-radius: 10px;
  padding: 8px 16px 16px;
}
.t-name {
  font-weight: 500;
}
.src-tag {
  margin-left: 6px;
}
.muted {
  color: var(--el-text-color-secondary);
  font-size: 12.5px;
}
.t-cron {
  font-family: var(--el-font-family, monospace);
  font-size: 12.5px;
}
.runs-filter {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 10px;
}
.cron-row {
  display: flex;
  gap: 8px;
  width: 100%;
}
.form-hint {
  font-size: 12px;
  color: var(--el-text-color-secondary);
  line-height: 1.6;
}
.cron-preview {
  margin-top: 8px;
  padding: 8px 10px;
  border-radius: 6px;
  font-size: 12.5px;
  line-height: 1.8;
}
.cron-preview.ok {
  background: var(--el-color-success-light-9);
  color: var(--el-color-success-dark-2);
}
.cron-preview.bad {
  background: var(--el-color-danger-light-9);
  color: var(--el-color-danger);
}
.pv-desc {
  font-weight: 500;
}
.pv-next {
  opacity: 0.85;
}
.detail-head {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 10px;
}
.detail-error {
  margin-bottom: 10px;
  padding: 8px 10px;
  border-radius: 6px;
  background: var(--el-color-danger-light-9);
  color: var(--el-color-danger);
  font-size: 12.5px;
}
.detail-body {
  max-height: 55vh;
  overflow-y: auto;
}
.detail-msg {
  margin-bottom: 14px;
}
.msg-role {
  font-size: 12px;
  color: var(--el-text-color-secondary);
  margin-bottom: 4px;
}
.msg-files {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 8px;
}
</style>
