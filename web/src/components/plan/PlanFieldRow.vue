<script setup lang="ts">
/**
 * 字段行（u2-plan-review.md §3）：label · 值 · 来源标记 · 可选编辑入口。
 * 只读字段无编辑入口；白名单字段由父组件传 editable 并渲染控件。
 */
withDefaults(
  defineProps<{
    label: string
    /** 值的呈现：mono 用于数字/URL/模式 */
    mono?: boolean
    /** 来源标记：模型 / 人工 / 自动修订 / 来自你的输入 */
    source?: 'model' | 'human' | 'auto' | 'user_input'
    /** 无直接证据（模型结论但 evidence 为空） */
    noEvidence?: boolean
    fieldPath?: string
  }>(),
  {
    label: '',
    mono: false,
    source: undefined,
    noEvidence: false,
    fieldPath: undefined,
  },
)

const sourceLabel: Record<string, string> = {
  model: '模型',
  human: '人工',
  auto: '自动修订',
  user_input: '来自你的输入',
}
</script>

<template>
  <div
    class="flex flex-wrap items-baseline gap-x-3 gap-y-1 border-b border-[var(--border)] py-2 last:border-b-0"
    :data-testid="fieldPath ? `u2-field-${fieldPath}` : undefined"
  >
    <span class="min-w-32 text-[length:var(--text-sm)] text-[var(--ink-muted)]">{{ label }}</span>
    <span
      :class="[
        'flex-1 text-[length:var(--text-base)] text-[var(--ink)]',
        mono ? 'font-mono text-[length:var(--text-sm)] break-all' : '',
      ]"
    >
      <slot />
    </span>
    <span
      v-if="source"
      class="rounded-[var(--radius-xs)] bg-[var(--surface-2)] px-1.5 text-[length:var(--text-xs)] text-[var(--ink-muted)]"
    >
      {{ sourceLabel[source] }}
    </span>
    <span v-if="noEvidence" class="text-[length:var(--text-xs)] text-[var(--warning)]">
      {{ $slots.noEvidenceText ? $slots.noEvidenceText : '无直接证据' }}
    </span>
    <slot name="actions" />
  </div>
</template>
