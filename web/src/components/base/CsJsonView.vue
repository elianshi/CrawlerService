<script setup lang="ts">
/**
 * 只读 JSON/对象展示（等宽 + 可折叠）。用于 raw 字段（如 metadata_map、validation）。
 * 一律 textContent（禁 v-html），网页/模型产出按不可信数据呈现。
 */
const props = withDefaults(defineProps<{ value: unknown; label?: string; collapsed?: boolean }>(), {
  value: undefined,
  label: undefined,
  collapsed: true,
})
</script>

<template>
  <details
    :open="!props.collapsed"
    class="rounded-[var(--radius-sm)] border border-[var(--border)] bg-[var(--code-bg)]"
  >
    <summary
      class="cs-focus cursor-pointer px-3 py-2 text-[length:var(--text-sm)] text-[var(--code-ink)]"
    >
      {{ props.label ?? '原始字段' }}
    </summary>
    <pre
      class="overflow-x-auto px-3 pb-3 text-[length:var(--text-xs)] leading-[var(--leading-xs)] text-[var(--code-ink)]"
      >{{ JSON.stringify(props.value, null, 2) }}</pre>
  </details>
</template>
