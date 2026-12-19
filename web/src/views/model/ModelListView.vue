<template>
  <PageShell title="模型配置" subtitle="全平台的模型接入点：对话/多模态(OCR)/向量/重排，OpenAI 兼容格式">
    <template #actions>
      <el-button type="primary" @click="openCreate">
        <el-icon style="margin-right: 4px"><Plus /></el-icon>新增配置
      </el-button>
    </template>

    <div class="model-wrap" v-loading="loading">
      <el-table :data="list" size="default">
        <el-table-column label="名称" min-width="150">
          <template #default="{ row }">
            <span class="m-name">{{ row.name }}</span>
            <el-tag v-if="row.isDefault" size="small" effect="dark" class="default-tag">默认</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="类型" width="110">
          <template #default="{ row }">{{ typeLabel(row.modelType) }}</template>
        </el-table-column>
        <el-table-column prop="modelName" label="模型" min-width="160" />
        <el-table-column prop="baseUrl" label="接口地址" min-width="220" show-overflow-tooltip />
        <el-table-column label="密钥" width="80">
          <template #default="{ row }">
            <span :class="row.hasKey ? 'key-ok' : 'key-miss'">{{ row.hasKey ? '已配置' : '未配置' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="240">
          <template #default="{ row }">
            <el-button link size="small" @click="test(row)" :loading="testingId === row.id">测试</el-button>
            <el-button link size="small" @click="openEdit(row)">编辑</el-button>
            <el-button v-if="!row.isDefault" link size="small" @click="setDefault(row)">设为默认</el-button>
            <el-button link size="small" type="danger" @click="remove(row)">删除</el-button>
          </template>
        </el-table-column>
        <template #empty>
          <el-empty description="还没有模型配置。对话模型已按 .env 自动生成；向量/重排模型需在此添加后才能用于知识库。" :image-size="80" />
        </template>
      </el-table>
    </div>

    <el-dialog v-model="dialog.visible" :title="dialog.id ? '编辑模型配置' : '新增模型配置'" width="560px">
      <el-form label-position="top">
        <div class="form-row">
          <el-form-item label="名称" required>
            <el-input v-model="dialog.name" placeholder="如：硅基流动-bge-m3" maxlength="128" />
          </el-form-item>
          <el-form-item label="类型" required>
            <el-select v-model="dialog.modelType" style="width: 100%">
              <el-option label="对话 chat" value="chat" />
              <el-option label="多模态 vlm（OCR）" value="vlm" />
              <el-option label="向量 embedding" value="embedding" />
              <el-option label="重排 rerank" value="rerank" />
            </el-select>
          </el-form-item>
        </div>
        <el-form-item required>
          <template #label>
            接口地址
            <span class="tip">{{ dialog.modelType === 'rerank' ? '（完整 endpoint，如 https://api.xx.com/v1/rerank）' : '（OpenAI 兼容根地址，填到 /v1）' }}</span>
          </template>
          <el-input v-model="dialog.baseUrl" :placeholder="dialog.modelType === 'rerank' ? 'https://api.xxx.com/v1/rerank' : 'https://api.xxx.com/v1'" />
        </el-form-item>
        <el-form-item label="模型名" required>
          <el-input v-model="dialog.modelName" placeholder="如 BAAI/bge-m3" />
        </el-form-item>
        <el-form-item label="API Key">
          <el-input v-model="dialog.apiKey" type="password" show-password :placeholder="dialog.id ? '留空保持不变' : 'sk-...'" />
        </el-form-item>
        <el-form-item label="设为该类型默认">
          <el-switch v-model="dialog.isDefault" />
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
  createModelProvider, deleteModelProvider, listModelProviders,
  setDefaultModelProvider, testModelProvider, updateModelProvider,
} from '@/api/model'

const list = ref([])
const loading = ref(false)
const testingId = ref('')

const dialog = reactive({
  visible: false, id: null, name: '', modelType: 'embedding', baseUrl: '',
  modelName: '', apiKey: '', isDefault: false, saving: false,
})

onMounted(load)

async function load() {
  loading.value = true
  try {
    list.value = (await listModelProviders()) || []
  } finally {
    loading.value = false
  }
}

function typeLabel(t) {
  return { chat: '对话', vlm: '多模态', embedding: '向量', rerank: '重排' }[t] || t
}

function openCreate() {
  Object.assign(dialog, {
    visible: true, id: null, name: '', modelType: 'embedding', baseUrl: '',
    modelName: '', apiKey: '', isDefault: false,
  })
}

function openEdit(row) {
  Object.assign(dialog, {
    visible: true, id: row.id, name: row.name, modelType: row.modelType, baseUrl: row.baseUrl,
    modelName: row.modelName, apiKey: '', isDefault: row.isDefault,
  })
}

async function save() {
  if (!dialog.name.trim() || !dialog.baseUrl.trim() || !dialog.modelName.trim()) {
    ElMessage.warning('名称 / 接口地址 / 模型名必填')
    return
  }
  dialog.saving = true
  try {
    const payload = { ...dialog }
    delete payload.visible
    delete payload.saving
    if (dialog.id) await updateModelProvider(dialog.id, payload)
    else await createModelProvider(payload)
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
    const res = await testModelProvider(row.id)
    ElMessage.success(res.message || '连接成功')
  } finally {
    testingId.value = ''
  }
}

async function setDefault(row) {
  await setDefaultModelProvider(row.id, true)
  ElMessage.success('已设为默认')
  await load()
}

async function remove(row) {
  try {
    await ElMessageBox.confirm(
      `确定删除模型配置「${row.name}」吗？（知识库/智能体正在使用时会导致其失败）`,
      '删除配置',
      { confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning' },
    )
  } catch {
    return
  }
  await deleteModelProvider(row.id)
  ElMessage.success('已删除')
  await load()
}
</script>

<style scoped>
.model-wrap {
  width: 100%;
}
.m-name {
  font-weight: 500;
}
.default-tag {
  margin-left: 8px;
}
.form-row {
  display: flex;
  gap: 12px;
}
.form-row :deep(.el-form-item) {
  flex: 1;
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
