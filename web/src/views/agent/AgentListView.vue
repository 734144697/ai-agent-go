<template>
  <PageShell title="数字员工" subtitle="智能体 = 人设 + 模型 + 挂载的知识库/技能/MCP 工具">
    <template #actions>
      <el-button type="primary" @click="openCreate">
        <el-icon style="margin-right: 4px"><Plus /></el-icon>新建智能体
      </el-button>
    </template>

    <div class="agent-grid" v-loading="loading">
      <div v-for="a in list" :key="a.id" class="agent-card">
        <div class="agent-head" @click="openEdit(a)">
          <span class="agent-avatar">{{ (a.name || '?').slice(0, 1) }}</span>
          <div class="agent-title-wrap">
            <h3 class="agent-name">{{ a.name }}</h3>
            <p class="agent-desc">{{ a.description || '暂无描述' }}</p>
          </div>
          <el-tag :type="a.status === 'published' ? 'success' : 'info'" size="small" effect="plain">
            {{ a.status === 'published' ? '已发布' : '草稿' }}
          </el-tag>
        </div>
        <div class="agent-foot">
          <span class="muted">更新于 {{ timeText(a.updatedAt) }}</span>
          <span class="ops">
            <el-button v-if="a.status !== 'published'" link size="small" type="success" @click="setStatus(a, 'published')">发布</el-button>
            <el-button v-else link size="small" @click="setStatus(a, 'draft')">下线</el-button>
            <el-button link size="small" @click="openEdit(a)">编辑</el-button>
            <el-button link size="small" @click="openShare(a)">共享</el-button>
            <el-button link size="small" type="danger" @click="remove(a)">删除</el-button>
          </span>
        </div>
      </div>
      <el-empty v-if="!loading && !list.length" description="还没有智能体" class="grid-empty" />
    </div>

    <!-- 编辑弹窗：基础信息 + 挂载 -->
    <el-dialog v-model="dialog.visible" :title="dialog.id ? '编辑智能体' : '新建智能体'" width="680px" top="6vh">
      <el-tabs v-model="dialog.tab">
        <el-tab-pane label="基础信息" name="basic">
          <el-form label-position="top">
            <div class="form-row">
              <el-form-item label="名称" required>
                <el-input v-model="dialog.name" maxlength="128" placeholder="如：数据分析师" />
              </el-form-item>
              <el-form-item label="模型">
                <el-select v-model="dialog.providerId" clearable placeholder="平台默认" style="width: 100%">
                  <el-option v-for="m in chatModels" :key="m.id" :label="`${m.name}（${m.modelName}）`" :value="m.id" />
                </el-select>
              </el-form-item>
            </div>
            <el-form-item label="描述">
              <el-input v-model="dialog.description" maxlength="200" />
            </el-form-item>
            <el-form-item label="人设与系统指令（system prompt）">
              <el-input
                v-model="dialog.systemPrompt"
                type="textarea"
                :rows="8"
                placeholder="你是…，擅长…，回答要求…"
              />
            </el-form-item>
            <el-form-item label="历史压缩（长对话自动摘要）">
              <div class="compress-row">
                <el-switch v-model="dialog.compressEnabled" />
                <span class="compress-tip">上下文超过阈值时，较早的消息自动压缩为摘要（完整记录保留在沙箱可回读）</span>
                <template v-if="dialog.compressEnabled">
                  <el-input-number
                    v-model="dialog.compressTriggerTokens"
                    :min="10000"
                    :max="1000000"
                    :step="10000"
                    :controls="false"
                    style="width: 140px"
                  />
                  <span class="compress-tip">tokens 触发（默认 100000）</span>
                </template>
              </div>
            </el-form-item>
          </el-form>
        </el-tab-pane>

        <el-tab-pane :label="`挂载`" name="bindings">
          <div class="bind-section">
            <h4>内置工具</h4>
            <el-checkbox-group v-model="dialog.builtinTools">
              <el-checkbox value="schedule_task">
                <span class="tool-name">定时任务管理</span>
                <span class="tool-desc">允许该数字员工在对话中创建/管理定时任务</span>
              </el-checkbox>
              <el-checkbox value="browser_rpa">
                <span class="tool-name">网页浏览（RPA）</span>
                <span class="tool-desc">登录「系统连接」里登记的系统，自动取数、操作网页、生成报告</span>
              </el-checkbox>
              <el-checkbox value="web_search">
                <span class="tool-name">联网搜索</span>
                <span class="tool-desc">搜索互联网公开信息（Bing 直连），配合网页浏览读取全文</span>
              </el-checkbox>
              <el-checkbox value="bid_writer">
                <span class="tool-name">标书撰写</span>
                <span class="tool-desc">解析招标文件，按评分标准与知识库素材逐章起草标书（Word 交付，自动嵌入资质/业绩图片）</span>
              </el-checkbox>
              <el-checkbox value="copyright_docs">
                <span class="tool-name">软著材料</span>
                <span class="tool-desc">上传源码自动生成软著申请三件套：登记申请表、源程序文档（每页50行/页眉规范）、用户手册</span>
              </el-checkbox>
              <el-checkbox value="contract_review">
                <span class="tool-name">合同审查</span>
                <span class="tool-desc">按指定立场逐条审查合同，产出风险报告（等级着色、修改建议、谈判优先级、签约清单）</span>
              </el-checkbox>
            </el-checkbox-group>
            <div class="wl-tip">内置工具 = 平台自带能力（与 MCP 外部工具并列），勾选后对话中可用</div>
          </div>
          <div class="bind-section">
            <h4>知识库</h4>
            <el-select v-model="dialog.kbIds" multiple filterable placeholder="挂载知识库（检索问答用）" style="width: 100%">
              <el-option v-for="k in kbs" :key="k.id" :label="k.name" :value="k.id" />
            </el-select>
          </div>
          <div class="bind-section">
            <h4>技能</h4>
            <el-select v-model="dialog.skillIds" multiple filterable placeholder="挂载技能（能力扩展）" style="width: 100%">
              <el-option v-for="s in skills" :key="s.id" :label="s.name" :value="s.id" />
            </el-select>
          </div>
          <div class="bind-section">
            <h4>MCP 工具</h4>
            <el-empty v-if="!mcps.length" description="暂无可用 MCP 连接" :image-size="60" />
            <div v-for="m in mcps" :key="m.id" class="mcp-row">
              <el-checkbox
                :model-value="dialog.mcpItems.some((x) => x.mcpId === m.id)"
                @change="(v) => toggleMcp(m, v)"
              >
                {{ m.name }}
                <el-tag v-if="m.adminOnly" size="small" type="danger" effect="plain" style="margin-left: 6px">敏感</el-tag>
              </el-checkbox>
              <div v-if="dialog.mcpItems.some((x) => x.mcpId === m.id) && mcpTools[m.id]?.length" class="tool-pick">
                <el-checkbox-group
                  :model-value="dialog.mcpItems.find((x) => x.mcpId === m.id)?.toolWhitelist || []"
                  @update:model-value="(v) => setWhitelist(m, v)"
                >
                  <el-checkbox v-for="t in mcpTools[m.id]" :key="t.id" :value="t.name">
                    <span class="tool-name">{{ t.name }}</span>
                    <span class="tool-desc">{{ t.description || '' }}</span>
                  </el-checkbox>
                </el-checkbox-group>
                <div class="wl-tip">不勾选 = 使用该连接全部启用工具</div>
              </div>
            </div>
          </div>
        </el-tab-pane>
      </el-tabs>
      <template #footer>
        <el-button @click="dialog.visible = false">取消</el-button>
        <el-button type="primary" :loading="dialog.saving" @click="save">保存</el-button>
      </template>
    </el-dialog>

    <ShareDialog v-model="share.visible" resource-type="agent" :resource-id="share.id" />
  </PageShell>
