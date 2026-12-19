<template>
  <div class="app-layout">
    <!-- 左侧：任务/项目 + 管理入口（Codex 风格：浅灰底 / 无重描边 / 极简列表） -->
    <aside class="app-sidebar">
      <!-- 品牌区 -->
      <div class="sidebar-brand">
        <span class="brand-mark">
          <el-icon :size="15"><MagicStick /></el-icon>
        </span>
        <span class="brand-name">AI Agent</span>
      </div>

      <!-- 新建任务（快速会话） -->
      <div class="sidebar-actions">
        <button class="new-chat-btn" type="button" @click="handleNewConversation()">
          <el-icon :size="15"><Plus /></el-icon>
          <span>新建任务</span>
        </button>
        <!-- 助理：跨网页与微信等外部 IM 的固定会话 -->
        <button
          class="assistant-btn"
          type="button"
          :class="{ 'is-active': route.query.assistant === '1' }"
          title="网页与微信共用的智能助理"
          @click="router.push({ path: '/chat', query: { assistant: '1' } })"
        >
          <span class="assistant-icon"><el-icon :size="15"><Service /></el-icon></span>
          <span>助理</span>
        </button>
      </div>

      <nav class="sidebar-nav">
        <!-- 任务：未分组的快速会话（可折叠，Codex 式单列滚动） -->
        <div v-if="quickConversations.length" class="nav-section">
          <button class="nav-toggle" type="button" @click="toggleSection('tasks')">
            <span class="nav-toggle-title">
              <el-icon class="nav-caret" :class="{ 'is-collapsed': isSectionCollapsed('tasks') }" :size="11"><ArrowRight /></el-icon>
              <span>任务</span>
            </span>
            <span class="nav-count">{{ quickConversations.length }}</span>
          </button>
          <div class="nav-collapse" :class="{ 'is-collapsed': isSectionCollapsed('tasks') }">
            <div class="nav-collapse-inner">
              <div
                v-for="conv in quickConversations"
                :key="conv.id"
                class="conv-item"
                :class="{ 'is-active': String(conv.id) === activeConversationId }"
                @click="handleSelectConversation(String(conv.id))"
              >
                <el-icon class="conv-icon" :size="14"><ChatDotRound /></el-icon>
                <span class="conv-title">{{ conv.title || '未命名任务' }}</span>
                <el-dropdown
                  class="conv-more"
                  trigger="click"
                  @command="(cmd) => handleConversationCommand(cmd, conv)"
                >
                  <span class="conv-more-btn" title="更多操作" @click.stop>
                    <el-icon :size="14"><MoreFilled /></el-icon>
                  </span>
                  <template #dropdown>
                    <el-dropdown-menu>
                      <el-dropdown-item command="delete">
                        <el-icon><Delete /></el-icon>删除会话
                      </el-dropdown-item>
                    </el-dropdown-menu>
                  </template>
                </el-dropdown>
              </div>
            </div>
          </div>
        </div>

        <!-- 项目：可折叠分组，项目内新建会话 -->
        <div class="nav-section">
          <div class="nav-toggle-row">
            <button class="nav-toggle" type="button" @click="toggleSection('projects')">
              <span class="nav-toggle-title">
                <el-icon class="nav-caret" :class="{ 'is-collapsed': isSectionCollapsed('projects') }" :size="11"><ArrowRight /></el-icon>
                <span>项目</span>
              </span>
              <span class="nav-count">{{ projects.length }}</span>
            </button>
            <button class="nav-add-btn" title="新建项目" @click="openCreateProject">
              <el-icon :size="13"><Plus /></el-icon>
            </button>
          </div>
          <div class="nav-collapse" :class="{ 'is-collapsed': isSectionCollapsed('projects') }">
            <div class="nav-collapse-inner">
              <div v-for="proj in projects" :key="proj.id" class="project-group">
                <div
                  class="conv-item project-item"
                  :class="{ 'is-open': expandedProjects.has(proj.id) }"
                  @click="toggleProject(proj.id)"
                >
                  <el-icon class="conv-icon arrow" :size="12"><ArrowRight /></el-icon>
                  <span class="conv-title">{{ proj.name }}</span>
                  <el-dropdown
                    class="conv-more"
                    trigger="click"
                    @command="(cmd) => handleProjectCommand(cmd, proj)"
                  >
                    <span class="conv-more-btn" title="项目操作" @click.stop>
                      <el-icon :size="14"><MoreFilled /></el-icon>
                    </span>
                    <template #dropdown>
                      <el-dropdown-menu>
                        <el-dropdown-item command="new">
                          <el-icon><Plus /></el-icon>新建会话
                        </el-dropdown-item>
                        <el-dropdown-item command="rename">
                          <el-icon><Edit /></el-icon>重命名
                        </el-dropdown-item>
                        <el-dropdown-item command="delete" divided>
                          <el-icon><Delete /></el-icon>删除项目
                        </el-dropdown-item>
                      </el-dropdown-menu>
                    </template>
                  </el-dropdown>
                </div>
                <div v-if="expandedProjects.has(proj.id)" class="project-children">
                  <button class="new-in-project" @click.stop="handleNewConversation(proj.id)">
                    <el-icon :size="12"><Plus /></el-icon>
                    <span>新建会话</span>
                  </button>
                  <div
                    v-for="conv in projectConversations(proj.id)"
                    :key="conv.id"
                    class="conv-item conv-child"
                    :class="{ 'is-active': String(conv.id) === activeConversationId }"
                    @click="handleSelectConversation(String(conv.id))"
                  >
                    <el-icon class="conv-icon" :size="13"><ChatDotRound /></el-icon>
                    <span class="conv-title">{{ conv.title || '未命名会话' }}</span>
                    <el-dropdown
                      class="conv-more"
                      trigger="click"
                      @command="(cmd) => handleConversationCommand(cmd, conv)"
                    >
                      <span class="conv-more-btn" title="更多操作" @click.stop>
                        <el-icon :size="14"><MoreFilled /></el-icon>
                      </span>
                      <template #dropdown>
                        <el-dropdown-menu>
                          <el-dropdown-item command="delete">
                            <el-icon><Delete /></el-icon>删除会话
                          </el-dropdown-item>
                        </el-dropdown-menu>
                      </template>
                    </el-dropdown>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>

        <!-- 管理入口（可折叠） -->
        <div class="nav-section">
          <button class="nav-toggle" type="button" @click="toggleSection('manage')">
            <span class="nav-toggle-title">
              <el-icon class="nav-caret" :class="{ 'is-collapsed': isSectionCollapsed('manage') }" :size="11"><ArrowRight /></el-icon>
              <span>管理</span>
            </span>
          </button>
          <div class="nav-collapse" :class="{ 'is-collapsed': isSectionCollapsed('manage') }">
            <div class="nav-collapse-inner">
              <div
                v-for="m in manageMenus"
                :key="m.path"
                class="conv-item menu-item"
                :class="{ 'is-active': route.path === m.path || route.path.startsWith(m.path + '/') }"
                @click="router.push(m.path)"
              >
                <el-icon class="conv-icon" :size="14"><component :is="m.icon" /></el-icon>
                <span class="conv-title">{{ m.label }}</span>
              </div>
            </div>
          </div>
        </div>

        <!-- 组织管理（仅 org admin 可见，可折叠） -->
        <div v-if="userStore.isOrgAdmin" class="nav-section">
          <button class="nav-toggle" type="button" @click="toggleSection('org')">
            <span class="nav-toggle-title">
              <el-icon class="nav-caret" :class="{ 'is-collapsed': isSectionCollapsed('org') }" :size="11"><ArrowRight /></el-icon>
              <span>组织</span>
            </span>
          </button>
          <div class="nav-collapse" :class="{ 'is-collapsed': isSectionCollapsed('org') }">
            <div class="nav-collapse-inner">
              <div
                v-for="m in orgMenus"
                :key="m.path"
                class="conv-item menu-item"
                :class="{ 'is-active': route.path === m.path }"
                @click="router.push(m.path)"
              >
                <el-icon class="conv-icon" :size="14"><component :is="m.icon" /></el-icon>
                <span class="conv-title">{{ m.label }}</span>
              </div>
            </div>
          </div>
        </div>
      </nav>

      <!-- 底部：用户 -->
      <div class="sidebar-user">
        <el-dropdown trigger="click" @command="handleUserCommand">
          <div class="user-entry">
            <span class="user-avatar">{{ avatarText }}</span>
            <span class="user-name">{{ userStore.displayName }}</span>
            <el-icon class="user-arrow" :size="12"><ArrowDown /></el-icon>
          </div>
          <template #dropdown>
            <el-dropdown-menu>
              <el-dropdown-item command="logout">
                <el-icon><SwitchButton /></el-icon>退出登录
              </el-dropdown-item>
            </el-dropdown-menu>
          </template>
        </el-dropdown>
      </div>
    </aside>

    <!-- 右侧：主内容区（聊天页 keep-alive 缓存：切页回来流不中断、状态原样） -->
    <main class="app-main">
      <router-view v-slot="{ Component }">
        <keep-alive include="ChatView">
          <component :is="Component" />
        </keep-alive>
      </router-view>
    </main>

    <!-- 新建/重命名项目弹窗 -->
    <el-dialog v-model="projectDialog.visible" :title="projectDialog.id ? '重命名项目' : '新建项目'" width="420px">
      <el-form label-position="top" @submit.prevent>
        <el-form-item label="项目名称">
          <el-input v-model="projectDialog.name" placeholder="如：数据看板改造" maxlength="64" />
        </el-form-item>
        <el-form-item label="描述（可选）">
          <el-input v-model="projectDialog.description" type="textarea" :rows="2" maxlength="200" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="projectDialog.visible = false">取消</el-button>
        <el-button type="primary" :loading="projectDialog.saving" @click="saveProject">保存</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<script setup>
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { storeToRefs } from 'pinia'
import { ElMessage, ElMessageBox } from 'element-plus'
import {
  AlarmClock,
  ArrowDown,
  ArrowRight,
  ChatDotRound,
  Collection,
  Coin,
  Connection,
  Cpu,
  Delete,
  Edit,
  Folder,
  FolderOpened,
  MagicStick,
  MoreFilled,
  Plus,
  School,
  Service,
  SwitchButton,
  User,
  UserFilled,
} from '@element-plus/icons-vue'
import { useUserStore } from '@/stores/user'
import { useConversationStore } from '@/stores/conversation'
import { createConversation, deleteConversation } from '@/api/chat'
import { createProject, deleteProject, listProjects, updateProject } from '@/api/project'

