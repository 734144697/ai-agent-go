<template>
  <el-dialog v-model="visible" title="共享" width="580px" @open="onOpen">
    <div class="share-tip">
      把该资源共享给部门或个人。部门授权覆盖其子部门成员；查看=只读，可编辑=维护内容与配置。
    </div>
    <el-form label-position="top" class="share-form">
      <el-form-item label="授权对象">
        <div class="share-row">
          <el-select v-model="granteeType" style="width: 128px" @change="granteeId = null">
            <el-option label="个人" value="user" />
            <el-option label="部门" value="dept" />
          </el-select>
          <el-select
            v-if="granteeType === 'user'"
            v-model="granteeId"
            filterable
            placeholder="搜索并选择用户"
            style="flex: 1"
          >
            <el-option v-for="u in userOpts" :key="u.id" :label="`${u.name}（${u.email}）`" :value="u.id" />
          </el-select>
          <el-tree-select
            v-else
            v-model="granteeId"
            :data="deptTree"
            :props="{ label: 'name', value: 'id' }"
            check-strictly
            placeholder="选择部门"
            style="flex: 1"
          />
        </div>
      </el-form-item>
      <el-form-item label="权限">
        <el-radio-group v-model="role">
          <el-radio-button value="viewer">查看</el-radio-button>
          <el-radio-button value="editor">可编辑</el-radio-button>
        </el-radio-group>
      </el-form-item>
    </el-form>

    <el-divider class="share-divider" />

    <div class="grants-head">已授权</div>
    <el-table :data="grants" size="small" class="grant-table" v-loading="loadingGrants">
      <el-table-column prop="granteeName" label="对象" min-width="200">
        <template #default="{ row }">
          <span class="grantee-name">{{ row.granteeName || row.granteeId }}</span>
          <span class="grant-type-tag">{{ grantTypeLabel(row.granteeType) }}</span>
        </template>
      </el-table-column>
      <el-table-column prop="role" label="权限" width="120">
        <template #default="{ row }">
          <el-tag :type="row.role === 'editor' ? 'warning' : 'info'" size="small" effect="plain">
            {{ row.role === 'editor' ? '可编辑' : '查看' }}
          </el-tag>
        </template>
      </el-table-column>
      <el-table-column label="操作" width="80">
        <template #default="{ row }">
          <el-button link type="danger" size="small" @click="remove(row)">移除</el-button>
        </template>
      </el-table-column>
      <template #empty>
        <span style="color: var(--app-text-3); font-size: 12.5px">尚未共享给任何人（仅自己与管理员可见）</span>
      </template>
    </el-table>

    <template #footer>
      <el-button @click="visible = false">取消</el-button>
      <el-button type="primary" :loading="saving" :disabled="!canSubmit" @click="save">保存</el-button>
    </template>
  </el-dialog>
</template>

<script setup>
import { computed, ref } from 'vue'
import { ElMessage } from 'element-plus'
import { addGrant, listGrants, removeGrant } from '@/api/grant'
import { getDeptTree, userOptions } from '@/api/admin'

const props = defineProps({
  resourceType: { type: String, required: true }, // kb | mcp | skill | agent
  resourceId: { type: String, default: '' },
})
// 直接 v-model 绑定：本地写与父状态双向同步（修复关闭链路断裂导致二次打不开的问题）
const visible = defineModel({ type: Boolean, default: false })

const grants = ref([])
const granteeType = ref('user')
const granteeId = ref(null)
const role = ref('viewer')
const saving = ref(false)
const loadingGrants = ref(false)
const userOpts = ref([])
const deptTree = ref([])
let optsLoaded = false

const canSubmit = computed(() => !!granteeId.value)

// 每次打开：重置表单 + 拉取授权列表
function onOpen() {
  granteeType.value = 'user'
  granteeId.value = null
  role.value = 'viewer'
  load()
}

async function load() {
  if (!props.resourceId) return
  loadingGrants.value = true
  try {
    grants.value = (await listGrants(props.resourceType, props.resourceId)) || []
  } finally {
    loadingGrants.value = false
  }
  // 选择器数据（组织结构对全员只读）；只拉一次
  if (!optsLoaded) {
    try {
      userOpts.value = (await userOptions()) || []
      deptTree.value = (await getDeptTree()) || []
      optsLoaded = true
    } catch { /* 后端未就绪时留空，不影响打开 */ }
  }
}

// 保存当前选择（upsert：同对象已授权则更新权限）；成功后关闭弹窗
async function save() {
  saving.value = true
  try {
    await addGrant({
      resourceType: props.resourceType,
      resourceId: props.resourceId,
      granteeType: granteeType.value,
      granteeId: String(granteeId.value),
      role: role.value,
    })
    ElMessage.success('已保存')
    visible.value = false
  } finally {
    saving.value = false
  }
}

async function remove(row) {
  await removeGrant(row.id)
  grants.value = grants.value.filter((g) => g.id !== row.id)
  ElMessage.success('已移除')
}

function grantTypeLabel(t) {
  return { user: '个人', dept: '部门', org: '企业' }[t] || t
}
</script>

<style scoped>
.share-tip {
  margin-bottom: 14px;
  font-size: 12.5px;
  color: var(--app-text-3);
  line-height: 1.6;
}
.share-row {
  display: flex;
  gap: 8px;
  width: 100%;
}
.share-divider {
  margin: 16px 0 8px;
}
.grants-head {
  margin-bottom: 8px;
  font-size: 13px;
  font-weight: 500;
  color: var(--app-text-1);
}
.grant-table {
  width: 100%;
}
.grantee-name {
  font-size: 13px;
  color: var(--app-text-1);
}
.grant-type-tag {
  margin-left: 8px;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--app-hover);
  color: var(--app-text-3);
  font-size: 11.5px;
}
</style>
