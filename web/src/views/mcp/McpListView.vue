<template>
  <PageShell title="MCP 管理" subtitle="连接外部 MCP 服务并同步其工具；支持 streamable-http / SSE / stdio">
    <template #actions>
      <el-button type="primary" @click="openCreate">
        <el-icon style="margin-right: 4px"><Plus /></el-icon>新建连接
      </el-button>
    </template>

    <div class="mcp-wrap" v-loading="loading">
      <el-table :data="list" size="default">
        <el-table-column label="名称" min-width="160">
          <template #default="{ row }">
            <span class="m-name">{{ row.name }}</span>
            <el-tag v-if="row.adminOnly" type="danger" size="small" effect="plain" style="margin-left: 6px">仅管理员挂载</el-tag>
          </template>
        </el-table-column>
        <el-table-column prop="description" label="描述" min-width="180" show-overflow-tooltip />
        <el-table-column label="操作" width="300">
          <template #default="{ row }">
            <el-button link size="small" :loading="testingId === row.id" @click="test(row)">测试连接</el-button>
            <el-button link size="small" :loading="syncingId === row.id" @click="sync(row)">同步工具</el-button>
            <el-button link size="small" @click="openTools(row)">工具</el-button>
            <el-button link size="small" @click="openEdit(row)">编辑</el-button>
            <el-button link size="small" @click="openShare(row)">共享</el-button>
            <el-button link size="small" type="danger" @click="remove(row)">删除</el-button>
          </template>
        </el-table-column>
        <template #empty><el-empty description="还没有 MCP 连接" :image-size="80" /></template>
      </el-table>
    </div>

    <!-- 连接配置 -->
    <el-dialog v-model="dialog.visible" :title="dialog.id ? '编辑连接' : '新建连接'" width="560px">
      <el-form label-position="top">
        <el-form-item label="名称" required>
          <el-input v-model="dialog.name" maxlength="128" placeholder="如：高德地图" />
        </el-form-item>
        <el-form-item label="描述">
          <el-input v-model="dialog.description" maxlength="200" />
        </el-form-item>
        <el-form-item label="传输方式" required>
          <el-radio-group v-model="dialog.transport">
            <el-radio value="http">Streamable HTTP</el-radio>
            <el-radio value="sse">SSE</el-radio>
            <el-radio value="stdio">Stdio（本地命令）</el-radio>
          </el-radio-group>
        </el-form-item>
        <el-form-item v-if="dialog.transport !== 'stdio'" label="接口地址" required>
          <el-input v-model="dialog.endpoint" placeholder="https://mcp.example.com/mcp" />
        </el-form-item>
        <template v-else>
          <el-form-item label="启动命令" required>
            <el-input v-model="dialog.command" placeholder="如 npx" />
          </el-form-item>
          <el-form-item label="参数（每行一个）">
            <el-input v-model="dialog.argsText" type="textarea" :rows="2" placeholder="-y&#10;@modelcontextprotocol/server-filesystem&#10;/data" />
          </el-form-item>
        </template>
        <el-form-item v-if="dialog.transport !== 'stdio'" label="请求头（JSON，可含鉴权）">
          <el-input v-model="dialog.headersText" type="textarea" :rows="2" placeholder='{"Authorization": "Bearer xxx"}' />
        </el-form-item>
        <el-form-item label="敏感连接">
          <el-switch v-model="dialog.adminOnly" />
          <span class="tip">开启后仅企业管理员可挂载到智能体（支付/内网系统等）</span>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialog.visible = false">取消</el-button>
        <el-button type="primary" :loading="dialog.saving" @click="save">保存</el-button>
      </template>
    </el-dialog>

    <!-- 工具抽屉 -->
    <el-drawer v-model="toolsDrawer.visible" :title="`工具 · ${toolsDrawer.name}`" size="520px">
      <div class="tools-head">
        <el-button size="small" :loading="syncingId === toolsDrawer.mcpId" @click="sync({ id: toolsDrawer.mcpId, name: toolsDrawer.name })">
          重新同步
        </el-button>
        <span class="muted">共 {{ tools.length }} 个工具</span>
      </div>
      <div class="tool-list">
        <div v-for="t in tools" :key="t.id" class="tool-item">
          <div class="tool-line">
            <span class="tool-name">{{ t.name }}</span>
            <el-switch :model-value="t.enabled" @change="(v) => toggleTool(t, v)" />
          </div>
          <p class="tool-desc">{{ t.description || '无描述' }}</p>
          <el-collapse v-if="schemaOf(t)" class="schema-collapse">
            <el-collapse-item title="入参 Schema">
              <pre class="schema-pre">{{ schemaOf(t) }}</pre>
            </el-collapse-item>
          </el-collapse>
        </div>
        <el-empty v-if="!tools.length" description="还没有同步到工具，点击「重新同步」拉取" :image-size="80" />
      </div>
    </el-drawer>

    <ShareDialog v-model="share.visible" resource-type="mcp" :resource-id="share.id" />
  </PageShell>
</template>

<script setup>
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Plus } from '@element-plus/icons-vue'
import PageShell from '@/components/PageShell.vue'
import ShareDialog from '@/components/ShareDialog.vue'
import {
  createMcp, deleteMcp, getMcp, listMcpTools, listMcps,
  setMcpToolEnabled, syncMcpTools, testMcp, updateMcp,
} from '@/api/mcp'