const route = useRoute()
const router = useRouter()
const userStore = useUserStore()

// 会话列表走全局 store：ChatView（AI 命名/懒创建/删除）与侧边栏响应式同步
const conversationStore = useConversationStore()
const { conversations, quickConversations } = storeToRefs(conversationStore)
const projects = ref([])
const expandedProjects = ref(new Set())
const activeConversationId = ref(route.query.id ? String(route.query.id) : null)

// ---------- 分组折叠（任务/项目/管理/组织），状态持久化 localStorage ----------

const COLLAPSED_SECTIONS_KEY = 'agent_sidebar_collapsed'

function loadCollapsedSections() {
  try {
    const raw = JSON.parse(localStorage.getItem(COLLAPSED_SECTIONS_KEY) || '[]')
    return new Set(Array.isArray(raw) ? raw : [])
  } catch {
    return new Set()
  }
}

const collapsedSections = ref(loadCollapsedSections())

function isSectionCollapsed(key) {
  return collapsedSections.value.has(key)
}

function toggleSection(key) {
  const next = new Set(collapsedSections.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  collapsedSections.value = next
  localStorage.setItem(COLLAPSED_SECTIONS_KEY, JSON.stringify([...next]))
}

const manageMenus = [
  { path: '/space', label: '个人空间', icon: FolderOpened },
  { path: '/scheduled', label: '定时任务', icon: AlarmClock },
  { path: '/connections', label: '系统连接', icon: Connection },
  { path: '/kb', label: '知识库', icon: Collection },
  { path: '/agents', label: '数字员工', icon: UserFilled },
  { path: '/mcps', label: 'MCP', icon: Cpu },
  { path: '/skills', label: 'Skill', icon: Coin },
  { path: '/models', label: '模型配置', icon: School },
]
const orgMenus = [
  { path: '/admin/departments', label: '部门管理', icon: Folder },
  { path: '/admin/roles', label: '角色管理', icon: User },
  { path: '/admin/users', label: '用户管理', icon: UserFilled },
  { path: '/admin/assistant-defaults', label: '助理默认配置', icon: Service },
]

const avatarText = computed(() => userStore.displayName.slice(0, 1).toUpperCase())

function projectConversations(projectId) {
  return conversations.value.filter((c) => String(c.projectId || '') === String(projectId))
}

onMounted(() => {
  conversationStore.loadConversations()
  loadProjects()
})

// 聊天页内新建会话后会 replace 路由 query：这里同步高亮，
// 若列表里没有该会话（刚创建）则强拉一次列表
watch(
  () => route.query.id,
  (id) => {
    activeConversationId.value = id ? String(id) : null
    if (id && !conversations.value.some((c) => String(c.id) === String(id))) {
      conversationStore.loadConversations(true)
    }
  },
)
// 项目内新建的会话带 query.project，回来时同步展开
watch(
  () => route.query.project,
  (pid) => {
    if (pid && !expandedProjects.value.has(pid)) {
      expandedProjects.value.add(pid)
    }
  },
  { immediate: true },
)

async function loadProjects() {
  try {
    projects.value = (await listProjects()) || []
  } catch (err) {
    console.warn('[layout] 加载项目列表失败', err)
  }
}

function toggleProject(id) {
  const set = new Set(expandedProjects.value)
  if (set.has(id)) set.delete(id)
  else set.add(id)
  expandedProjects.value = set
}

function handleSelectConversation(id) {
  if (id === activeConversationId.value) return
  const conv = conversations.value.find((c) => String(c.id) === String(id))
  const query = { id }
  if (conv?.projectId) query.project = String(conv.projectId)
  router.push({ path: '/chat', query })
}

/** 新建任务：project 存在则项目内建会话，否则快速会话 */
async function handleNewConversation(projectId) {
  // 防御：模板 @click 误传事件对象时按快速会话处理
  if (typeof projectId !== 'string' && typeof projectId !== 'number') projectId = null
  try {
    // 标题留空：后端默认"新会话"，首轮对话后由 AI 自动命名（done 事件带 title 回来）
    const payload = {}
    if (projectId) {
      payload.projectId = String(projectId)
      if (!expandedProjects.value.has(String(projectId))) expandedProjects.value.add(String(projectId))
    }
    const conv = await createConversation(payload)
    if (projectId) {
      await conversationStore.loadConversations(true)
    } else {
      conversationStore.addConversation(conv)
    }
    router.push({ path: '/chat', query: { id: String(conv.id), ...(projectId ? { project: String(projectId) } : {}) } })
  } catch (err) {
    // 失败兜底：直接进空白聊天页
    console.warn('[layout] 新建会话失败', err)
    router.push({ path: '/chat' })
  }
}

async function handleConversationCommand(command, conv) {
  if (command !== 'delete') return
  try {
    await ElMessageBox.confirm(
      `确定删除「${conv.title || '未命名会话'}」吗？删除后不可恢复。`,
      '删除会话',
      { confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning' },
    )
  } catch {
    return // 用户取消
  }
  try {
    await deleteConversation(conv.id)
    conversationStore.removeConversation(conv.id)
    if (String(conv.id) === activeConversationId.value) {
      activeConversationId.value = null
      router.push({ path: '/chat' })
    }
    ElMessage.success('会话已删除')
  } catch (err) {
    // 错误提示由 request.js 统一弹出
    console.warn('[layout] 删除会话失败', err)
  }
}

// ---------- 项目 ----------

const projectDialog = reactive({ visible: false, id: null, name: '', description: '', saving: false })

function openCreateProject() {
  projectDialog.id = null
  projectDialog.name = ''
  projectDialog.description = ''
  projectDialog.visible = true
}

async function saveProject() {
  if (!projectDialog.name.trim()) {
    ElMessage.warning('请输入项目名称')
    return
  }
  projectDialog.saving = true
  try {
    const payload = { name: projectDialog.name.trim(), description: projectDialog.description }
    if (projectDialog.id) {
      await updateProject(projectDialog.id, payload)
      const p = projects.value.find((x) => x.id === projectDialog.id)
      if (p) {
        p.name = payload.name
        p.description = payload.description
      }
    } else {
      const p = await createProject(payload)
      projects.value.unshift(p)
      expandedProjects.value.add(p.id)
    }
    projectDialog.visible = false
    ElMessage.success(projectDialog.id ? '项目已更新' : '项目已创建')
  } finally {
    projectDialog.saving = false
  }
}

async function handleProjectCommand(command, proj) {
  if (command === 'new') {
    if (!expandedProjects.value.has(proj.id)) toggleProject(proj.id)
    await handleNewConversation(proj.id)
    return
  }
  if (command === 'rename') {
    projectDialog.id = proj.id
    projectDialog.name = proj.name
    projectDialog.description = proj.description || ''
    projectDialog.visible = true
    return
  }
  if (command === 'delete') {
    try {
      await ElMessageBox.confirm(
        `确定删除项目「${proj.name}」吗？项目内的会话不会被删除（变为快速会话）。`,
        '删除项目',
        { confirmButtonText: '删除', cancelButtonText: '取消', type: 'warning' },
      )
    } catch {
      return
    }
    await deleteProject(proj.id)
    projects.value = projects.value.filter((p) => p.id !== proj.id)
    ElMessage.success('项目已删除')
  }
}

async function handleUserCommand(command) {
  if (command !== 'logout') return
  try {
    await ElMessageBox.confirm('确定要退出登录吗？', '提示', {
      confirmButtonText: '退出',
      cancelButtonText: '取消',
      type: 'warning',
    })
  } catch {
    return // 用户取消
  }
  await userStore.logout()
  router.push('/login')
}
</script>

<style scoped>
.app-layout {
  height: 100%;
  display: flex;
}

/* ---------- 侧边栏 ---------- */
.app-sidebar {
  width: 264px;
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  background: var(--app-sidebar-bg);
  border-right: 1px solid var(--app-border);
}

.sidebar-brand {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 16px 18px 12px;
}
.brand-name {
  font-size: 15px;
  font-weight: 600;
  letter-spacing: -0.01em;
  color: var(--app-text-1);
}

.sidebar-actions {
  padding: 2px 14px 12px;
}
.new-chat-btn {
  width: 100%;
  height: 38px;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 7px;
  border: none;
  border-radius: 10px;
  background: var(--app-text-1);
  color: #fff;
  font-size: 14px;
  font-weight: 500;
  cursor: pointer;
  transition: background 0.15s ease, transform 0.05s ease;
}
.new-chat-btn:hover {
  background: #2e2e2e;
}
.new-chat-btn:active {
  transform: scale(0.98);
}

/* 助理固定入口（浅色次按钮，与"新建任务"成组） */
.assistant-btn {
  width: 100%;
  height: 36px;
  margin-top: 8px;
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 0 12px;
  border: 1px solid var(--app-border);
  border-radius: 10px;
  background: #fff;
  color: var(--app-text-2);
  font-size: 14px;
  cursor: pointer;
  transition: background 0.15s ease, color 0.15s ease, border-color 0.15s ease;
}
.assistant-btn:hover {
  background: var(--app-hover);
  color: var(--app-text-1);
}
.assistant-btn.is-active {
  background: var(--app-active);
  border-color: transparent;
  color: var(--app-text-1);
  font-weight: 500;
}
.assistant-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  border-radius: 7px;
  background: #eef4ff;
  color: #4a7de0;
}

/* ---------- 列表区（Codex 式：单列滚动 + 细滚动条，绝不出现横向滚动） ---------- */
.sidebar-nav {
  flex: 1;
  overflow-y: auto;
  overflow-x: hidden;
  padding: 2px 10px 10px;
  scrollbar-width: thin;
  scrollbar-color: rgba(0, 0, 0, 0.18) transparent;
}
.sidebar-nav::-webkit-scrollbar {
  width: 5px;
}
.sidebar-nav::-webkit-scrollbar-thumb {
  background: rgba(0, 0, 0, 0.15);
  border-radius: 3px;
}
.sidebar-nav::-webkit-scrollbar-thumb:hover {
  background: rgba(0, 0, 0, 0.28);
}
.sidebar-nav::-webkit-scrollbar-track {
  background: transparent;
}

/* ---------- 分组（可折叠） ---------- */
.nav-section + .nav-section {
  margin-top: 12px;
}
.nav-toggle {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  flex: 1;
  min-width: 0;
  padding: 5px 8px;
  margin-bottom: 2px;
  border: none;
  border-radius: 7px;
  background: transparent;
  font-size: 11.5px;
  font-weight: 600;
  letter-spacing: 0.06em;
  color: var(--app-text-3);
  cursor: pointer;
  user-select: none;
  transition: background 0.12s ease, color 0.12s ease;
}
.nav-toggle:hover {
  background: var(--app-hover);
  color: var(--app-text-1);
}
.nav-toggle-row {
  display: flex;
  align-items: center;
  gap: 2px;
}
.nav-toggle-title {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
}
.nav-caret {
  color: var(--app-text-3);
  transition: transform 0.18s ease;
  transform: rotate(90deg); /* 展开：箭头向下 */
}
.nav-caret.is-collapsed {
  transform: rotate(0deg); /* 折叠：箭头向右 */
}
.nav-count {
  font-size: 11px;
  font-weight: 400;
  color: var(--app-text-3);
  opacity: 0.75;
  font-variant-numeric: tabular-nums;
}

/* 折叠动画：grid-template-rows 0fr↔1fr，高度平滑过渡（无需 JS 测量） */
.nav-collapse {
  display: grid;
  grid-template-rows: 1fr;
  transition: grid-template-rows 0.18s ease;
}
.nav-collapse.is-collapsed {
  grid-template-rows: 0fr;
}
.nav-collapse-inner {
  min-height: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

.nav-add-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  flex-shrink: 0;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--app-text-3);
  cursor: pointer;
}
.nav-add-btn:hover {
  background: var(--app-hover);
  color: var(--app-text-1);
}
.conv-item {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 36px;
  padding: 0 8px 0 10px;
  border-radius: 9px;
  font-size: 13.5px;
  color: var(--app-text-2);
  cursor: pointer;
  transition: background 0.12s ease, color 0.12s ease;
}
.conv-item:hover {
  background: var(--app-hover);
  color: var(--app-text-1);
}
.conv-item.is-active {
  background: var(--app-active);
  color: var(--app-text-1);
  font-weight: 500;
}
.conv-icon {
  flex-shrink: 0;
  color: var(--app-text-3);
}
.conv-item.is-active .conv-icon {
  color: var(--app-text-1);
}
.conv-title {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* 更多按钮：hover / 选中时才出现 */
.conv-item :deep(.conv-more) {
  flex-shrink: 0;
  opacity: 0;
  transition: opacity 0.12s ease;
}
.conv-item:hover :deep(.conv-more),
.conv-item.is-active :deep(.conv-more) {
  opacity: 1;
}
.conv-more-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 24px;
  height: 24px;
  border-radius: 6px;
  color: var(--app-text-3);
  outline: none;
}
.conv-more-btn:hover {
  background: rgba(0, 0, 0, 0.08);
  color: var(--app-text-1);
}

