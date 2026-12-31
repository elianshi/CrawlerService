<script setup lang="ts">
import { computed } from 'vue'
import CsBadge from '../base/CsBadge.vue'
import { formatDateTime } from '../../api/types'
import { texts } from '../../i18n/texts'
import type { SiteProfile } from '../../api/types'

/**
 * 证据卡列表（u2-plan-review.md §4.1 / §7）：E# + 方法标签 + claim + URL + observed 原文（不可信数据）+ captured_at。
 * observed / description 一律 textContent（禁 v-html）；URL 只在 ^https?:// 时可点。
 * 支持从正文角标进入：highlightId 命中时滚动并高亮、卡获得焦点。
 */
const props = withDefaults(
  defineProps<{
    evidence: SiteProfile['evidence']
    highlightId?: string | null
  }>(),
  {
    evidence: () => [],
    highlightId: null,
  },
)

const METHOD_LABEL: Record<string, string> = {
  robots: 'robots.txt',
  sitemap: 'sitemap',
  llms_txt: 'llms.txt',
  html: 'HTML',
  http_headers: '响应头',
  rendered_dom: '渲染 DOM',
  network_log: '网络日志',
  sample_extract: '抽样抽取',
  human_input: '人工输入',
}

const items = computed(() => props.evidence ?? [])

function isHttpUrl(value: string | null | undefined): boolean {
  return Boolean(value && /^https?:\/\//.test(value))
}
</script>

<template>
  <div class="flex flex-col gap-3">
    <p v-if="items.length === 0" class="text-[length:var(--text-sm)] text-[var(--ink-muted)]">
      {{ texts.u2.evidence.empty }}
    </p>
    <article
      v-for="(item, index) in items"
      :id="`u2-evidence-card-${index + 1}`"
      :key="item.id"
      :data-testid="`u2-evidence-card-${index + 1}`"
      tabindex="-1"
      class="rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] p-3 transition-colors duration-[var(--dur-3)]"
      :class="props.highlightId === item.id ? 'ring-2 ring-[var(--highlight-edge)]' : ''"
    >
      <header class="flex items-center gap-2">
        <span class="font-mono text-[length:var(--text-xs)] text-[var(--ink-faint)]">
          E{{ index + 1 }} · {{ item.id }}
        </span>
        <CsBadge tone="info">{{ METHOD_LABEL[item.method] ?? item.method }}</CsBadge>
      </header>
      <p class="mt-2 text-[length:var(--text-base)] text-[var(--ink)]">{{ item.claim }}</p>
      <a
        v-if="isHttpUrl(item.url)"
        :href="item.url ?? undefined"
        rel="noopener noreferrer nofollow"
        target="_blank"
        class="cs-focus mt-1 block break-all font-mono text-[length:var(--text-xs)]"
      >
        {{ item.url }}
      </a>
      <div
        class="mt-2 rounded-[var(--radius-xs)] bg-[var(--code-bg)] px-3 py-2"
        style="border-left: 2px solid var(--border-strong)"
      >
        <p class="text-[length:var(--text-xs)] text-[var(--ink-faint)]">
          {{ texts.u2.evidence.untrusted }}
        </p>
        <p
          class="mt-1 whitespace-pre-wrap break-words font-mono text-[length:var(--text-xs)] text-[var(--code-ink)]"
        >
          {{ item.observed }}
        </p>
      </div>
      <p
        v-if="'captured_at' in item && item.captured_at"
        class="mt-2 font-mono text-[length:var(--text-xs)] text-[var(--ink-faint)]"
      >
        {{ formatDateTime(item.captured_at as string) }}
      </p>
    </article>
  </div>
</template>
