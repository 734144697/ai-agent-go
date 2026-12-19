<template>
  <el-drawer
    v-model="visible"
    :title="file?.name || '文件预览'"
    size="56%"
    append-to-body
    destroy-on-close
    class="preview-drawer"
  >
    <div v-loading="loading" class="preview-body">
      <FileViewer
        v-if="visible && file"
        :key="file.fileId"
        :url="previewUrl"
        :filename="file.name"
        :options="viewerOptions"
        @load-start="loading = true"
        @load-complete="loading = false"
      />
    </div>
    <template #footer>
      <div class="preview-footer">
        <span v-if="file?.size" class="preview-size">{{ formatSize(file.size) }}</span>
        <el-button tag="a" :href="downloadUrl" :download="file?.name" target="_blank">
          <el-icon class="mr4"><Download /></el-icon>下载
        </el-button>
      </div>
    </template>
  </el-drawer>
</template>

<script setup>
import { computed, ref } from 'vue'
import { Download } from '@element-plus/icons-vue'
import { FileViewer, setDefaultFullAssetBaseUrl } from '@file-viewer/vue3-full'
import { fileUrl, fileDownloadUrl, formatSize } from '@/utils/files'

/**
 * 文件预览（右侧抽屉，Codex 式）：@file-viewer/vue3-full 统一预览
 * （docx/xlsx/pptx/pdf/图片/代码/压缩包 等 200+ 格式，浏览器端渲染）。
 * filename 必传：预览 URL（/files/:id/content）没有扩展名，
 * viewer 靠 filename 推导格式，缺了会 unsupported-extension（docx 预览空白）。
 * 运行时静态资源已由 file-viewer-copy-assets 复制到 public/file-viewer。
 */
setDefaultFullAssetBaseUrl('/file-viewer/')

const props = defineProps({
  // file: { fileId, name, size, mime }
  file: { type: Object, default: null },
  modelValue: { type: Boolean, default: false },
})
const emit = defineEmits(['update:modelValue'])

const visible = computed({
  get: () => props.modelValue,
  set: (v) => emit('update:modelValue', v),
})
const loading = ref(false)

const previewUrl = computed(() => (props.file ? fileUrl(props.file.fileId) : ''))
const downloadUrl = computed(() => (props.file ? fileDownloadUrl(props.file.fileId) : ''))

const viewerOptions = {
  theme: 'light',
  toolbar: { position: 'top-center' },
}
</script>

<style scoped>
.preview-body {
  height: calc(100vh - 150px);
  overflow: hidden;
  border: 1px solid var(--app-border);
  border-radius: 12px;
  background: #fff;
}
.preview-footer {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 12px;
}
.preview-size {
  margin-right: auto;
  font-size: 12px;
  color: var(--app-text-3);
}
.mr4 {
  margin-right: 4px;
}
</style>

<style>
/* 抽屉内边距收紧，让预览区占满 */
.preview-drawer .el-drawer__body {
  padding: 12px 16px 0;
}
</style>