/* ---------- 项目分组 ---------- */
.project-item .arrow {
  transition: transform 0.15s ease;
}
.project-item.is-open .arrow {
  transform: rotate(90deg);
}
.project-children {
  margin: 2px 0 4px;
  overflow-x: hidden; /* 防横向滚动（配合下方宽度修正） */
}
.new-in-project {
  display: flex;
  align-items: center;
  gap: 7px;
  /* 宽度与左边距严格相加等于 100%，任何超出都会顶出横向滚动条 */
  width: calc(100% - 12px);
  margin: 1px 0 1px 12px;
  padding: 0 8px;
  height: 30px;
  border: none;
  border-radius: 8px;
  background: transparent;
  color: var(--app-text-3);
  font-size: 12.5px;
  cursor: pointer;
  outline: none;
  box-sizing: border-box;
}
.new-in-project:hover {
  background: var(--app-hover);
  color: var(--app-text-1);
}
.conv-child {
  margin-left: 12px;
  height: 32px;
  font-size: 13px;
}

.nav-empty {
  padding: 44px 0;
  text-align: center;
  color: var(--app-text-3);
  font-size: 13px;
}
.nav-empty .el-icon {
  display: block;
  margin: 0 auto 8px;
}
.nav-empty p {
  margin: 0;
}

/* ---------- 用户区 ---------- */
.sidebar-user {
  padding: 10px 14px 14px;
  border-top: 1px solid var(--app-border);
}
.sidebar-user :deep(.el-dropdown) {
  display: block;
  width: 100%;
}
.user-entry {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 6px 8px;
  border-radius: 9px;
  cursor: pointer;
  transition: background 0.12s ease;
  outline: none;
}
.user-entry:hover {
  background: var(--app-hover);
}
.user-avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border-radius: 50%;
  background: var(--app-text-1);
  color: #fff;
  font-size: 12px;
  font-weight: 600;
  flex-shrink: 0;
}
.user-name {
  flex: 1;
  font-size: 13px;
  color: var(--app-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.user-arrow {
  color: var(--app-text-3);
}

/* ---------- 主内容区 ---------- */
.app-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
</style>
