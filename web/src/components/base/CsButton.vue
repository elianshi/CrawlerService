<script setup lang="ts">
/**
 * 基础按钮。变体：primary（墨色实底）/ seal（朱砂，只给「批准」）/ secondary / ghost / danger。
 * 尺寸：sm / md / lg。loading 时 aria-busy 且禁用，防重复提交。
 */
const props = withDefaults(
  defineProps<{
    variant?: 'primary' | 'seal' | 'secondary' | 'ghost' | 'danger'
    size?: 'sm' | 'md' | 'lg'
    loading?: boolean
    disabled?: boolean
    type?: 'button' | 'submit'
    block?: boolean
  }>(),
  {
    variant: 'secondary',
    size: 'md',
    loading: false,
    disabled: false,
    type: 'button',
    block: false,
  },
)

const emit = defineEmits<{ click: [MouseEvent] }>()

const variantClass: Record<string, string> = {
  primary: 'bg-[var(--action)] text-[var(--action-ink)] hover:bg-[var(--action-hover)]',
  seal: 'bg-[var(--seal)] text-[var(--seal-ink)] hover:bg-[var(--seal-hover)]',
  secondary:
    'border border-[var(--border-strong)] bg-[var(--surface)] text-[var(--ink)] hover:bg-[var(--surface-2)]',
  ghost: 'text-[var(--ink-muted)] hover:bg-[var(--surface-2)] hover:text-[var(--ink)]',
  danger: 'border border-[var(--danger)] bg-[var(--danger-tint)] text-[var(--danger)]',
}

const sizeClass: Record<string, string> = {
  sm: 'h-8 gap-1 px-3 text-[length:var(--text-sm)]',
  md: 'h-10 gap-2 px-4 text-[length:var(--text-base)]',
  lg: 'h-12 gap-2 px-5 text-[length:var(--text-md)]',
}
</script>

<template>
  <button
    :type="props.type"
    :class="[
      'cs-focus inline-flex select-none items-center justify-center rounded-[var(--radius-sm)] font-medium transition-colors duration-[var(--dur-2)] ease-[var(--ease-standard)]',
      'disabled:cursor-not-allowed disabled:bg-[var(--action-disabled)] disabled:text-[var(--action-disabled-ink)] disabled:border-transparent',
      variantClass[props.variant],
      sizeClass[props.size],
      props.block ? 'w-full' : '',
    ]"
    :disabled="props.disabled || props.loading"
    :aria-busy="props.loading || undefined"
    @click="emit('click', $event)"
  >
    <span
      v-if="props.loading"
      class="inline-block size-3 animate-spin rounded-full border-2 border-current border-t-transparent"
      aria-hidden="true"
    />
    <span :class="props.loading ? 'opacity-90' : ''"><slot /></span>
  </button>
</template>
