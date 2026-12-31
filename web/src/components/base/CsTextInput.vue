<script setup lang="ts">
/** 单行文本输入（继承令牌样式与焦点环）。 */
const props = withDefaults(
  defineProps<{
    modelValue: string
    id?: string
    type?: string
    placeholder?: string
    invalid?: boolean
    describedBy?: string
    autocomplete?: string
    inputMode?: 'text' | 'search' | 'none' | 'tel' | 'url' | 'email' | 'numeric' | 'decimal'
    spellcheck?: boolean
    mono?: boolean
    maxlength?: number
    disabled?: boolean
  }>(),
  {
    type: 'text',
    invalid: false,
    mono: false,
    disabled: false,
    modelValue: '',
    id: undefined,
    placeholder: undefined,
    describedBy: undefined,
    autocomplete: undefined,
    inputMode: undefined,
    spellcheck: undefined,
    maxlength: undefined,
  },
)

const emit = defineEmits<{ 'update:modelValue': [string]; blur: [FocusEvent] }>()
</script>

<template>
  <input
    :id="props.id"
    :value="props.modelValue"
    :type="props.type"
    :placeholder="props.placeholder"
    :class="[
      'cs-focus w-full rounded-[var(--radius-sm)] border bg-[var(--surface)] px-3 py-2 text-[var(--ink)] placeholder:text-[var(--ink-faint)] transition-colors duration-[var(--dur-2)] disabled:opacity-60',
      props.invalid ? 'border-[var(--danger)]' : 'border-[var(--border-strong)]',
      props.mono ? 'font-mono text-[length:var(--text-md)]' : 'text-[length:var(--text-base)]',
    ]"
    :autocomplete="props.autocomplete"
    :inputmode="props.inputMode"
    :spellcheck="props.spellcheck"
    :maxlength="props.maxlength"
    :disabled="props.disabled"
    :aria-invalid="props.invalid || undefined"
    :aria-describedby="props.describedBy || undefined"
    @input="emit('update:modelValue', ($event.target as HTMLInputElement).value)"
    @blur="emit('blur', $event)"
  />
</template>
