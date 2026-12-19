<template>
  <PageShell title="用户管理" subtitle="账号=员工；不删除：离职用禁用">
    <template #actions>
      <el-input
        v-model="keyword"
        placeholder="搜索 姓名/邮箱/工号"
        clearable
        style="width: 220px"
        @input="load"
      />
      <el-button type="primary" @click="openCreate">
        <el-icon style="margin-right: 4px"><Plus /></el-icon>新建用户
      </el-button>
    </template>

    <div class="user-wrap" v-loading="loading">
      <el-table :data="list" size="default">
        <el-table-column label="用户" min-width="200">
          <template #default="{ row }">
            <span class="user-cell">
              <span class="u-avatar">{{ (row.name || '?').slice(0, 1) }}</span>
              <span>
                <span class="u-name">{{ row.name }}</span>
                <span class="u-email">{{ row.email }}</span>
              </span>
            </span>
          </template>
        </el-table-column>
        <el-table-column label="部门" width="140">
          <template #default="{ row }">{{ deptName(row.deptId) }}</template>
        </el-table-column>
        <el-table-column prop="jobTitle" label="职位" width="120" />
        <el-table-column label="角色" min-width="140">
          <template #default="{ row }">
            <el-tag v-if="row.isOrgAdmin" type="danger" size="small" effect="plain">企业管理员</el-tag>
            <span v-else class="muted">普通成员</span>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="90">
          <template #default="{ row }">
            <el-tag :type="row.status === 'active' ? 'success' : 'info'" size="small" effect="plain">
              {{ row.status === 'active' ? '正常' : '禁用' }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="220">
          <template #default="{ row }">
            <el-button link size="small" @click="openEdit(row)">编辑</el-button>
            <el-button link size="small" @click="resetPwd(row)">重置密码</el-button>
            <el-button
              v-if="row.status === 'active'"
              link
              size="small"
              type="warning"
              @click="setStatus(row, 'suspended')"
            >禁用</el-button>
            <el-button v-else link size="small" type="success" @click="setStatus(row, 'active')">启用</el-button>
          </template>
        </el-table-column>
        <template #empty><el-empty description="暂无用户" :image-size="80" /></template>
      </el-table>
    </div>

    <el-dialog v-model="dialog.visible" :title="dialog.id ? '编辑用户' : '新建用户'" width="540px">
      <el-form label-position="top">
        <el-form-item label="邮箱（登录账号）" required>
          <el-input v-model="dialog.email" :disabled="!!dialog.id" placeholder="name@company.com" />
        </el-form-item>
        <el-form-item label="姓名" required>
          <el-input v-model="dialog.name" maxlength="64" />
        </el-form-item>
        <div class="form-row">
          <el-form-item label="手机号">
            <el-input v-model="dialog.phone" maxlength="32" />
          </el-form-item>
          <el-form-item label="工号">
            <el-input v-model="dialog.employeeNo" maxlength="32" />
          </el-form-item>
        </div>
        <div class="form-row">
          <el-form-item label="部门">
            <el-tree-select
              v-model="dialog.deptId"
              :data="deptTree"
              :props="{ label: 'name', value: 'id' }"
              check-strictly
              clearable
              placeholder="未分配"
              style="width: 100%"
            />
          </el-form-item>
          <el-form-item label="职位">
            <el-input v-model="dialog.jobTitle" maxlength="64" />
          </el-form-item>
        </div>
        <el-form-item label="角色">
          <el-select v-model="dialog.roleIds" multiple placeholder="可多选" style="width: 100%">
            <el-option v-for="r in roles" :key="r.id" :label="r.name" :value="r.id" />
          </el-select>
        </el-form-item>
        <el-form-item label="企业管理员">
          <el-switch v-model="dialog.isOrgAdmin" />
          <span class="admin-tip">企业管理员可管理企业一切（部门/角色/用户/模型），并视为所有资源编辑者</span>
        </el-form-item>
        <el-form-item v-if="!dialog.id" label="初始密码">
          <el-input v-model="dialog.password" placeholder="留空则默认 123456" show-password />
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
  createUser, getDeptTree, getUser, listRoles, listUsers,
  resetUserPassword, setUserStatus, updateUser,
} from '@/api/admin'

