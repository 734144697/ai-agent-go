<template>
  <PageShell title="系统连接" subtitle="登记外部系统的网址与账号密码，AI 在聊天中即可自动登录取数、生成报告（仅自己可用）">
    <template #actions>
      <el-button type="primary" @click="openCreate">
        <el-icon style="margin-right: 4px"><Plus /></el-icon>新增连接
      </el-button>
    </template>

    <div class="conn-wrap" v-loading="loading">
      <el-table :data="list" size="default">
        <el-table-column label="名称" min-width="140">
          <template #default="{ row }">
            <span class="c-name">{{ row.name }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="url" label="网址" min-width="220" show-overflow-tooltip />
        <el-table-column prop="username" label="账号" min-width="120" show-overflow-tooltip />
        <el-table-column label="密码" width="80">
          <template #default="{ row }">
            <span :class="row.hasPassword ? 'key-ok' : 'key-miss'">{{ row.hasPassword ? '已配置' : '未配置' }}</span>
          </template>
        </el-table-column>
        <el-table-column prop="note" label="备注" min-width="160" show-overflow-tooltip>
          <template #default="{ row }">{{ row.note || '—' }}</template>
        </el-table-column>
        <el-table-column label="更新时间" width="110">
          <template #default="{ row }">{{ formatTime(row.updatedAt) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="120">
          <template #default="{ row }">
            <el-button link size="small" @click="openEdit(row)">编辑</el-button>
            <el-button link size="small" type="danger" @click="remove(row)">删除</el-button>
          </template>
        </el-table-column>
        <template #empty>
          <el-empty description="还没有系统连接。添加后，在聊天里对 AI 说「登录 xx 系统帮我查…」即可使用。" :image-size="80" />
        </template>
      </el-table>
    </div>

    <el-dialog v-model="dialog.visible" :title="dialog.id ? '编辑系统连接' : '新增系统连接'" width="560px">
      <el-form label-position="top">
        <el-form-item label="名称" required>
          <el-input v-model="dialog.name" placeholder="如：公司OA / 报表系统" maxlength="128" />
        </el-form-item>
        <el-form-item required>
          <template #label>
            系统网址
            <span class="tip">（登录后进入的页面，http(s) 开头）</span>
          </template>
          <el-input v-model="dialog.url" placeholder="https://oa.example.com" />
        </el-form-item>
        <el-form-item>
          <template #label>
            登录页网址
            <span class="tip">（选填；登录页与系统首页不同时填，如 https://oa.example.com/login）</span>
          </template>
          <el-input v-model="dialog.loginUrl" placeholder="留空 = 用系统网址" />
        </el-form-item>
        <el-form-item label="账号" required>
          <el-input v-model="dialog.username" placeholder="登录账号" maxlength="256" />
        </el-form-item>
        <el-form-item label="密码" required>
          <el-input v-model="dialog.password" type="password" show-password :placeholder="dialog.id ? '留空保持不变' : '登录密码'" maxlength="256" />
        </el-form-item>
        <el-form-item>
          <template #label>
            备注
            <span class="tip">（选填，登录窍门会提示给 AI，如：验证码固定 1234 / 需先点「短信登录」）</span>
          </template>
          <el-input v-model="dialog.note" type="textarea" :rows="2" placeholder="登录相关的注意事项" maxlength="1024" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialog.visible = false">取消</el-button>
        <el-button type="primary" :loading="dialog.saving" @click="save">保存</el-button>
      </template>
    </el-dialog>
  </PageShell>
</template>

<script setup>
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Plus } from '@element-plus/icons-vue'
import PageShell from '@/components/PageShell.vue'
import {
  createSystemConnection, deleteSystemConnection, listSystemConnections, updateSystemConnection,
} from '@/api/connection'

const list = ref([])
const loading = ref(false)

const dialog = reactive({
  visible: false, id: null, name: '', url: '', loginUrl: '',
  username: '', password: '', note: '', saving: false,
})

onMounted(load)

async function load() {
  loading.value = true
  try {
    const res = await listSystemConnections()
    list.value = res.items || []
  } finally {
    loading.value = false
  }
}

function formatTime(t) {
  if (!t) return '—'
  return String(t).replace('T', ' ').slice(5, 16)
}

function openCreate() {
  Object.assign(dialog, {
    visible: true, id: null, name: '', url: '', loginUrl: '',
    username: '', password: '', note: '',
  })
}

function openEdit(row) {
  Object.assign(dialog, {
    visible: true, id: row.id, name: row.name, url: row.url, loginUrl: row.loginUrl || '',
    username: row.username, password: '', note: row.note || '',
  })
}

async function save() {
  if (!dialog.name.trim() || !dialog.url.trim() || !dialog.username.trim() ||
      (!dialog.id && !dialog.password)) {
    ElMessage.warning('名称 / 系统网址 / 账号 / 密码必填')
    return
  }
  dialog.saving = true
  try {
    const payload = {
      name: dialog.name, url: dialog.url, loginUrl: dialog.loginUrl,
      username: dialog.username, password: dialog.password, note: dialog.note,
    }
    if (dialog.id) await updateSystemConnection(dialog.id, payload)
    else await createSystemConnection(payload)
    dialog.visible = false
    ElMessage.success('已保存')
    await load()
  } finally {
    dialog.saving = false
  }
}

async function remove(row) {
  try {
    await ElMessageBox.confirm(
      `确定删除系统连接「${row.name}」吗？（不影响已生成的报告；删除后 AI 无法再登录该系统）`,
      '删除连接',
      { confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning' },
    )
  } catch {
    return
  }
  await deleteSystemConnection(row.id)
  ElMessage.success('已删除')
  await load()
}
</script>

<style scoped>
.conn-wrap {
  width: 100%;
}
.c-name {
  font-weight: 500;
}
.tip {
  font-weight: 400;
  font-size: 12px;
  color: var(--app-text-3);
}
.key-ok {
  color: var(--el-color-success);
  font-size: 12.5px;
}
.key-miss {
  color: var(--app-text-3);
  font-size: 12.5px;
}
</style>
