<template>
  <PageShell title="助理默认配置" subtitle="新用户的助理创建时自动继承这些绑定，用户可在自己的助理设置里调整">
    <div class="defaults-panel panel" v-loading="loading">
      <div class="form-row">
        <label class="form-label">默认技能</label>
        <el-select v-model="skillIds" multiple placeholder="不绑定技能" filterable style="width: 100%">
          <el-option v-for="s in skills" :key="s.id" :label="s.name" :value="String(s.id)" />
        </el-select>
      </div>
      <div class="form-row">
        <label class="form-label">默认 MCP 连接</label>
        <el-select v-model="mcpIds" multiple placeholder="不绑定 MCP" filterable style="width: 100%">
          <el-option v-for="m in mcps" :key="m.id" :label="m.name" :value="String(m.id)" />
        </el-select>
      </div>
      <div class="actions">
        <el-button type="primary" :loading="saving" @click="save">保存</el-button>
      </div>
    </div>
  </PageShell>
</template>

<script setup>
import { onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import PageShell from '@/components/PageShell.vue'
import { listSkills } from '@/api/skill'
import { listMcps } from '@/api/mcp'
import { getAssistantDefaults, setAssistantDefaults } from '@/api/assistant'

const loading = ref(false)
const saving = ref(false)
const skills = ref([])
const mcps = ref([])
const skillIds = ref([])
const mcpIds = ref([])

onMounted(async () => {
  loading.value = true
  try {
    const [skillList, mcpList, defaults] = await Promise.all([listSkills(), listMcps(), getAssistantDefaults()])
    skills.value = skillList || []
    mcps.value = mcpList || []
    skillIds.value = (defaults?.skillIds || []).map(String)
    mcpIds.value = (defaults?.mcps || []).map((m) => String(m.mcpId))
  } catch (err) {
    console.warn('[assistant-defaults] 加载失败', err)
  } finally {
    loading.value = false
  }
})

async function save() {
  saving.value = true
  try {
    await setAssistantDefaults({
      skillIds: skillIds.value,
      mcps: mcpIds.value.map((id) => ({ mcpId: id, toolWhitelist: [] })),
    })
    ElMessage.success('默认绑定已保存')
  } catch (err) {
    console.warn('[assistant-defaults] 保存失败', err)
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.panel {
  max-width: 560px;
  background: #fff;
  border: 1px solid var(--app-border);
  border-radius: 12px;
  padding: 20px;
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.form-row {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.form-label {
  font-size: 13px;
  font-weight: 500;
  color: var(--app-text-1);
}
.actions {
  display: flex;
  justify-content: flex-end;
}
</style>
