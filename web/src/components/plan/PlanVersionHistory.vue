<script setup lang="ts">
import { computed } from 'vue'
import { formatDateTime } from '../../api/types'
import { texts } from '../../i18n/texts'
import type { RevisionItem } from '../../api/types'

/**
 * 版本历史（u2-plan-review.md §09 / §4.3；T-P1-25/28）：倒序时间线，当前版本高亮；
 * 「查看差异」用 DiffView 与当前版本对比；「切换到该版本」由父组件处理（?version=n 只读）。
 */
const props = withDefaults(
  defineProps<{
    revisions: RevisionItem[]
    currentVersion: number
  }>(),
  {},
)

const emit = defineEmits<{ diff: [version: number]; switch: [version: number] }>()

const sorted = computed(() => [...props.revisions].sort((a, b) => b.version - a.version))

function sourceLabel(source: string): string {
  const key = source as keyof typeof texts.u2.version.source
  return key in texts.u2.version.source ? texts.u2.version.source[key] : source
}
</script>

<template>
  <ol class="flex flex-col gap-2">
    <li
      v-for="item in sorted"
      :id="`u2-version-row-${item.version}`"
      :key="item.version"
      class="flex flex-wrap items-center gap-2 rounded-[var(--radius-xs)] px-2 py-1.5"
      :class="item.version === props.currentVersion ? 'bg-[var(--brand-tint)]' : ''"
    >
      <span class="font-mono text-[length:var(--text-sm)] text-[var(--ink)]"
        >v{{ item.version }}</span
      >
      <span class="text-[length:var(--text-sm)] text-[var(--ink-muted)]">{{
        sourceLabel(item.source)
      }}</span>
      <span v-if="item.round" class="font-mono text-[length:var(--text-xs)] text-[var(--ink-faint)]"
        >轮 {{ item.round }}</span
      >
      <span class="font-mono text-[length:var(--text-xs)] text-[var(--ink-faint)]">{{
        formatDateTime(item.created_at)
      }}</span>
      <span v-if="item.note" class="text-[length:var(--text-sm)] text-[var(--ink-muted)]">{{
        item.note
      }}</span>
      <span
        v-if="item.version === props.currentVersion"
        class="text-[length:var(--text-xs)] text-[var(--brand)]"
      >
        {{ texts.u2.version.current }}
      </span>
      <span class="ml-auto flex gap-2">
        <button
          v-if="item.version !== props.currentVersion && item.changes?.length"
          type="button"
          class="cs-focus rounded-[var(--radius-xs)] text-[length:var(--text-sm)] text-[var(--brand)] underline"
          :data-testid="`u2-version-diff-${item.version}`"
          @click="emit('diff', item.version)"
        >
          {{ texts.u2.version.diff }}
        </button>
        <button
          v-if="item.version !== props.currentVersion"
          type="button"
          class="cs-focus rounded-[var(--radius-xs)] text-[length:var(--text-sm)] text-[var(--brand)] underline"
          :data-testid="`u2-version-switch-${item.version}`"
          @click="emit('switch', item.version)"
        >
          {{ texts.u2.version.switch }}
        </button>
      </span>
    </li>
  </ol>
</template>
