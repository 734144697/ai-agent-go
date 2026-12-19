<template>
  <div class="page-shell">
    <header class="page-header">
      <div class="page-header-left">
        <button class="back-btn" title="返回对话" @click="$router.push('/chat')">
          <el-icon :size="16"><ArrowLeft /></el-icon>
        </button>
        <h1 class="page-title">{{ title }}</h1>
        <p v-if="subtitle" class="page-subtitle">{{ subtitle }}</p>
      </div>
      <div class="page-actions">
        <slot name="actions" />
      </div>
    </header>
    <div class="page-body">
      <slot />
    </div>
  </div>
</template>

<script setup>
import { ArrowLeft } from '@element-plus/icons-vue'

defineProps({
  title: { type: String, required: true },
  subtitle: { type: String, default: '' },
})
</script>

<style scoped>
/* 管理页统一外壳：白底 / 顶部工具条 / 内容区限宽滚动 */
.page-shell {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-width: 0;
  background: var(--app-bg);
}
.page-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 14px 28px;
  border-bottom: 1px solid var(--app-border);
  flex-shrink: 0;
}
.page-header-left {
  display: flex;
  align-items: center;
  gap: 14px;
  min-width: 0;
}
.back-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border: 1px solid var(--app-border);
  border-radius: 8px;
  background: var(--app-bg);
  color: var(--app-text-2);
  cursor: pointer;
  flex-shrink: 0;
}
.back-btn:hover {
  background: var(--app-hover);
  color: var(--app-text-1);
}
.page-title {
  margin: 0;
  font-size: 17px;
  font-weight: 600;
  color: var(--app-text-1);
  white-space: nowrap;
}
.page-subtitle {
  margin: 0;
  font-size: 13px;
  color: var(--app-text-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.page-actions {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-shrink: 0;
}
.page-body {
  flex: 1;
  overflow-y: auto;
  padding: 22px 28px 40px;
}
.page-body-narrow {
  max-width: 1080px;
}
</style>
