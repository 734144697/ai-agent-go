<template>
  <PageShell title="部门管理" subtitle="组织结构与部门负责人管理；删除需先清空成员与子部门">
    <template #actions>
      <el-button type="primary" @click="openCreate(null)">
        <el-icon style="margin-right: 4px"><Plus /></el-icon>新建部门
      </el-button>
    </template>

    <!-- 统计概览 -->
    <div class="stat-row">
      <div class="stat-card">
        <span class="stat-num">{{ deptCount }}</span>
        <span class="stat-label">部门</span>
      </div>
      <div class="stat-card">
        <span class="stat-num">{{ users.length }}</span>
        <span class="stat-label">成员</span>
      </div>
    </div>

    <!-- 部门树表格 -->
    <div class="dept-table-card" v-loading="loading">
      <el-table
        :data="tree"
        row-key="id"
        :tree-props="{ children: 'children' }"
        default-expand-all
        :expand-row-keys="expandedKeys"
      >
        <el-table-column label="部门" min-width="260">
          <template #default="{ row }">
            <span class="dept-name-cell">
              <el-icon :size="14" class="dept-folder"><Folder /></el-icon>
              {{ row.name }}
            </span>
          </template>
        </el-table-column>
        <el-table-column label="负责人" min-width="140">
          <template #default="{ row }">
            <span v-if="leaderName(row.leaderUserId)" class="leader-cell">
              <span class="leader-avatar">{{ leaderName(row.leaderUserId).slice(0, 1) }}</span>
              {{ leaderName(row.leaderUserId) }}
            </span>
            <span v-else class="muted">未设置</span>
          </template>
        </el-table-column>
        <el-table-column label="成员" width="90" align="center">
          <template #default="{ row }">
            <el-tooltip v-if="memberNames(row.id).length" :content="memberNames(row.id).join('、')" placement="top">
              <span class="member-count">{{ memberNames(row.id).length }} 人</span>
            </el-tooltip>
            <span v-else class="muted">0</span>
          </template>
        </el-table-column>
        <el-table-column label="排序" width="80" align="center">
          <template #default="{ row }">
            <span class="muted">{{ row.sortOrder }}</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="180" align="right">
          <template #default="{ row }">
            <el-button link size="small" @click="openCreate(row.id)">添加子部门</el-button>
            <el-button link size="small" @click="openEdit(row)">编辑</el-button>
            <el-button link size="small" type="danger" @click="remove(row)">删除</el-button>
          </template>
        </el-table-column>
        <template #empty><el-empty description="还没有部门，点右上角新建" :image-size="90" /></template>
      </el-table>
    </div>

    <!-- 新建/编辑弹窗 -->
    <el-dialog v-model="dialog.visible" :title="dialog.id ? '编辑部门' : '新建部门'" width="480px">
      <el-form label-position="top">
        <el-form-item label="上级部门">
          <el-tree-select
            v-model="dialog.parentId"
            :data="parentOptions"
            :props="{ label: 'name', value: 'id' }"
            check-strictly
            clearable
            placeholder="不选 = 顶级部门"
            style="width: 100%"
          />
        </el-form-item>
        <el-form-item label="部门名称" required>
          <el-input v-model="dialog.name" maxlength="64" placeholder="同级下不能重名" />
        </el-form-item>
        <el-form-item label="负责人">
          <el-select v-model="dialog.leaderUserId" filterable clearable placeholder="可选（搜索姓名）" style="width: 100%">
            <el-option v-for="u in users" :key="u.id" :label="`${u.name}（${u.email}）`" :value="u.id" />
          </el-select>
        </el-form-item>
        <el-form-item label="排序号">
          <el-input-number v-model="dialog.sortOrder" :min="0" />
          <span class="sort-tip">同级从小到大排列</span>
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
import { computed, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { Folder, Plus } from '@element-plus/icons-vue'
import PageShell from '@/components/PageShell.vue'
import { createDept, deleteDept, getDeptTree, listUsers, updateDept } from '@/api/admin'

const tree = ref([])
const users = ref([])
const loading = ref(false)
const expandedKeys = ref([])

const dialog = reactive({
  visible: false, id: null, parentId: null, name: '', leaderUserId: null, sortOrder: 0, saving: false,
})

// 统计
const deptCount = computed(() => flatten(tree.value).length)

// 编辑时排除自己（后端还会防环）
const parentOptions = computed(() => flatten(tree.value).filter((d) => d.id !== dialog.id))

// 成员/负责人信息（从用户列表聚合）
const memberNames = (deptId) =>
  users.value.filter((u) => String(u.deptId || '') === String(deptId)).map((u) => u.name)
const leaderName = (leaderUserId) =>
  users.value.find((u) => String(u.id) === String(leaderUserId || ''))?.name || ''

onMounted(load)

async function load() {
  loading.value = true
  try {
    const [deptTree, userList] = await Promise.all([
      getDeptTree().catch(() => []),
      listUsers().catch(() => []),
    ])
    tree.value = deptTree || []
    users.value = userList || []
    // 默认展开第一层
    expandedKeys.value = tree.value.map((d) => d.id)
  } finally {
    loading.value = false
  }
}

function flatten(nodes, out = []) {
  for (const n of nodes || []) {
    out.push(n)
    flatten(n.children, out)
  }
  return out
}

function openCreate(parentId) {
  Object.assign(dialog, {
    visible: true, id: null, parentId: parentId || null, name: '',
    leaderUserId: null, sortOrder: 0,
  })
}

function openEdit(d) {
  Object.assign(dialog, {
    visible: true, id: d.id, parentId: d.parentId || null, name: d.name,
    leaderUserId: d.leaderUserId || null, sortOrder: d.sortOrder || 0,
  })
}

async function save() {
  if (!dialog.name.trim()) {
    ElMessage.warning('请输入部门名称')
    return
  }
  dialog.saving = true
  try {
    const payload = {
      parentId: dialog.parentId || null,
      name: dialog.name.trim(),
      leaderUserId: dialog.leaderUserId || null,
      sortOrder: dialog.sortOrder,
    }
    if (dialog.id) await updateDept(dialog.id, payload)
    else await createDept(payload)
    dialog.visible = false
    ElMessage.success('已保存')
    await load()
  } finally {
    dialog.saving = false
  }
}

async function remove(d) {
  try {
    await ElMessageBox.confirm(`确定删除部门「${d.name}」吗？（需先移出成员并清空子部门）`, '删除部门', {
      confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning',
    })
  } catch {
    return
  }
  await deleteDept(d.id)
  ElMessage.success('已删除')
  await load()
}
</script>

<style scoped>
/* 统计行 */
.stat-row {
  display: flex;
  gap: 14px;
  margin-bottom: 16px;
}
.stat-card {
  flex: 1;
  max-width: 180px;
  display: flex;
  align-items: baseline;
  gap: 8px;
  padding: 14px 18px;
  border: 1px solid var(--app-border);
  border-radius: 12px;
  background: var(--app-bg);
}
.stat-num {
  font-size: 24px;
  font-weight: 650;
  color: var(--app-text-1);
  font-variant-numeric: tabular-nums;
}
.stat-label {
  font-size: 12.5px;
  color: var(--app-text-3);
}

/* 树表格卡片：铺满可用宽度 */
.dept-table-card {
  width: 100%;
  border: 1px solid var(--app-border);
  border-radius: 12px;
  overflow: hidden;
}
.dept-table-card :deep(.el-table) {
  --el-table-border-color: var(--app-border);
  width: 100%;
}
.dept-name-cell {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 13.5px;
  color: var(--app-text-1);
  font-weight: 500;
}
.dept-folder {
  color: var(--app-text-3);
}
.leader-cell {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
  color: var(--app-text-1);
}
.leader-avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border-radius: 50%;
  background: var(--app-text-1);
  color: #fff;
  font-size: 11px;
  flex-shrink: 0;
}
.member-count {
  font-size: 12.5px;
  color: var(--app-text-2);
  cursor: default;
}
.muted {
  color: var(--app-text-3);
  font-size: 12.5px;
}
.sort-tip {
  margin-left: 10px;
  font-size: 12px;
  color: var(--app-text-3);
}
</style>
