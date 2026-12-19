<template>
  <el-dialog
    :model-value="visible"
    title="助理设置"
    width="600px"
    :close-on-click-modal="false"
    @update:model-value="$emit('update:visible', $event)"
  >
    <el-tabs v-model="tab">
      <!-- ==================== 能力 ==================== -->
      <el-tab-pane label="能力" name="ability">
        <div v-loading="loading" class="ability-form">
          <div class="form-row">
            <label class="form-label">人设指令</label>
            <el-input
              v-model="form.systemPrompt"
              type="textarea"
              :rows="4"
              maxlength="2000"
              placeholder="助理的系统提示词：性格、职责、回复风格…"
            />
          </div>

          <div class="form-row two-col">
            <div class="col">
              <label class="form-label">模型</label>
              <el-select v-model="form.providerId" placeholder="默认（企业对话模型）" clearable style="width: 100%">
                <el-option v-for="p in providers" :key="p.id" :label="p.name" :value="String(p.id)" />
              </el-select>
            </div>
            <div class="col">
              <label class="form-label">历史压缩
                <el-tooltip content="聊天记录快满时自动压缩成摘要，长对话不中断（完整记录保留在沙箱转录文件中）" placement="top">
                  <el-icon :size="13" class="hint-icon"><QuestionFilled /></el-icon>
                </el-tooltip>
              </label>
              <div class="compress-row">
                <el-switch v-model="form.compressEnabled" />
                <el-input-number
                  v-if="form.compressEnabled"
                  v-model="form.compressTriggerTokens"
                  :min="20000"
                  :step="10000"
                  :controls="false"
                  size="small"
                  style="width: 110px"
                />
                <span v-if="form.compressEnabled" class="compress-unit">tokens 触发</span>
              </div>
            </div>
          </div>

          <div class="form-row two-col">
            <div class="col">
              <label class="form-label">技能</label>
              <el-select v-model="form.skillIds" multiple placeholder="不绑定技能" style="width: 100%">
                <el-option v-for="s in skills" :key="s.id" :label="s.name" :value="String(s.id)" />
              </el-select>
            </div>
            <div class="col">
              <label class="form-label">MCP 连接</label>
              <el-select v-model="form.mcpIds" multiple placeholder="不绑定 MCP" style="width: 100%">
                <el-option v-for="m in mcps" :key="m.id" :label="m.name" :value="String(m.id)" />
              </el-select>
            </div>
          </div>
        </div>
      </el-tab-pane>

      <!-- ==================== 微信连接 ==================== -->
      <el-tab-pane label="微信连接" name="wechat">
        <div class="wechat-pane">
          <!-- 已连接 -->
          <template v-if="wechat.status === 'connected'">
            <div class="wechat-state ok">
              <el-icon :size="18"><CircleCheckFilled /></el-icon>
              <div>
                <p class="state-title">微信已连接</p>
                <p class="state-sub">在微信「文件传输助手」里给助理发消息即可对话；网页端与微信共用同一个助理会话。</p>
              </div>
            </div>
            <el-button type="danger" plain size="small" :loading="wechatBusy" @click="disconnect">断开连接</el-button>
          </template>

          <!-- 扫码中 -->
          <template v-else-if="wechat.status === 'connecting'">
            <div class="wechat-state">
              <img v-if="qrImageSrc" :src="qrImageSrc" alt="微信登录二维码" class="qr-img" />
              <div v-else class="qr-loading"><el-icon class="spin" :size="20"><Loading /></el-icon></div>
              <p class="state-title">{{ qrImageSrc ? '请用微信扫码' : '正在获取二维码…' }}</p>
              <p class="state-sub">扫码后在手机上确认登录；二维码会自动刷新</p>
            </div>
            <el-button size="small" :loading="wechatBusy" @click="disconnect">取消</el-button>
          </template>

          <!-- 未连接 / 失败 -->
          <template v-else>
            <div class="wechat-state">
              <span class="wechat-icon"><el-icon :size="18"><ChatDotRound /></el-icon></span>
              <div>
                <p class="state-title">连接微信</p>
                <p class="state-sub">扫码绑定你的微信后，可以在微信「文件传输助手」里和助理对话（不会自动回复好友与群聊）。</p>
                <p v-if="wechat.error" class="state-error">{{ wechat.error }}</p>
              </div>
            </div>
            <el-button type="primary" size="small" :loading="wechatBusy" @click="connect">连接微信</el-button>
          </template>
        </div>
      </el-tab-pane>
    </el-tabs>

    <template #footer>
      <el-button @click="$emit('update:visible', false)">关闭</el-button>
      <el-button v-if="tab === 'ability'" type="primary" :loading="saving" @click="save">保存</el-button>
    </template>
  </el-dialog>
