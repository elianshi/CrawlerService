<script setup lang="ts">
/** 多行文本输入 + 计数（n / max），计数满时转 warning 色。 */
const props = withDefaults(
  defineProps<{
    modelValue: string
    id?: string
    rows?: number
    placeholder?: string
    invalid?: boolean
    describedBy?: string
    maxlength?: number
    disabled?: boolean
  }>(),
  {
    modelValue: '',
    id: undefined,
    rows: 3,
    placeholder: undefined,
    invalid: false,
    describedBy: undefined,
    maxlength: undefined,
    disabled: false,
  },
)

const emit = defineEmits<{ 'update:modelValue': [string] }>()
</script>

<template>
  <div class="flex flex-col gap-1">
    <textarea
      :id="props.id"
      :value="props.modelValue"
      :rows="props.rows"
      :placeholder="props.placeholder"
      :maxlength="props.maxlength"
      :class="[
        'cs-focus w-full resize-y rounded-[var(--radius-sm)] border bg-[var(--surface)] px-3 py-2 text-[length:var(--text-base)] leading-[var(--leading-base)] text-[var(--ink)] placeholder:text-[var(--ink-faint)] transition-colors duration-[var(--dur-2)] disabled:opacity-60',
        props.invalid ? 'border-[var(--danger)]' : 'border-[var(--border-strong)]',
      ]"
      :disabled="props.disabled"
      :aria-invalid="props.invalid || undefined"
      :aria-describedby="props.describedBy || undefined"
      @input="emit('update:modelValue', ($event.target as HTMLTextAreaElement).value)"
    />
    <p
      v-if="props.maxlength"
      class="self-end text-[length:var(--text-xs)] leading-[var(--leading-xs)]"
      :class="
        props.modelValue.length >= props.maxlength
          ? 'text-[var(--warning)]'
          : 'text-[var(--ink-faint)]'
      "
    >
      {{ props.modelValue.length }} / {{ props.maxlength }}
    </p>
  </div>
</template>