</template>

<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Plus } from '@element-plus/icons-vue'
import PageShell from '@/components/PageShell.vue'
import ShareDialog from '@/components/ShareDialog.vue'
import {
  createAgent, deleteAgent, getAgent, listAgents, setAgentStatus, updateAgent, updateAgentBindings,
} from '@/api/agent'
import { listKbs } from '@/api/kb'
import { listSkills } from '@/api/skill'
import { listMcps, listMcpTools } from '@/api/mcp'
import { listModelProviders } from '@/api/model'

const list = ref([])
const kbs = ref([])
const skills = ref([])
const mcps = ref([])
const mcpTools = ref({})
const chatModels = ref([])
const loading = ref(false)
const share = reactive({ visible: false, id: '' })

const dialog = reactive({
  visible: false, id: null, tab: 'basic', name: '', description: '', systemPrompt: '',
  providerId: '', kbIds: [], skillIds: [], mcpItems: [], builtinTools: [], saving: false,
})

const chatModelMap = computed(() => Object.fromEntries(chatModels.value.map((m) => [m.id, m])))

onMounted(load)

async function load() {
  loading.value = true
  try {
    const [agents, kbList, skillList, mcpList, models] = await Promise.all([
      listAgents().catch(() => []),
      listKbs().catch(() => []),
      listSkills().catch(() => []),
      listMcps().catch(() => []),
      listModelProviders().catch(() => []),
    ])
    list.value = agents || []
    kbs.value = kbList || []
    skills.value = skillList || []
    mcps.value = mcpList || []
    chatModels.value = (models || []).filter((m) => m.modelType === 'chat' && m.status === 'active')
  } finally {
    loading.value = false
  }
}

