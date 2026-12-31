import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { configureApi } from '../api/http'

const TOKEN_KEY = 'cs-api-token'

/**
 * 会话：P1 认证方式是静态 Bearer API Key（OpenAPI securitySchemes.BearerAuth），
 * 由环境变量或登录框注入后存 sessionStorage（不入库、不入 URL、不打日志）。
 * 主题偏好同理存 localStorage('cs-theme')，首屏内联脚本预置 data-theme（避免闪白）。
 */
export const useSessionStore = defineStore('session', () => {
  const token = ref<string | null>(readStored(TOKEN_KEY))
  const theme = ref<'light' | 'dark'>(readTheme())

  const hasToken = computed(() => Boolean(token.value))

  function setToken(next: string | null) {
    token.value = next
    if (next) window.sessionStorage.setItem(TOKEN_KEY, next)
    else window.sessionStorage.removeItem(TOKEN_KEY)
    configureApi({ token: next })
  }

  function setTheme(next: 'light' | 'dark') {
    theme.value = next
    window.localStorage.setItem('cs-theme', next)
    applyTheme(next)
  }

  function toggleTheme() {
    setTheme(theme.value === 'dark' ? 'light' : 'dark')
  }

  function readStored(key: string): string | null {
    try {
      return window.sessionStorage.getItem(key)
    } catch {
      return null
    }
  }

  function readTheme(): 'light' | 'dark' {
    const stored = window.localStorage.getItem('cs-theme')
    if (stored === 'light' || stored === 'dark') return stored
    return window.matchMedia?.('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
  }

  function applyTheme(next: 'light' | 'dark') {
    document.documentElement.dataset.theme = next
  }

  // 启动时把令牌与主题接入 API 层与 DOM
  configureApi({ token: token.value })
  applyTheme(theme.value)

  return { token, theme, hasToken, setToken, setTheme, toggleTheme }
})