</template>

<script setup>
import { reactive, ref, watch } from 'vue'
import { ElMessage } from 'element-plus'
import QRCode from 'qrcode'
import { ChatDotRound, CircleCheckFilled, Loading, QuestionFilled } from '@element-plus/icons-vue'
import { getAgent, updateAgent, updateAgentBindings } from '@/api/agent'
import { listSkills } from '@/api/skill'
import { listMcps } from '@/api/mcp'
import { listModelProviders } from '@/api/model'
import {
  assistantWeChatStatus, connectAssistantWeChat, disconnectAssistantWeChat, getAssistantProfile,
} from '@/api/assistant'

const props = defineProps({
  visible: { type: Boolean, default: false },
})
defineEmits(['update:visible'])

const tab = ref('ability')
const loading = ref(false)
const saving = ref(false)
const agentId = ref('')
const providers = ref([])
const skills = ref([])
const mcps = ref([])

const form = reactive({
  systemPrompt: '',
  providerId: '',
  compressEnabled: true,
  compressTriggerTokens: 100000,
  skillIds: [],
  mcpIds: [],
})

const wechat = reactive({ status: 'disconnected', qrData: '', wxId: '', error: '' })
const wechatBusy = ref(false)
let pollTimer = null

// 二维码渲染：后端存的是"编码内容"（https://liteapp.weixin.qq.com/q/...），
// 本地用 qrcode 库生成图片；兼容直接给 data-URI 的形态
const qrImageSrc = ref('')
watch(
  () => wechat.qrData,
  async (data) => {
    if (!data) {
      qrImageSrc.value = ''
      return
    }
    if (data.startsWith('data:')) {
      qrImageSrc.value = data
      return
    }
    try {
      qrImageSrc.value = await QRCode.toDataURL(data, { width: 360, margin: 1 })
    } catch (err) {
      console.warn('[assistant] 二维码生成失败', err)
      qrImageSrc.value = ''
    }
  },
  { immediate: true },
)

watch(() => props.visible, (v) => {
  if (v) {
    load()
    loadWeChat()
  } else {
    stopPoll()
    tab.value = 'ability'
  }
})

async function load() {
  loading.value = true
  try {
    const [profile, skillList, mcpList, providerList] = await Promise.all([
      getAssistantProfile(),
      listSkills(),
      listMcps(),
      listModelProviders(),
    ])
    skills.value = skillList || []
    mcps.value = mcpList || []
    providers.value = (providerList || []).filter((p) => p.modelType === 'chat')
    agentId.value = profile?.agentId || ''
    if (!agentId.value) return
    const detail = await getAgent(agentId.value)
    const a = detail?.agent || {}
    let cfg = {}
    try {
      cfg = JSON.parse(a.modelConfig || '{}')
    } catch {
      /* ignore */
    }
    form.systemPrompt = a.systemPrompt || ''
    form.providerId = cfg.providerId || ''
    form.compressEnabled = !!cfg.compression?.enabled
    form.compressTriggerTokens = cfg.compression?.triggerTokens || 100000
    form.skillIds = (detail?.skillIds || []).map(String)
    form.mcpIds = (detail?.mcps || []).map((m) => String(m.mcpId))
  } catch (err) {
    console.warn('[assistant] 加载设置失败', err)
  } finally {
    loading.value = false
  }
}

async function save() {
  if (!agentId.value) return
  saving.value = true
  try {
    const modelConfig = { providerId: form.providerId || '' }
    if (form.compressEnabled) {
      modelConfig.compression = { enabled: true, triggerTokens: form.compressTriggerTokens || 100000 }
    }
    await updateAgent(agentId.value, {
      systemPrompt: form.systemPrompt,
      modelConfig: JSON.stringify(modelConfig),
    })
    await updateAgentBindings(agentId.value, {
      kbIds: [],
      skillIds: form.skillIds,
      mcps: form.mcpIds.map((id) => ({ mcpId: id, toolWhitelist: [] })),
    })
    ElMessage.success('助理设置已保存')
  } catch (err) {
    console.warn('[assistant] 保存设置失败', err)
  } finally {
    saving.value = false
  }
}