// 展开已挂载 MCP 的工具清单（工具白名单勾选用）
async function ensureTools(mcpId) {
  if (!mcpTools.value[mcpId]) {
    mcpTools.value = { ...mcpTools.value, [mcpId]: (await listMcpTools(mcpId).catch(() => [])) || [] }
  }
}

function timeText(ts) {
  if (!ts) return '-'
  return new Date(ts).toLocaleString('zh-CN', { hour12: false })
}

function openCreate() {
  const def = chatModels.value.find((m) => m.isDefault) || chatModels.value[0]
  Object.assign(dialog, {
    visible: true, id: null, tab: 'basic', name: '', description: '', systemPrompt: '',
    providerId: def?.id || '', kbIds: [], skillIds: [], mcpItems: [], builtinTools: [],
    compressEnabled: false, compressTriggerTokens: 100000,
  })
}

async function openEdit(a) {
  const detail = await getAgent(a.id).catch(() => null)
  const agent = detail?.agent || a
  const mc = parseModelConfig(agent.modelConfig)
  Object.assign(dialog, {
    visible: true, id: a.id, tab: 'basic', name: agent.name, description: agent.description || '',
    systemPrompt: agent.systemPrompt || '',
    providerId: mc.providerId || '',
    kbIds: detail?.kbIds || [], skillIds: detail?.skillIds || [],
    mcpItems: (detail?.mcps || []).map((m) => ({ mcpId: m.mcpId, toolWhitelist: m.toolWhitelist || [] })),
    builtinTools: parseBuiltinTools(agent.builtinTools),
    compressEnabled: mc.compression?.enabled || false,
    compressTriggerTokens: mc.compression?.triggerTokens || 100000,
  })
  for (const item of dialog.mcpItems) await ensureTools(item.mcpId)
}

function parseModelConfig(modelConfig) {
  try {
    const cfg = JSON.parse(modelConfig || '{}')
    return typeof cfg === 'object' && cfg ? cfg : {}
  } catch {
    return {}
  }
}

// builtinTools 是 jsonb 字符串（如 '["schedule_task"]'），解析为数组
function parseBuiltinTools(raw) {
  try {
    const list = JSON.parse(raw || '[]')
    return Array.isArray(list) ? list : []
  } catch {
    return []
  }
}

function toggleMcp(m, checked) {
  if (checked) {
    dialog.mcpItems.push({ mcpId: m.id, toolWhitelist: [] })
    ensureTools(m.id)
  } else {
    dialog.mcpItems = dialog.mcpItems.filter((x) => x.mcpId !== m.id)
  }
}

