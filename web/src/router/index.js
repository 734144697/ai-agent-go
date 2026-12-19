import { createRouter, createWebHistory } from 'vue-router'
import { useUserStore } from '@/stores/user'

// 无需登录即可访问的页面
const WHITE_LIST = ['/login']

const routes = [
  {
    path: '/login',
    name: 'login',
    component: () => import('@/views/login/LoginView.vue'),
    meta: { title: '登录' },
  },
  {
    path: '/',
    component: () => import('@/layouts/BasicLayout.vue'),
    redirect: '/chat',
    children: [
      {
        path: 'chat',
        name: 'chat',
        component: () => import('@/views/chat/ChatView.vue'),
        meta: { title: 'AI 对话' },
      },
      // ---- 个人空间 ----
      {
        path: 'space',
        name: 'space',
        component: () => import('@/views/space/SpaceView.vue'),
        meta: { title: '个人空间' },
      },
      // ---- 定时任务 ----
      {
        path: 'scheduled',
        name: 'scheduled',
        component: () => import('@/views/scheduled/ScheduledTasksView.vue'),
        meta: { title: '定时任务' },
      },
      // ---- 系统连接（外部系统登录入口，AI 浏览器工具用） ----
      {
        path: 'connections',
        name: 'connections',
        component: () => import('@/views/connection/ConnectionListView.vue'),
        meta: { title: '系统连接' },
      },
      // ---- 知识库 ----
      {
        path: 'kb',
        name: 'kb',
        component: () => import('@/views/kb/KbListView.vue'),
        meta: { title: '知识库' },
      },
      {
        path: 'kb/:id',
        name: 'kb-detail',
        component: () => import('@/views/kb/KbDetailView.vue'),
        meta: { title: '知识库详情' },
      },
      // ---- 资源管理 ----
      {
        path: 'agents',
        name: 'agents',
        component: () => import('@/views/agent/AgentListView.vue'),
        meta: { title: '数字员工' },
      },
      {
        path: 'mcps',
        name: 'mcps',
        component: () => import('@/views/mcp/McpListView.vue'),
        meta: { title: 'MCP 管理' },
      },
      {
        path: 'skills',
        name: 'skills',
        component: () => import('@/views/skill/SkillListView.vue'),
        meta: { title: 'Skill 管理' },
      },
      {
        path: 'models',
        name: 'models',
        component: () => import('@/views/model/ModelListView.vue'),
        meta: { title: '模型配置' },
      },
      // ---- 组织管理（org admin / 权限码控制，前端按 profile 隐藏） ----
      {
        path: 'admin/departments',
        name: 'admin-departments',
        component: () => import('@/views/admin/DepartmentView.vue'),
        meta: { title: '部门管理' },
      },
      {
        path: 'admin/roles',
        name: 'admin-roles',
        component: () => import('@/views/admin/RoleView.vue'),
        meta: { title: '角色管理' },
      },
      {
        path: 'admin/users',
        name: 'admin-users',
        component: () => import('@/views/admin/UserView.vue'),
        meta: { title: '用户管理' },
      },
      {
        path: 'admin/assistant-defaults',
        name: 'admin-assistant-defaults',
        component: () => import('@/views/admin/AssistantDefaultsView.vue'),
        meta: { title: '助理默认配置' },
      },
    ],
  },
  {
    path: '/:pathMatch(.*)*',
    name: 'not-found',
    component: () => import('@/views/error/NotFound.vue'),
    meta: { title: '404' },
  },
]

const router = createRouter({
  history: createWebHistory(),
  routes,
})

// ---- 统一路由守卫：未登录跳登录页，登录后回跳 ----
router.beforeEach((to) => {
  const userStore = useUserStore()
  document.title = to.meta.title ? `${to.meta.title} · AI Agent` : 'AI Agent'

  if (WHITE_LIST.includes(to.path)) {
    // 已登录访问登录页，直接进首页
    if (userStore.isLoggedIn && to.path === '/login') return { path: '/chat' }
    return true
  }

  if (!userStore.isLoggedIn) {
    return { path: '/login', query: { redirect: to.fullPath } }
  }

  return true
})

export default router