/* ---------- 微信连接 ---------- */

async function loadWeChat() {
  try {
    const s = await assistantWeChatStatus()
    Object.assign(wechat, s || {})
    if (wechat.status === 'connecting') startPoll()
  } catch (err) {
    console.warn('[assistant] 微信状态查询失败', err)
  }
}

async function connect() {
  wechatBusy.value = true
  try {
    await connectAssistantWeChat()
    wechat.status = 'connecting'
    wechat.qrData = ''
    wechat.error = ''
    startPoll()
  } catch (err) {
    console.warn('[assistant] 发起连接失败', err)
  } finally {
    wechatBusy.value = false
  }
}

async function disconnect() {
  wechatBusy.value = true
  try {
    await disconnectAssistantWeChat()
    stopPoll()
    wechat.status = 'disconnected'
    wechat.qrData = ''
    ElMessage.success('已断开微信连接')
  } catch (err) {
    console.warn('[assistant] 断开失败', err)
  } finally {
    wechatBusy.value = false
  }
}

// 扫码轮询：worker 写二维码/终态，前端 1.2s 刷新
function startPoll() {
  stopPoll()
  pollTimer = setInterval(async () => {
    try {
      const s = await assistantWeChatStatus()
      Object.assign(wechat, s || {})
      if (wechat.status === 'connected') {
        stopPoll()
        ElMessage.success('微信连接成功，去「文件传输助手」给助理发条消息吧')
      } else if (wechat.status === 'disconnected') {
        stopPoll() // 超时/失败，错误信息已带回
      }
    } catch {
      /* 静默重试 */
    }
  }, 1200)
}

function stopPoll() {
  if (pollTimer) clearInterval(pollTimer)
  pollTimer = null
}
</script>

<style scoped>
.ability-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 4px 2px;
}
.form-row {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.form-row.two-col {
  flex-direction: row;
  gap: 14px;
}
.form-row.two-col .col {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}
.form-label {
  font-size: 13px;
  font-weight: 500;
  color: var(--app-text-1);
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.hint-icon {
  color: var(--app-text-3);
  cursor: help;
}
.compress-row {
  display: flex;
  align-items: center;
  gap: 10px;
  height: 32px;
}
.compress-unit {
  font-size: 12px;
  color: var(--app-text-3);
}

/* 微信连接 */
.wechat-pane {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 14px;
  padding: 10px 0 4px;
}
.wechat-state {
  display: flex;
  gap: 14px;
  align-items: flex-start;
  width: 100%;
  padding: 16px;
  border: 1px solid var(--app-border);
  border-radius: 12px;
  background: #fafafa;
}
.wechat-state.ok {
  color: #4caf50;
}
.wechat-state .el-icon {
  margin-top: 2px;
  flex-shrink: 0;
}
.wechat-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 38px;
  height: 38px;
  border-radius: 10px;
  background: #e8f5e9;
  color: #4caf50;
  flex-shrink: 0;
}
.wechat-state.ok .el-icon {
  width: 38px;
  height: 38px;
}
.state-title {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--app-text-1);
}
.state-sub {
  margin: 4px 0 0;
  font-size: 12.5px;
  color: var(--app-text-3);
  line-height: 1.6;
}
.state-error {
  margin: 6px 0 0;
  font-size: 12.5px;
  color: #f56c6c;
}
.qr-img {
  width: 200px;
  height: 200px;
  border: 1px solid var(--app-border);
  border-radius: 10px;
  background: #fff;
  display: block;
  margin: 0 auto;
}
.qr-loading {
  width: 200px;
  height: 200px;
  display: flex;
  align-items: center;
  justify-content: center;
  border: 1px solid var(--app-border);
  border-radius: 10px;
  margin: 0 auto;
  color: var(--app-text-3);
}
.wechat-state:has(.qr-img),
.wechat-state:has(.qr-loading) {
  flex-direction: column;
  align-items: center;
  text-align: center;
}
.spin {
  animation: spin 0.9s linear infinite;
}
@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}
</style>