const list = ref([])
const roles = ref([])
const deptTree = ref([])
const keyword = ref('')
const loading = ref(false)

const dialog = reactive({
  visible: false, id: null, email: '', name: '', phone: '', employeeNo: '',
  deptId: null, jobTitle: '', roleIds: [], isOrgAdmin: false, password: '', saving: false,
})

onMounted(load)

async function load() {
  loading.value = true
  try {
    const [users, roleList, tree] = await Promise.all([
      listUsers(keyword.value ? { keyword: keyword.value } : {}),
      listRoles().catch(() => []),
      getDeptTree().catch(() => []),
    ])
    list.value = users || []
    roles.value = roleList || []
    deptTree.value = tree || []
  } finally {
    loading.value = false
  }
}

function deptName(deptId) {
  if (!deptId) return '-'
  const found = flatten(deptTree.value).find((d) => String(d.id) === String(deptId))
  return found?.name || '-'
}

function flatten(nodes, out = []) {
  for (const n of nodes || []) {
    out.push(n)
    flatten(n.children, out)
  }
  return out
}

function openCreate() {
  Object.assign(dialog, {
    visible: true, id: null, email: '', name: '', phone: '', employeeNo: '',
    deptId: null, jobTitle: '', roleIds: [], isOrgAdmin: false, password: '',
  })
}

async function openEdit(row) {
  // 详情接口带回角色 ID 列表
  const detail = await getUser(row.id).catch(() => null)
  Object.assign(dialog, {
    visible: true, id: row.id, email: row.email, name: row.name, phone: row.phone || '',
    employeeNo: row.employeeNo || '', deptId: row.deptId || null, jobTitle: row.jobTitle || '',
    roleIds: detail?.roleIds || [], isOrgAdmin: row.isOrgAdmin, password: '',
  })
}

async function save() {
  if (!dialog.email.trim() || !dialog.name.trim()) {
    ElMessage.warning('邮箱与姓名必填')
    return
  }
  dialog.saving = true
  try {
    const payload = {
      email: dialog.email.trim(), name: dialog.name.trim(), phone: dialog.phone,
      employeeNo: dialog.employeeNo, deptId: dialog.deptId || null, jobTitle: dialog.jobTitle,
      roleIds: dialog.roleIds, isOrgAdmin: dialog.isOrgAdmin,
    }
    if (dialog.id) await updateUser(dialog.id, payload)
    else await createUser({ ...payload, password: dialog.password })
    dialog.visible = false
    ElMessage.success('已保存')
    await load()
  } finally {
    dialog.saving = false
  }
}

async function resetPwd(row) {
  const { value } = await ElMessageBox.prompt(`为「${row.name}」设置新密码`, '重置密码', {
    confirmButtonText: '重置', cancelButtonText: '取消', inputPattern: /^.{6,}$/, inputErrorMessage: '至少 6 位',
  }).catch(() => ({}))
  if (!value) return
  await resetUserPassword(row.id, value)
  ElMessage.success('密码已重置')
}

async function setStatus(row, status) {
  const action = status === 'suspended' ? '禁用' : '启用'
  await setUserStatus(row.id, status)
  ElMessage.success(`已${action}`)
  await load()
}
</script>

<style scoped>
.user-wrap {
  width: 100%;
}
.user-cell {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}
.u-avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 30px;
  height: 30px;
  border-radius: 50%;
  background: var(--app-text-1);
  color: #fff;
  font-size: 13px;
  flex-shrink: 0;
}
.u-name {
  display: block;
  font-size: 13.5px;
  color: var(--app-text-1);
}
.u-email {
  display: block;
  font-size: 12px;
  color: var(--app-text-3);
}
.form-row {
  display: flex;
  gap: 12px;
}
.form-row :deep(.el-form-item) {
  flex: 1;
}
.muted {
  color: var(--app-text-3);
  font-size: 12.5px;
}
.admin-tip {
  margin-left: 10px;
  font-size: 12px;
  color: var(--app-text-3);
}
</style>
