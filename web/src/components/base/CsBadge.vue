<script setup lang="ts">
/** 角标/标签：tone 控制语义色（info/success/warning/danger/neutral/seal）。 */
const props = withDefaults(
  defineProps<{ tone?: 'info' | 'success' | 'warning' | 'danger' | 'neutral' | 'seal' }>(),
  {
    tone: 'neutral',
  },
)

const toneClass: Record<string, string> = {
  info: 'bg-[var(--info-tint)] text-[var(--info)]',
  success: 'bg-[var(--success-tint)] text-[var(--success)]',
  warning: 'bg-[var(--warning-tint)] text-[var(--warning)]',
  danger: 'bg-[var(--danger-tint)] text-[var(--danger)]',
  neutral: 'bg-[var(--surface-2)] text-[var(--ink-muted)]',
  seal: 'bg-[var(--seal-tint)] text-[var(--seal-on-paper)]',
}
</script>

<template>
  <span
    :class="[
      'inline-flex items-center gap-1 rounded-[var(--radius-xs)] px-2 py-0.5 text-[length:var(--text-xs)] leading-[var(--leading-xs)] font-medium',
      toneClass[props.tone],
    ]"
  >
    <slot />
  </span>
</template>
