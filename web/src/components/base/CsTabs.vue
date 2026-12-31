<script setup lang="ts">
import { computed, ref } from 'vue'

/**
 * 页签（roving tabindex + aria-selected + 方向键）。受控：v-model:active。
 */
const props = withDefaults(
  defineProps<{
    tabs: { id: string; label: string; badge?: string }[]
    active: string
  }>(),
  {},
)
const emit = defineEmits<{ 'update:active': [string] }>()

const listEl = ref<HTMLElement | null>(null)

const activeIndex = computed(() => props.tabs.findIndex((tab) => tab.id === props.active))

function select(id: string) {
  emit('update:active', id)
}

function onKeydown(event: KeyboardEvent) {
  if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return
  event.preventDefault()
  const current = activeIndex.value < 0 ? 0 : activeIndex.value
  let next = current
  if (event.key === 'ArrowRight') next = (current + 1) % props.tabs.length
  else if (event.key === 'ArrowLeft') next = (current - 1 + props.tabs.length) % props.tabs.length
  else if (event.key === 'Home') next = 0
  else if (event.key === 'End') next = props.tabs.length - 1
  const target = props.tabs[next]
  if (target) {
    select(target.id)
    requestAnimationFrame(() => {
      listEl.value?.querySelector<HTMLElement>(`[data-tab="${target.id}"]`)?.focus()
    })
  }
}
</script>

<template>
  <div
    ref="listEl"
    role="tablist"
    class="flex gap-1 border-b border-[var(--border)]"
    @keydown="onKeydown"
  >
    <button
      v-for="tab in props.tabs"
      :id="`tab-${tab.id}`"
      :key="tab.id"
      :data-tab="tab.id"
      type="button"
      role="tab"
      :aria-selected="tab.id === props.active"
      :aria-controls="`panel-${tab.id}`"
      :tabindex="tab.id === props.active ? 0 : -1"
      class="cs-focus -mb-px border-b-2 px-3 py-2 text-[length:var(--text-base)] transition-colors duration-[var(--dur-2)]"
      :class="
        tab.id === props.active
          ? 'border-[var(--brand)] text-[var(--ink)]'
          : 'border-transparent text-[var(--ink-muted)] hover:text-[var(--ink)]'
      "
      @click="select(tab.id)"
    >
      {{ tab.label }}
      <span
        v-if="tab.badge"
        class="ml-1 rounded-[var(--radius-xs)] bg-[var(--surface-2)] px-1 text-[length:var(--text-xs)]"
        >{{ tab.badge }}</span
      >
    </button>
  </div>
</template>
