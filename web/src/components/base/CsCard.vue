<script setup lang="ts">
/** 卡片容器：标题 + 可选右上操作区 + 内容。 */
const props = withDefaults(
  defineProps<{
    title?: string
    subtitle?: string
    as?: 'section' | 'div' | 'article'
  }>(),
  { title: undefined, subtitle: undefined, as: 'section' },
)
</script>

<template>
  <component
    :is="props.as"
    class="rounded-[var(--radius-md)] border border-[var(--border)] bg-[var(--surface)] shadow-[var(--shadow-pop)]"
  >
    <header
      v-if="title || $slots.actions"
      class="flex items-start justify-between gap-3 border-b border-[var(--border)] px-4 py-3"
    >
      <div>
        <h2 v-if="title" class="text-[length:var(--text-lg)] leading-[var(--leading-lg)]">
          {{ title }}
        </h2>
        <p v-if="subtitle" class="mt-1 text-[length:var(--text-sm)] text-[var(--ink-muted)]">
          {{ subtitle }}
        </p>
      </div>
      <div v-if="$slots.actions" class="flex shrink-0 items-center gap-2">
        <slot name="actions" />
      </div>
    </header>
    <div class="px-4 py-3">
      <slot />
    </div>
  </component>
</template>
