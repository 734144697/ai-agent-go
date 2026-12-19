import { defineStore } from 'pinia'
import { listConversations } from '@/api/chat'

/**
 * 会话列表全局 store：侧边栏（BasicLayout）与聊天页（ChatView）共享。
 *
 * 存在的意义是跨组件响应式同步——聊天页首轮对话后 AI 自动命名（done 事件带 title）、
 * 懒创建会话、删除会话时，侧边栏即时更新，不再靠路由 query 变化重拉列表。
 */
export const useConversationStore = defineStore('conversation', {
  state: () => ({
    conversations: [],
    loaded: false,
  }),
  getters: {
    // 快速会话（未分组到项目）
    quickConversations: (state) => state.conversations.filter((c) => !c.projectId),
  },
  actions: {
    /** 拉取全部会话（force=false 且已加载过则跳过） */
    async loadConversations(force = false) {
      if (this.loaded && !force) return
      try {
        this.conversations = (await listConversations()) || []
        this.loaded = true
      } catch (err) {
        // 后端未就绪时侧边栏留空即可，不要打断页面
        console.warn('[conversationStore] 加载会话列表失败', err)
      }
    },
    /** 新建会话后本地插入（置顶展示） */
    addConversation(conv) {
      this.conversations.unshift({
        id: conv.id,
        title: conv.title,
        projectId: conv.projectId,
        agentId: conv.agentId || null,
      })
    },
    /** 删除会话后本地移除 */
    removeConversation(id) {
      this.conversations = this.conversations.filter((c) => String(c.id) !== String(id))
    },
    /** AI 自动命名 / 重命名后更新标题 */
    renameConversation(id, title) {
      const conv = this.conversations.find((c) => String(c.id) === String(id))
      if (conv) conv.title = title
    },
    /** 切换会话智能体（下一轮消息生效） */
    setConversationAgent(id, agentId) {
      const conv = this.conversations.find((c) => String(c.id) === String(id))
      if (conv) conv.agentId = agentId
    },
  },
})
