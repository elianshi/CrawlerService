<script setup lang="ts">
import { ref } from 'vue'

/**
 * 分节容器（u2-plan-review.md §3）：mono 编号 + 标题 + 说明 + 可折叠（aria-expanded）。
 * 折叠状态由使用方控制（记录在本地）；标题可聚焦，Enter/Space 切换。
 */
const props = withDefaults(
  defineProps<{
    index: number
    title: string
    description?: string
    sectionId: string
    collapsed?: boolean
  }>(),
  {
    index: 0,
    title: '',
    description: undefined,
    sectionId: '',
    collapsed: false,
  },
)

const emit = defineEmits<{ 'update:collapsed': [boolean] }>()

const isCollapsed = ref(props.collapsed)

function toggle() {
  isCollapsed.value = !isCollapsed.value
  emit('update:collapsed', isCollapsed.value)
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Enter' || event.key === ' ') {
    event.preventDefault()
    toggle()
  }
}
</script>

<template>
  <section
    :id="props.sectionId"
    :aria-labelledby="`u2-section-title-${props.sectionId}`"
    class="border-b border-[var(--border)] py-[var(--space-5)]"
  >
    <header class="flex items-start justify-between gap-3">
      <button
        :id="`u2-section-title-${props.sectionId}`"
        type="button"
        tabindex="0"
        class="cs-focus group flex items-baseline gap-3 rounded-[var(--radius-xs)] text-left"
        :aria-expanded="!isCollapsed"
        :aria-controls="`u2-section-body-${props.sectionId}`"
        :data-testid="`u2-section-${props.sectionId}-toggle`"
        @click="toggle"
        @keydown="onKeydown"
      >
        <span class="font-mono text-[length:var(--text-xs)] text-[var(--ink-faint)]">
          {{ String(props.index).padStart(2, '0') }}
        </span>
        <span class="text-[length:var(--text-lg)] leading-[var(--leading-lg)]">{{
          props.title
        }}</span>
        <span
          aria-hidden="true"
          class="text-[var(--ink-faint)] transition-transform duration-[var(--dur-2)]"
          :class="isCollapsed ? '' : 'rotate-90'"
        >
          ▸
        </span>
      </button>
      <div v-if="$slots.actions" class="flex shrink-0 items-center gap-2">
        <slot name="actions" />
      </div>
    </header>
    <p
      v-if="props.description"
      class="mt-1 pl-8 text-[length:var(--text-sm)] text-[var(--ink-muted)]"
    >
      {{ props.description }}
    </p>
    <div
      v-show="!isCollapsed"
      :id="`u2-section-body-${props.sectionId}`"
      class="mt-[var(--space-4)] pl-8"
      :data-testid="`u2-section-${props.sectionId}`"
    >
      <slot />
    </div>
  </section>
</template>
