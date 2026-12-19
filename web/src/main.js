import { createApp } from 'vue'
import { createPinia } from 'pinia'
import ElementPlus from 'element-plus'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import 'element-plus/dist/index.css'
import ElementPlusX from 'vue-element-plus-x'

import App from './App.vue'
import router from './router'
import { normalizeError, showError } from './utils/error'
import './styles/index.css'

const app = createApp(App)

app.use(createPinia())
app.use(router)
app.use(ElementPlus, { locale: zhCn })
app.use(ElementPlusX)

// 全局兜底：未被 catch 的异常统一提示，不让页面白屏
app.config.errorHandler = (err) => {
  console.error('[global-error]', err)
  showError(normalizeError(err).message)
}

app.mount('#app')