function setWhitelist(m, names) {
  const item = dialog.mcpItems.find((x) => x.mcpId === m.id)
  if (item) item.toolWhitelist = names
}

async function save() {
  if (!dialog.name.trim()) {
    ElMessage.warning('请输入名称')
    return
  }
  dialog.saving = true
  try {
    // modelConfig：模型 + 历史压缩设置（压缩开关关闭时不带 compression 字段）
    const modelConfig = { providerId: dialog.providerId || '' }
    if (dialog.compressEnabled) {
      modelConfig.compression = { enabled: true, triggerTokens: dialog.compressTriggerTokens || 100000 }
    }
    const payload = {
      name: dialog.name.trim(),
      description: dialog.description,
      systemPrompt: dialog.systemPrompt,
      modelConfig: JSON.stringify(modelConfig),
      builtinTools: dialog.builtinTools || [],
    }
    if (!dialog.id) {
      const created = await createAgent(payload)
      dialog.id = created.id
    } else {
      await updateAgent(dialog.id, payload)
    }
    // 挂载独立保存（幂等，即使基础信息没变也覆盖为当前勾选）
    await updateAgentBindings(dialog.id, {
      kbIds: dialog.kbIds,
      skillIds: dialog.skillIds,
      mcps: dialog.mcpItems,
    })
    dialog.visible = false
    ElMessage.success('已保存')
    await load()
  } finally {
    dialog.saving = false
  }
}

async function setStatus(a, status) {
  await setAgentStatus(a.id, status)
  ElMessage.success(status === 'published' ? '已发布' : '已下线')
  await load()
}

async function openShare(a) {
  share.id = String(a.id)
  share.visible = true
}

async function remove(a) {
  try {
    await ElMessageBox.confirm(`确定删除智能体「${a.name}」吗？`, '删除智能体', {
      confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning',
    })
  } catch {
    return
  }
  await deleteAgent(a.id)
  ElMessage.success('已删除')
  await load()
}
</script>

<style scoped>
.compress-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  width: 100%;
}
.compress-tip {
  font-size: 12px;
  color: var(--app-text-3);
}
.agent-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(320px, 1fr));
  gap: 14px;
}
.agent-card {
  border: 1px solid var(--app-border);
  border-radius: 12px;
  padding: 16px 18px 12px;
  background: var(--app-bg);
  display: flex;
  flex-direction: column;
  gap: 12px;
}
.agent-head {
  display: flex;
  gap: 12px;
  cursor: pointer;
  align-items: flex-start;
}
.agent-avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 38px;
  height: 38px;
  border-radius: 10px;
  background: var(--app-text-1);
  color: #fff;
  font-size: 16px;
  font-weight: 600;
  flex-shrink: 0;
}
.agent-title-wrap {
  flex: 1;
  min-width: 0;
}
.agent-name {
  margin: 0;
  font-size: 14.5px;
  font-weight: 600;
}
.agent-desc {
  margin: 4px 0 0;
  font-size: 12.5px;
  color: var(--app-text-3);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.agent-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  border-top: 1px solid var(--app-border);
  padding-top: 10px;
}
.muted {
  font-size: 12px;
  color: var(--app-text-3);
}
.ops :deep(.el-button + .el-button) {
  margin-left: 8px;
}
.grid-empty {
  grid-column: 1 / -1;
}
.form-row {
  display: flex;
  gap: 12px;
}
.form-row :deep(.el-form-item) {
  flex: 1;
}
.bind-section {
  margin-bottom: 18px;
}
.bind-section h4 {
  margin: 0 0 8px;
  font-size: 13px;
  color: var(--app-text-1);
}
.mcp-row {
  border: 1px solid var(--app-border);
  border-radius: 10px;
  padding: 10px 12px;
  margin-bottom: 8px;
}
.tool-pick {
  margin-top: 8px;
  padding-left: 24px;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.tool-name {
  font-size: 13px;
}
.tool-desc {
  margin-left: 8px;
  font-size: 12px;
  color: var(--app-text-3);
}
.wl-tip {
  font-size: 12px;
  color: var(--app-text-3);
}
</style>
