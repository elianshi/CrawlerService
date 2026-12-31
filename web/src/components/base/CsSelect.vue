<script setup lang="ts">
/** 下拉选择。选项由 props 提供（值 + 标签）。 */
const props = withDefaults(
  defineProps<{
    modelValue: string
    id?: string
    options: { value: string; label: string }[]
    placeholder?: string
    disabled?: boolean
    describedBy?: string
  }>(),
  {
    modelValue: '',
    id: undefined,
    options: () => [],
    placeholder: undefined,
    disabled: false,
    describedBy: undefined,
  },
)
const emit = defineEmits<{ 'update:modelValue': [string] }>()
</script>

<template>
  <select
    :id="props.id"
    :value="props.modelValue"
    :disabled="props.disabled"
    :aria-describedby="props.describedBy || undefined"
    class="cs-focus w-full rounded-[var(--radius-sm)] border border-[var(--border-strong)] bg-[var(--surface)] px-3 py-2 text-[length:var(--text-base)] text-[var(--ink)] disabled:opacity-60"
    @change="emit('update:modelValue', ($event.target as HTMLSelectElement).value)"
  >
    <option v-if="props.placeholder" value="">{{ props.placeholder }}</option>
    <option v-for="option in props.options" :key="option.value" :value="option.value">
      {{ option.label }}
    </option>
  </select>
</template>
