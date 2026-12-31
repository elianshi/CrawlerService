<script setup lang="ts">
/** 加载态：呼吸圈（prefers-reduced-motion 下静止，见 base.css 与 tokens 的 --pulse-period）。 */
withDefaults(defineProps<{ label?: string }>(), { label: '加载中' })
</script>

<template>
  <span
    class="inline-flex items-center gap-2 text-[length:var(--text-sm)] text-[var(--ink-muted)]"
    role="status"
  >
    <span
      class="inline-block size-3 animate-[pulse_var(--pulse-period)_var(--ease-standard)_infinite] rounded-full bg-[var(--brand)]"
      aria-hidden="true"
    />
    {{ label }}
  </span>
</template>
