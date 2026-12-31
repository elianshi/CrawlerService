<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'

/**
 * 对话框：焦点陷阱 + Esc 关闭 + 遮罩点击关闭；初始焦点在第一个可聚焦元素或指定元素。
 * 语义：role="dialog" + aria-modal + aria-labelledby。
 */
const props = withDefaults(
  defineProps<{
    open: boolean
    title: string
    /** 初始焦点目标（'cancel' | 'confirm' | 'first'） */
    initialFocus?: 'cancel' | 'confirm' | 'first'
    closeOnOverlay?: boolean
  }>(),
  { initialFocus: 'cancel', closeOnOverlay: true },
)

const emit = defineEmits<{ close: [] }>()

const dialogEl = ref<HTMLElement | null>(null)
const cancelEl = ref<HTMLElement | null>(null)
const confirmEl = ref<HTMLElement | null>(null)
const titleId = `cs-dialog-title-${Math.random().toString(36).slice(2, 8)}`

function focusables(): HTMLElement[] {
  if (!dialogEl.value) return []
  return [
    ...dialogEl.value.querySelectorAll<HTMLElement>(
      'button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])',
    ),
  ].filter((el) => !el.hasAttribute('disabled'))
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    emit('close')
    return
  }
  if (event.key !== 'Tab') return
  const items = focusables()
  if (items.length === 0) return
  const first = items[0]!
  const last = items[items.length - 1]!
  if (event.shiftKey && document.activeElement === first) {
    event.preventDefault()
    last.focus()
  } else if (!event.shiftKey && document.activeElement === last) {
    event.preventDefault()
    first.focus()
  }
}

function onOverlayClick(event: MouseEvent) {
  if (!props.closeOnOverlay) return
  if (event.target === event.currentTarget) emit('close')
}

watch(
  () => props.open,
  (open) => {
    if (!open) return
    const target =
      props.initialFocus === 'confirm'
        ? confirmEl.value
        : props.initialFocus === 'cancel'
          ? cancelEl.value
          : focusables()[0]
    requestAnimationFrame(() => target?.focus() ?? focusables()[0]?.focus())
  },
)

onMounted(() => document.addEventListener('keydown', onKeydown))
onUnmounted(() => document.removeEventListener('keydown', onKeydown))
</script>

<template>
  <Teleport to="body">
    <div
      v-if="props.open"
      class="fixed inset-0 z-[var(--z-dialog)] flex items-center justify-center bg-[var(--overlay)] p-4"
      @click="onOverlayClick"
    >
      <div
        ref="dialogEl"
        role="dialog"
        aria-modal="true"
        :aria-labelledby="titleId"
        class="w-full max-w-lg rounded-[var(--radius-lg)] bg-[var(--surface)] shadow-[var(--shadow-dialog)]"
      >
        <header class="border-b border-[var(--border)] px-5 py-4">
          <h2
            :id="titleId"
            class="text-[length:var(--text-md)] leading-[var(--leading-md)] font-semibold"
          >
            {{ props.title }}
          </h2>
        </header>
        <div class="px-5 py-4">
          <slot />
        </div>
        <footer class="flex justify-end gap-2 border-t border-[var(--border)] px-5 py-4">
          <button
            ref="cancelEl"
            type="button"
            class="cs-focus rounded-[var(--radius-sm)] border border-[var(--border-strong)] px-4 py-2 text-[length:var(--text-base)] hover:bg-[var(--surface-2)]"
            @click="emit('close')"
          >
            <slot name="cancel-label">取消</slot>
          </button>
          <slot name="actions" :confirm-el="(el: HTMLElement | null) => (confirmEl = el)" />
        </footer>
      </div>
    </div>
  </Teleport>
</template>
