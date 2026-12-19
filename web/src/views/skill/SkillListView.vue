<template>
  <PageShell title="Skill 管理" subtitle="上传 SKILL.md 格式的 zip 技能包；解压目录可供后续 agent 沙箱直接使用">
    <template #actions>
      <el-button @click="openCreate">
        <el-icon style="margin-right: 4px"><Edit /></el-icon>手写技能
      </el-button>
      <el-button type="primary" @click="uploadInput.click()">
        <el-icon style="margin-right: 4px"><Upload /></el-icon>上传 zip
      </el-button>
    </template>

    <input ref="uploadInput" type="file" accept=".zip" hidden @change="onFileChosen" />

    <div class="skill-grid" v-loading="loading">
      <div v-for="s in list" :key="s.id" class="skill-card">
        <div class="skill-head" @click="openView(s)">
          <span class="skill-icon"><el-icon :size="15"><Coin /></el-icon></span>
          <div class="skill-title-wrap">
            <h3 class="skill-name">{{ s.name }}</h3>
            <p class="skill-desc">{{ s.description || '暂无描述' }}</p>
          </div>
        </div>
        <div class="skill-meta">
          <span v-if="s.hasZip">
            zip · {{ s.fileCount }} 文件<span v-if="s.entryDir"> · 根目录 {{ s.entryDir }}</span>
          </span>
          <span v-else>手写</span>
          <span class="ops">
            <el-button link size="small" @click="openView(s)">查看</el-button>
            <el-button link size="small" @click="openShare(s)">共享</el-button>
            <el-button link size="small" type="danger" @click="remove(s)">删除</el-button>
          </span>
        </div>
      </div>
      <el-empty v-if="!loading && !list.length" description="还没有技能" class="grid-empty" />
    </div>

    <!-- 内容查看/编辑 -->
    <el-dialog v-model="viewDialog.visible" :title="viewDialog.name" width="680px" top="6vh">
      <el-form label-position="top">
        <el-form-item label="名称">
          <el-input v-model="viewDialog.name" maxlength="128" />
        </el-form-item>
        <el-form-item label="描述">
          <el-input v-model="viewDialog.description" maxlength="200" />
        </el-form-item>
        <el-form-item label="技能定义（markdown）">
          <el-input v-model="viewDialog.content" type="textarea" :rows="16" />
        </el-form-item>
        <div v-if="viewDialog.hasZip" class="zip-tip">
          zip 技能：保存后 SKILL.md 同步写入解压目录（{{ viewDialog.entryDir || '根目录' }}），辅助文件不受影响
        </div>
      </el-form>
      <template #footer>
        <el-button @click="viewDialog.visible = false">关闭</el-button>
        <el-button type="primary" :loading="viewDialog.saving" @click="saveView">保存</el-button>
      </template>
    </el-dialog>

    <!-- 手写新建 -->
    <el-dialog v-model="createDialog.visible" title="手写技能" width="620px">
      <el-form label-position="top">
        <el-form-item label="名称" required>
          <el-input v-model="createDialog.name" maxlength="128" />
        </el-form-item>
        <el-form-item label="描述">
          <el-input v-model="createDialog.description" maxlength="200" />
        </el-form-item>
        <el-form-item label="技能定义（markdown）" required>
          <el-input v-model="createDialog.content" type="textarea" :rows="12" placeholder="# 技能说明&#10;…使用步骤…" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="createDialog.visible = false">取消</el-button>
        <el-button type="primary" :loading="createDialog.saving" @click="saveCreate">创建</el-button>
      </template>
    </el-dialog>

    <ShareDialog v-model="share.visible" resource-type="skill" :resource-id="share.id" />
  </PageShell>
</template>

<script setup>
import { onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Coin, Edit, Upload } from '@element-plus/icons-vue'
import PageShell from '@/components/PageShell.vue'
import ShareDialog from '@/components/ShareDialog.vue'
import { createSkill, deleteSkill, getSkill, listSkills, updateSkill, uploadSkillZip } from '@/api/skill'

const list = ref([])
const loading = ref(false)
const share = reactive({ visible: false, id: '' })
const uploadInput = ref()

const viewDialog = reactive({ visible: false, id: null, name: '', description: '', content: '', hasZip: false, entryDir: '', saving: false })
const createDialog = reactive({ visible: false, name: '', description: '', content: '', saving: false })

onMounted(load)

async function load() {
  loading.value = true
  try {
    list.value = (await listSkills()) || []
  } finally {
    loading.value = false
  }
}

async function onFileChosen(e) {
  const file = e.target.files?.[0]
  e.target.value = ''
  if (!file) return
  const res = await uploadSkillZip(file)
  ElMessage.success(`「${res.name}」已入库（${res.fileCount} 个文件）`)
  await load()
}

async function openView(s) {
  const detail = await getSkill(s.id).catch(() => null)
  const sk = detail || s
  Object.assign(viewDialog, {
    visible: true, id: s.id, name: sk.name, description: sk.description || '',
    content: sk.content || '', hasZip: s.hasZip, entryDir: s.entryDir,
  })
}

async function saveView() {
  viewDialog.saving = true
  try {
    await updateSkill(viewDialog.id, {
      name: viewDialog.name, description: viewDialog.description, content: viewDialog.content,
    })
    viewDialog.visible = false
    ElMessage.success('已保存')
    await load()
  } finally {
    viewDialog.saving = false
  }
}

function openCreate() {
  Object.assign(createDialog, { visible: true, name: '', description: '', content: '' })
}

async function saveCreate() {
  if (!createDialog.name.trim()) {
    ElMessage.warning('请输入名称')
    return
  }
  createDialog.saving = true
  try {
    await createSkill({
      name: createDialog.name.trim(), description: createDialog.description, content: createDialog.content,
    })
    createDialog.visible = false
    ElMessage.success('已创建')
    await load()
  } finally {
    createDialog.saving = false
  }
}

async function openShare(s) {
  share.id = String(s.id)
  share.visible = true
}

async function remove(s) {
  try {
    await ElMessageBox.confirm(`确定删除技能「${s.name}」吗？`, '删除技能', {
      confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning',
    })
  } catch {
    return
  }
  await deleteSkill(s.id)
  ElMessage.success('已删除')
  await load()
}
</script>

<style scoped>
.skill-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
  gap: 14px;
}
.skill-card {
  border: 1px solid var(--app-border);
  border-radius: 12px;
  padding: 16px 18px 12px;
  display: flex;
  flex-direction: column;
  gap: 12px;
  background: var(--app-bg);
}
.skill-head {
  display: flex;
  gap: 12px;
  cursor: pointer;
}
.skill-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 34px;
  height: 34px;
  border-radius: 9px;
  background: var(--app-text-1);
  color: #fff;
  flex-shrink: 0;
}
.skill-title-wrap {
  min-width: 0;
}
.skill-name {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.skill-desc {
  margin: 4px 0 0;
  font-size: 12.5px;
  color: var(--app-text-3);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.skill-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  border-top: 1px solid var(--app-border);
  padding-top: 10px;
  font-size: 12px;
  color: var(--app-text-3);
}
.zip-tip {
  margin-top: 4px;
  font-size: 12px;
  color: var(--app-text-3);
}
.grid-empty {
  grid-column: 1 / -1;
}
</style>
