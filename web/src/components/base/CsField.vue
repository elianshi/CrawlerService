<script setup lang="ts">
/**
 * 表单字段外壳：label + 帮助说明 + 错误（aria-describedby / aria-invalid 由使用方绑定到控件）。
 * 约定：错误文案为人话；下面另附 mono 错误码与请求号（见 ErrorSummary）。
 */
const props = withDefaults(
  defineProps<{
    label: string
    hint?: string
    required?: boolean
    /** 控件 id（用于 aria-describedby / label for） */
    forId?: string
    errorId?: string
    hintId?: string
  }>(),
  {
    label: '',
    hint: undefined,
    required: false,
    forId: undefined,
    errorId: undefined,
    hintId: undefined,
  },
)
</script>

<template>
  <div class="flex flex-col gap-[var(--space-2)]">
    <label :for="props.forId" class="text-[length:var(--text-base)] font-medium text-[var(--ink)]">
      {{ props.label }}
      <span v-if="props.required" class="text-[var(--danger)]" aria-hidden="true"> *</span>
      <span v-if="props.required" class="sr-only">必填</span>
    </label>
    <slot />
    <p
      v-if="props.hint"
      :id="props.hintId"
      class="text-[length:var(--text-sm)] leading-[var(--leading-sm)] text-[var(--ink-faint)]"
    >
      {{ props.hint }}
    </p>
    <slot name="error" />
  </div>
</template>
