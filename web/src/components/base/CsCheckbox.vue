<script setup lang="ts">
/** 复选框（触控目标 ≥44px，fieldset 语义由使用方提供）。 */
const props = withDefaults(
  defineProps<{ modelValue: boolean; id?: string; disabled?: boolean }>(),
  {
    modelValue: false,
    id: undefined,
    disabled: false,
  },
)
const emit = defineEmits<{ 'update:modelValue': [boolean] }>()
</script>

<template>
  <label
    class="inline-flex min-h-11 cursor-pointer items-center gap-2 text-[length:var(--text-base)] text-[var(--ink)]"
  >
    <input
      :id="props.id"
      type="checkbox"
      :checked="props.modelValue"
      :disabled="props.disabled"
      class="cs-focus size-4 accent-[var(--brand)]"
      @change="emit('update:modelValue', ($event.target as HTMLInputElement).checked)"
    />
    <span><slot /></span>
  </label>
</template>
