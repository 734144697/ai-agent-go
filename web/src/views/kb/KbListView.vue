<template>
  <PageShell title="知识库" subtitle="上传文档自动解析入库；支持 PDF/Word/PPT/Excel（≤100MB）与文本知识">
    <template #actions>
      <el-button type="primary" @click="openCreate">
        <el-icon style="margin-right: 4px"><Plus /></el-icon>新建知识库
      </el-button>
    </template>

    <div class="kb-grid" v-loading="loading">
      <div v-for="kb in list" :key="kb.id" class="kb-card" @click="router.push(`/kb/${kb.id}`)">
        <div class="kb-card-head">
          <span class="kb-icon"><el-icon :size="16"><Collection /></el-icon></span>
          <div class="kb-card-title-wrap">
            <h3 class="kb-title">{{ kb.name }}</h3>
            <p class="kb-desc">{{ kb.description || '暂无描述' }}</p>
          </div>
        </div>
        <div class="kb-card-meta">
          <span>{{ embedModelName(kb) }}</span>
          <span class="kb-card-ops" @click.stop>
            <el-dropdown trigger="click" @command="(cmd) => handleCommand(cmd, kb)">
              <span class="more-btn"><el-icon :size="16"><MoreFilled /></el-icon></span>
              <template #dropdown>
                <el-dropdown-menu>
                  <el-dropdown-item command="share"><el-icon><Share /></el-icon>共享</el-dropdown-item>
                  <el-dropdown-item command="edit"><el-icon><Edit /></el-icon>编辑</el-dropdown-item>
                  <el-dropdown-item command="delete" divided><el-icon><Delete /></el-icon>删除</el-dropdown-item>
                </el-dropdown-menu>
              </template>
            </el-dropdown>
          </span>
        </div>
      </div>
      <el-empty v-if="!loading && !list.length" description="还没有知识库，点右上角新建" class="kb-empty" />
    </div>

    <!-- 新建/编辑 -->
    <el-dialog v-model="dialog.visible" :title="dialog.id ? '编辑知识库' : '新建知识库'" width="540px">
      <el-form label-position="top">
        <el-form-item label="名称" required>
          <el-input v-model="dialog.name" maxlength="128" placeholder="如：产品手册库" />
        </el-form-item>
        <el-form-item label="描述">
          <el-input v-model="dialog.description" type="textarea" :rows="2" maxlength="200" />
        </el-form-item>
        <el-form-item label="向量模型（embedding）" required>
          <el-select v-model="dialog.embeddingModelId" style="width: 100%" placeholder="选择向量模型">
            <el-option v-for="m in embedModels" :key="m.id" :label="`${m.name}（${m.modelName}）`" :value="m.id" />
          </el-select>
          <div class="field-tip">已有文档的知识库不能更换向量模型（维度会冲突）</div>
        </el-form-item>
        <el-form-item label="重排模型（rerank，可选）">
          <el-select v-model="dialog.rerankModelId" clearable style="width: 100%" placeholder="提高检索精度">
            <el-option v-for="m in rerankModels" :key="m.id" :label="`${m.name}（${m.modelName}）`" :value="m.id" />
          </el-select>
        </el-form-item>
        <el-form-item label="切片规则">
          <el-radio-group v-model="dialog.chunkMode">
            <el-radio value="auto">AI 自动确定（推荐）</el-radio>
            <el-radio value="manual">手动</el-radio>
          </el-radio-group>
          <template v-if="dialog.chunkMode === 'manual'">
            <div class="manual-row">
              <el-select v-model="dialog.chunkMethod" size="small" style="width: 120px">
                <el-option label="按标题" value="heading" />
                <el-option label="按段落" value="paragraph" />
                <el-option label="固定窗口" value="fixed" />
              </el-select>
              <el-input-number v-model="dialog.targetTokens" :min="128" :max="2048" :step="64" size="small" />
              <span class="manual-tip">目标 tokens</span>
              <el-input-number v-model="dialog.overlap" :min="0" :max="256" :step="16" size="small" />
              <span class="manual-tip">重叠</span>
            </div>
          </template>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialog.visible = false">取消</el-button>
        <el-button type="primary" :loading="dialog.saving" @click="save">保存</el-button>
      </template>
    </el-dialog>

    <ShareDialog v-model="share.visible" resource-type="kb" :resource-id="share.id" />
  </PageShell>
</template>

<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Collection, Delete, Edit, MoreFilled, Plus, Share } from '@element-plus/icons-vue'
import { useRouter } from 'vue-router'
import PageShell from '@/components/PageShell.vue'
import ShareDialog from '@/components/ShareDialog.vue'
import { createKb, deleteKb, listKbs, updateKb } from '@/api/kb'
import { listModelProviders } from '@/api/model'

const router = useRouter()
const list = ref([])
const models = ref([])
const loading = ref(false)
const share = reactive({ visible: false, id: '' })

const embedModels = computed(() => models.value.filter((m) => m.modelType === 'embedding' && m.status === 'active'))
const rerankModels = computed(() => models.value.filter((m) => m.modelType === 'rerank' && m.status === 'active'))

