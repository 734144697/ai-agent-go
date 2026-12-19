import { defineStore } from 'pinia'
import { login as loginApi, logout as logoutApi, getProfile as getProfileApi } from '@/api/auth'

const TOKEN_KEY = 'agent_token'
const USER_KEY = 'agent_user'

/**
 * 统一鉴权 store
 * - token 持久化到 localStorage（刷新不丢）
 * - login / logout / clearAuth 统一入口，页面不要自己操作 token
 */
export const useUserStore = defineStore('user', {
  state: () => ({
    token: localStorage.getItem(TOKEN_KEY) || '',
    userInfo: JSON.parse(localStorage.getItem(USER_KEY) || 'null'),
  }),

  getters: {
    isLoggedIn: (state) => !!state.token,
    /** 显示名（profile 返回 name；旧缓存里可能是 username） */
    displayName: (state) => state.userInfo?.name || state.userInfo?.username || '用户',
    /** 是否企业管理员（组织管理菜单显隐） */
    isOrgAdmin: (state) => !!state.userInfo?.isOrgAdmin,
  },

  actions: {
    /** 功能权限判定（org admin 直通） */
    can(perm) {
      if (!this.userInfo) return false
      if (this.userInfo.isOrgAdmin) return true
      const perms = this.userInfo.permissions || []
      return perms.includes(perm)
    },
    setAuth(token, userInfo) {
      this.token = token
      this.userInfo = userInfo || null
      localStorage.setItem(TOKEN_KEY, token)
      if (userInfo) localStorage.setItem(USER_KEY, JSON.stringify(userInfo))
    },

    /** 401 等场景：静默清理凭证，不调后端 */
    clearAuth() {
      this.token = ''
      this.userInfo = null
      localStorage.removeItem(TOKEN_KEY)
      localStorage.removeItem(USER_KEY)
    },

    /** 登录：成功后凭证写入 store，由调用方负责跳转 */
    async login(username, password) {
      const data = await loginApi({ username, password })
      // 兼容后端只返回 token 或 { token, user } 两种形态
      this.setAuth(data.token, data.user || data.userInfo || null)
      // 登录响应的 user 不含权限信息（isOrgAdmin/permissions），统一补拉完整 profile
      await this.fetchProfile().catch(() => {})
      return this.userInfo
    },

    /** 登出：通知后端失效 + 清理本地（后端失败不影响本地登出） */
    async logout() {
      try {
        await logoutApi()
      } catch { /* 后端登出失败也要完成本地登出 */ }
      this.clearAuth()
    },

    /** 拉取当前用户信息（路由守卫刷新后恢复用） */
    async fetchProfile() {
      this.userInfo = await getProfileApi()
      localStorage.setItem(USER_KEY, JSON.stringify(this.userInfo))
      return this.userInfo
    },
  },
})
