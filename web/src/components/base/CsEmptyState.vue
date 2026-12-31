<script setup lang="ts">
/** 空态：图标 + 标题 + 说明 + 可选操作。 */
withDefaults(
  defineProps<{
    title: string
    description?: string
  }>(),
  {
    title: '',
    description: undefined,
  },
)
</script>

<template>
  <div
    class="flex flex-col items-start gap-3 rounded-[var(--radius-md)] border border-dashed border-[var(--border)] bg-[var(--surface)] px-6 py-10"
  >
    <p class="text-[length:var(--text-lg)] font-semibold text-[var(--ink)]">{{ title }}</p>
    <p
      v-if="description"
      class="max-w-[var(--measure)] text-[length:var(--text-base)] text-[var(--ink-muted)]"
    >
      {{ description }}
    </p>
    <div v-if="$slots.actions" class="mt-1 flex gap-2">
      <slot name="actions" />
    </div>
  </div>
</template>
