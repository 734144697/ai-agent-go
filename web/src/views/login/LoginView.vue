<template>
  <div class="login-page">
    <div class="login-card">
      <div class="login-brand">
        <span class="brand-mark login-mark">
          <el-icon :size="18"><MagicStick /></el-icon>
        </span>
        <h1 class="login-title">AI Agent</h1>
        <p class="login-sub">登录后开始你的第一次对话</p>
      </div>
      <el-form
        ref="formRef"
        :model="form"
        :rules="rules"
        label-position="top"
        size="large"
        @keyup.enter="handleLogin"
      >
        <el-form-item label="用户名" prop="username">
          <el-input v-model="form.username" placeholder="请输入用户名" :prefix-icon="User" clearable />
        </el-form-item>
        <el-form-item label="密码" prop="password">
          <el-input
            v-model="form.password"
            type="password"
            placeholder="请输入密码"
            :prefix-icon="Lock"
            show-password
          />
        </el-form-item>
        <el-form-item :error="loginError" class="login-action">
          <el-button class="login-btn" type="primary" :loading="submitting" @click="handleLogin">
            登 录
          </el-button>
        </el-form-item>
      </el-form>
    </div>
  </div>
</template>

<script setup>
import { reactive, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Lock, MagicStick, User } from '@element-plus/icons-vue'
import { useUserStore } from '@/stores/user'
import { normalizeError } from '@/utils/error'

const route = useRoute()
const router = useRouter()
const userStore = useUserStore()

const formRef = ref(null)
const submitting = ref(false)
const loginError = ref('')

const form = reactive({ username: '', password: '' })
const rules = {
  username: [{ required: true, message: '请输入用户名', trigger: 'blur' }],
  password: [{ required: true, message: '请输入密码', trigger: 'blur' }],
}

async function handleLogin() {
  // 登录接口在 request.js 中被标记为静默，错误由本页自行展示
  loginError.value = ''
  try {
    await formRef.value.validate()
  } catch {
    return
  }

  submitting.value = true
  try {
    await userStore.login(form.username, form.password)
    router.push(String(route.query.redirect || '/chat'))
  } catch (err) {
    loginError.value = normalizeError(err).message
  } finally {
    submitting.value = false
  }
}
</script>

<style scoped>
.login-page {
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--app-sidebar-bg);
}
.login-card {
  width: 400px;
  padding: 40px 36px 26px;
  background: #fff;
  border: 1px solid var(--app-border);
  border-radius: 20px;
  box-shadow: 0 12px 40px rgba(0, 0, 0, 0.06);
}
.login-brand {
  text-align: center;
  margin-bottom: 28px;
}
.login-mark {
  width: 44px;
  height: 44px;
  border-radius: 13px;
}
.login-title {
  margin: 16px 0 6px;
  font-size: 22px;
  font-weight: 600;
  letter-spacing: -0.01em;
  color: var(--app-text-1);
}
.login-sub {
  margin: 0;
  font-size: 13px;
  color: var(--app-text-3);
}
.login-action {
  margin-bottom: 0;
}
.login-btn {
  width: 100%;
  border-radius: 10px;
}
</style>