const list = ref([])
const loading = ref(false)
const testingId = ref('')
const syncingId = ref('')
const share = reactive({ visible: false, id: '' })

const dialog = reactive({
  visible: false, id: null, name: '', description: '', transport: 'http',
  endpoint: '', command: '', argsText: '', headersText: '', adminOnly: false, saving: false,
})

const toolsDrawer = reactive({ visible: false, mcpId: '', name: '' })
const tools = ref([])

onMounted(load)

async function load() {
  loading.value = true
  try {
    list.value = (await listMcps()) || []
  } finally {
    loading.value = false
  }
}

function openCreate() {
  Object.assign(dialog, {
    visible: true, id: null, name: '', description: '', transport: 'http',
    endpoint: '', command: '', argsText: '', headersText: '', adminOnly: false,
  })
}

async function openEdit(row) {
  const m = await getMcp(row.id).catch(() => null)
  if (!m) return
  Object.assign(dialog, {
    visible: true, id: m.id, name: m.name, description: m.description || '',
    transport: m.transport, endpoint: m.endpoint || '', command: m.command || '',
    argsText: (m.args || []).join('\n'),
    headersText: (m.headerKeys || []).length
      ? JSON.stringify(Object.fromEntries((m.headerKeys || []).map((k) => [k, ''])), null, 0)
      : '',
    adminOnly: m.adminOnly,
  })
  ElMessage.info('凭证值不回显；不修改则保留原值')
}

async function save() {
  if (!dialog.name.trim()) {
    ElMessage.warning('请输入名称')
    return
  }
  if (dialog.transport === 'stdio' && !dialog.command.trim()) {
    ElMessage.warning('stdio 需要启动命令')
    return
  }
  if (dialog.transport !== 'stdio' && !dialog.endpoint.trim()) {
    ElMessage.warning('请输入接口地址')
    return
  }
  let headers = {}
  if (dialog.headersText.trim()) {
    try {
      headers = JSON.parse(dialog.headersText)
    } catch {
      ElMessage.warning('请求头不是合法 JSON')
      return
    }
  }
  dialog.saving = true
  try {
    const payload = {
      name: dialog.name.trim(),
      description: dialog.description,
      transport: dialog.transport,
      endpoint: dialog.transport === 'stdio' ? '' : dialog.endpoint.trim(),
      command: dialog.transport === 'stdio' ? dialog.command.trim() : '',
      args: dialog.transport === 'stdio' ? dialog.argsText.split('\n').map((s) => s.trim()).filter(Boolean) : [],
      headers,
      adminOnly: dialog.adminOnly,
    }
    // 编辑时：headers 传空对象=保留原值（后端语义）
    if (dialog.id && !dialog.headersText.trim()) delete payload.headers
    if (dialog.id) await updateMcp(dialog.id, payload)
    else await createMcp(payload)
    dialog.visible = false
    ElMessage.success('已保存')
    await load()
  } finally {
    dialog.saving = false
  }
}

async function test(row) {
  testingId.value = row.id
  try {
    const res = await testMcp(row.id)
    ElMessage.success(res.message || '连接成功')
  } finally {
    testingId.value = ''
  }
}

async function sync(row) {
  syncingId.value = row.id
  try {
    const res = await syncMcpTools(row.id)
    ElMessage.success(`已同步 ${res?.length || 0} 个工具`)
    if (toolsDrawer.visible && toolsDrawer.mcpId === row.id) tools.value = res || []
  } finally {
    syncingId.value = ''
  }
}

async function openTools(row) {
  toolsDrawer.mcpId = row.id
  toolsDrawer.name = row.name
  toolsDrawer.visible = true
  tools.value = (await listMcpTools(row.id).catch(() => [])) || []
}

function schemaOf(t) {
  if (!t.inputSchema) return ''
  try {
    return JSON.stringify(JSON.parse(t.inputSchema), null, 2)
  } catch {
    return t.inputSchema
  }
}

async function toggleTool(t, v) {
  await setMcpToolEnabled(toolsDrawer.mcpId, t.id, v)
  t.enabled = v
  ElMessage.success(v ? '已启用' : '已停用')
}

async function openShare(row) {
  share.id = String(row.id)
  share.visible = true
}

async function remove(row) {
  try {
    await ElMessageBox.confirm(`确定删除 MCP 连接「${row.name}」吗？工具缓存与挂载将一并清理。`, '删除连接', {
      confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning',
    })
  } catch {
    return
  }
  await deleteMcp(row.id)
  ElMessage.success('已删除')
  await load()
}
</script>

<style scoped>
.mcp-wrap {
  width: 100%;
}
.m-name {
  font-weight: 500;
}
.tip {
  margin-left: 10px;
  font-size: 12px;
  color: var(--app-text-3);
}
.tools-head {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 14px;
}
.muted {
  font-size: 12.5px;
  color: var(--app-text-3);
}
.tool-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.tool-item {
  border: 1px solid var(--app-border);
  border-radius: 10px;
  padding: 10px 12px;
}
.tool-line {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.tool-name {
  font-size: 13.5px;
  font-weight: 500;
  color: var(--app-text-1);
}
.tool-desc {
  margin: 6px 0;
  font-size: 12.5px;
  color: var(--app-text-3);
  line-height: 1.5;
}
.schema-pre {
  margin: 0;
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--app-text-2);
  white-space: pre-wrap;
  word-break: break-all;
  max-height: 220px;
  overflow-y: auto;
}
</style>
