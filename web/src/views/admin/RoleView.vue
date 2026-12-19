<template>
  <PageShell title="角色管理" subtitle="功能角色：授权使用平台的组织管理能力；资源协作授权在各个资源页设置">
    <template #actions>
      <el-button type="primary" @click="openCreate">
        <el-icon style="margin-right: 4px"><Plus /></el-icon>新建角色
      </el-button>
    </template>

    <div class="role-wrap" v-loading="loading">
      <el-table :data="list" size="default">
        <el-table-column prop="code" label="编码" width="180" />
        <el-table-column prop="name" label="名称" width="180" />
        <el-table-column label="权限" min-width="280">
          <template #default="{ row }">
            <el-tag v-for="p in parsePerms(row.permissions)" :key="p" size="small" effect="plain" class="perm-tag">
              {{ permLabel(p) }}
            </el-tag>
            <span v-if="!parsePerms(row.permissions).length" class="muted">无</span>
          </template>
        </el-table-column>
        <el-table-column prop="status" label="状态" width="90">
          <template #default="{ row }">
            <el-tag :type="row.status === 'active' ? 'success' : 'info'" size="small" effect="plain">
              {{ row.status === 'active' ? '启用' : '停用' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="150">
          <template #default="{ row }">
            <el-button link size="small" @click="openEdit(row)">编辑</el-button>
            <el-button link size="small" type="danger" @click="remove(row)">删除</el-button>
          </template>
        </el-table-column>
        <template #empty><el-empty description="还没有角色" :image-size="80" /></template>
      </el-table>
    </div>

    <el-dialog v-model="dialog.visible" :title="dialog.id ? '编辑角色' : '新建角色'" width="520px">
      <el-form label-position="top">
        <el-form-item label="角色编码" required>
          <el-input v-model="dialog.code" :disabled="!!dialog.id" placeholder="如 hr_manager（创建后不可改）" maxlength="64" />
        </el-form-item>
        <el-form-item label="角色名称" required>
          <el-input v-model="dialog.name" maxlength="64" />
        </el-form-item>
        <el-form-item label="描述">
          <el-input v-model="dialog.description" type="textarea" :rows="2" maxlength="200" />
        </el-form-item>
        <el-form-item label="功能权限">
          <el-checkbox-group v-model="dialog.permissions">
            <el-checkbox v-for="p in allPerms" :key="p.value" :value="p.value">{{ p.label }}</el-checkbox>
          </el-checkbox-group>
        </el-form-item>
        <el-form-item label="状态">
          <el-radio-group v-model="dialog.status">
            <el-radio value="active">启用</el-radio>
            <el-radio value="disabled">停用</el-radio>
          </el-radio-group>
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
import { createRole, deleteRole, listRoles, updateRole } from '@/api/admin'

const list = ref([])
const loading = ref(false)

const allPerms = [
  { value: 'dept:manage', label: '部门管理' },
  { value: 'role:manage', label: '角色管理' },
  { value: 'user:manage', label: '用户管理' },
  { value: 'model:manage', label: '模型配置' },
]

const dialog = reactive({
  visible: false, id: null, code: '', name: '', description: '', permissions: [], status: 'active', saving: false,
})

onMounted(load)

async function load() {
  loading.value = true
  try {
    list.value = (await listRoles()) || []
  } finally {
    loading.value = false
  }
}

function parsePerms(raw) {
  if (!raw) return []
  try {
    return JSON.parse(raw)
  } catch {
    return []
  }
}

function permLabel(p) {
  return allPerms.find((x) => x.value === p)?.label || p
}

function openCreate() {
  dialog.id = null
  dialog.code = ''
  dialog.name = ''
  dialog.description = ''
  dialog.permissions = []
  dialog.status = 'active'
  dialog.visible = true
}

function openEdit(row) {
  dialog.id = row.id
  dialog.code = row.code
  dialog.name = row.name
  dialog.description = row.description || ''
  dialog.permissions = parsePerms(row.permissions)
  dialog.status = row.status
  dialog.visible = true
}

async function save() {
  if (!dialog.code.trim() || !dialog.name.trim()) {
    ElMessage.warning('编码与名称必填')
    return
  }
  dialog.saving = true
  try {
    const payload = {
      code: dialog.code.trim(), name: dialog.name.trim(),
      description: dialog.description, permissions: dialog.permissions, status: dialog.status,
    }
    if (dialog.id) await updateRole(dialog.id, payload)
    else await createRole(payload)
    dialog.visible = false
    ElMessage.success('已保存')
    await load()
  } finally {
    dialog.saving = false
  }
}

async function remove(row) {
  try {
    await ElMessageBox.confirm(`确定删除角色「${row.name}」吗？（仍有用户绑定时会被拒绝）`, '删除角色', {
      confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning',
    })
  } catch {
    return
  }
  await deleteRole(row.id)
  ElMessage.success('已删除')
  await load()
}
</script>

<style scoped>
.role-wrap {
  width: 100%;
}
.perm-tag {
  margin-right: 6px;
}
.muted {
  color: var(--app-text-3);
  font-size: 12.5px;
}
</style>