const dialog = reactive({
  visible: false, id: null, name: '', description: '', embeddingModelId: '',
  rerankModelId: '', chunkMode: 'auto', chunkMethod: 'paragraph', targetTokens: 512, overlap: 64,
  pdfMode: 'auto', retrieve: { topK: 5, rerank: true, scoreThreshold: 0.15 },
  saving: false,
})

onMounted(load)

async function load() {
  loading.value = true
  try {
    const [kbs, ms] = await Promise.all([listKbs().catch(() => []), listModelProviders().catch(() => [])])
    list.value = kbs || []
    models.value = ms || []
  } finally {
    loading.value = false
  }
}

function parseConfig(kb) {
  try {
    return JSON.parse(kb.config || '{}')
  } catch {
    return {}
  }
}

function embedModelName(kb) {
  const cfg = parseConfig(kb)
  const m = models.value.find((x) => String(x.id) === String(cfg.embeddingModelId))
  return m ? m.modelName : '未配置向量模型'
}

function openCreate() {
  const def = embedModels.value.find((m) => m.isDefault) || embedModels.value[0]
  Object.assign(dialog, {
    visible: true, id: null, name: '', description: '',
    embeddingModelId: def?.id || '', rerankModelId: '',
    chunkMode: 'auto', chunkMethod: 'paragraph', targetTokens: 512, overlap: 64,
  })
}

function openEdit(kb) {
  const cfg = parseConfig(kb)
  Object.assign(dialog, {
    visible: true, id: kb.id, name: kb.name, description: kb.description || '',
    embeddingModelId: cfg.embeddingModelId || '', rerankModelId: cfg.rerankModelId || '',
    chunkMode: cfg.chunk?.mode || 'auto', chunkMethod: cfg.chunk?.method || 'paragraph',
    targetTokens: cfg.chunk?.targetTokens || 512, overlap: cfg.chunk?.overlap || 64,
    pdfMode: cfg.pdfMode || 'auto',
    retrieve: cfg.retrieve || { topK: 5, rerank: true, scoreThreshold: 0.15 },
  })
}

async function save() {
  if (!dialog.name.trim()) {
    ElMessage.warning('请输入名称')
    return
  }
  if (!dialog.id && !dialog.embeddingModelId && !embedModels.value.length) {
    ElMessage.warning('请先在「模型配置」中添加 embedding 模型')
    return
  }
  dialog.saving = true
  try {
    const payload = {
      name: dialog.name.trim(),
      description: dialog.description,
      config: {
        embeddingModelId: dialog.embeddingModelId || '',
        rerankModelId: dialog.rerankModelId || '',
        pdfMode: dialog.pdfMode,
        chunk: {
          mode: dialog.chunkMode,
          method: dialog.chunkMethod,
          targetTokens: dialog.targetTokens,
          overlap: dialog.overlap,
        },
        retrieve: dialog.retrieve,
      },
    }
    if (dialog.id) await updateKb(dialog.id, payload)
    else await createKb(payload)
    dialog.visible = false
    ElMessage.success('已保存')
    await load()
  } finally {
    dialog.saving = false
  }
}

async function handleCommand(cmd, kb) {
  if (cmd === 'edit') {
    openEdit(kb)
  } else if (cmd === 'share') {
    share.id = String(kb.id)
  share.visible = true
  } else if (cmd === 'delete') {
    try {
      await ElMessageBox.confirm(
        `确定删除知识库「${kb.name}」吗？文档与切片将一并清理。`,
        '删除知识库',
        { confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning' },
      )
    } catch {
      return
    }
    await deleteKb(kb.id)
    ElMessage.success('已删除')
    await load()
  }
}
</script>

<style scoped>
.kb-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
  gap: 14px;
}
.kb-card {
  border: 1px solid var(--app-border);
  border-radius: 12px;
  padding: 16px 18px;
  cursor: pointer;
  transition: border-color 0.15s, box-shadow 0.15s;
  background: var(--app-bg);
}
.kb-card:hover {
  border-color: #d8d8d8;
  box-shadow: 0 2px 12px rgba(0, 0, 0, 0.05);
}
.kb-card-head {
  display: flex;
  gap: 12px;
}
.kb-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 36px;
  height: 36px;
  border-radius: 10px;
  background: var(--app-text-1);
  color: #fff;
  flex-shrink: 0;
}
.kb-card-title-wrap {
  min-width: 0;
}
.kb-title {
  margin: 0;
  font-size: 14.5px;
  font-weight: 600;
  color: var(--app-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.kb-desc {
  margin: 4px 0 0;
  font-size: 12.5px;
  color: var(--app-text-3);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.kb-card-meta {
  margin-top: 14px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 12px;
  color: var(--app-text-3);
}
.more-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 28px;
  height: 28px;
  border-radius: 7px;
  color: var(--app-text-3);
  cursor: pointer;
}
.more-btn:hover {
  background: var(--app-hover);
  color: var(--app-text-1);
}
.kb-empty {
  grid-column: 1 / -1;
}
.field-tip {
  margin-top: 4px;
  font-size: 12px;
  color: var(--app-text-3);
}
.manual-row {
  margin-top: 8px;
  display: flex;
  align-items: center;
  gap: 8px;
}
.manual-tip {
  font-size: 12px;
  color: var(--app-text-3);
}
</style>
