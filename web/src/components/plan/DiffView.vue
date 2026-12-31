<script setup lang="ts">
import { computed } from 'vue'
import CsButton from '../base/CsButton.vue'
import CsDialog from '../base/CsDialog.vue'
import { formatDateTime } from '../../api/types'
import type { RevisionItem } from '../../api/types'

/**
 * 差异对话框（u2-plan-review.md §5.1 DiffView）：字段路径 mono + 删除线旧值 + 新值 + 原因；
 * 数据来自 revision.changes（原值/新值/原因）。顶部显示 note 与时间。
 */
const props = defineProps<{
  open: boolean
  revision: RevisionItem | null
  compareTo?: number
}>()

const emit = defineEmits<{ close: [] }>()

const changes = computed(() => props.revision?.changes ?? [])

function changeText(value: unknown): string {
  if (value === undefined) return '—'
  if (typeof value === 'string') return value
  return JSON.stringify(value)
}
</script>

<template>
  <CsDialog
    :open="props.open"
    :title="`与 v${props.compareTo ?? ''} 的差异`"
    initial-focus="cancel"
    data-testid="u2-diff-dialog"
    @close="emit('close')"
  >
    <template #actions>
      <CsButton variant="primary" @click="emit('close')">关闭</CsButton>
    </template>
    <div v-if="props.revision" class="flex flex-col gap-3">
      <p class="font-mono text-[length:var(--text-xs)] text-[var(--ink-muted)]">
        v{{ props.revision.version }} · {{ formatDateTime(props.revision.created_at) }}
        <template v-if="props.revision.note"> · {{ props.revision.note }}</template>
      </p>
      <ul class="flex flex-col gap-2">
        <li
          v-for="change in changes"
          :key="change.path"
          class="rounded-[var(--radius-xs)] border border-[var(--border)] p-2"
        >
          <code class="block font-mono text-[length:var(--text-xs)] text-[var(--ink-muted)]">{{
            change.path
          }}</code>
          <p class="mt-1 text-[length:var(--text-sm)]">
            <span
              class="rounded-[var(--radius-xs)] bg-[var(--diff-del-bg)] px-1 font-mono text-[length:var(--text-xs)] text-[var(--diff-del-ink)] line-through"
            >
              {{ changeText(change.old_value) }}
            </span>
            <span class="mx-1 text-[var(--ink-faint)]">→</span>
            <span
              class="rounded-[var(--radius-xs)] bg-[var(--diff-add-bg)] px-1 font-mono text-[length:var(--text-xs)] text-[var(--diff-add-ink)]"
            >
              {{ changeText(change.new_value) }}
            </span>
          </p>
          <p v-if="change.reason" class="mt-1 text-[length:var(--text-sm)] text-[var(--ink-muted)]">
            {{ change.reason }}
          </p>
        </li>
      </ul>
      <p v-if="changes.length === 0" class="text-[length:var(--text-sm)] text-[var(--ink-muted)]">
        该版本没有逐项差异记录。
      </p>
    </div>
  </CsDialog>
</template>
