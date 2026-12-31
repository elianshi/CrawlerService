<script setup lang="ts">
import { RouterLink } from 'vue-router'
import { useSessionStore } from '../../stores/session'
import { texts } from '../../i18n/texts'

const session = useSessionStore()
</script>

<template>
  <header
    class="sticky top-0 z-[var(--z-header)] h-[var(--header-h)] border-b border-[var(--border)] bg-[var(--surface)]"
  >
    <div
      class="mx-auto flex h-full w-full items-center justify-between gap-4 px-[var(--gutter-sm)] lg:px-[var(--gutter-lg)]"
      style="max-width: var(--content-max)"
    >
      <RouterLink to="/" class="cs-focus flex items-baseline gap-2 rounded-[var(--radius-xs)]">
        <span
          class="font-mono text-[length:var(--text-sm)] tracking-[var(--tracking-wide)] text-[var(--ink-faint)]"
        >
          CRAWLERSERVICE
        </span>
        <span class="text-[length:var(--text-sm)] text-[var(--ink-muted)]">CONSOLE</span>
      </RouterLink>

      <button
        type="button"
        class="cs-focus rounded-[var(--radius-sm)] border border-[var(--border-strong)] px-3 py-1.5 text-[length:var(--text-sm)] text-[var(--ink)] hover:bg-[var(--surface-2)]"
        :aria-label="`${texts.app.theme}：${session.theme === 'dark' ? '暗色' : '亮色'}，点击切换`"
        @click="session.toggleTheme()"
      >
        {{ session.theme === 'dark' ? '☾ 暗色' : '☀ 亮色' }}
      </button>
    </div>
  </header>
</template>
