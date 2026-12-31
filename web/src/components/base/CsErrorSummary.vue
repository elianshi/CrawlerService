<script setup lang="ts">
import { computed } from 'vue'
import { errorCodeLabel } from '../../api/error-codes'
import { isApiError } from '../../api/error-types'

/**
 * 错误摘要条（role="alert"）：人话原因 + mono 错误码 + 请求号（可复制）。
 * 只按 code 取文案，不比较 message。
 */
const props = withDefaults(
  defineProps<{
    error: unknown
    title?: string
    /** 额外建议（如「调高 LLM 预算后重试」） */
    suggestion?: string
  }>(),
  {
    error: undefined,
    title: undefined,
    suggestion: undefined,
  },
)

const apiError = computed(() => (isApiError(props.error) ? props.error : null))
const label = computed(() =>
  apiError.value ? errorCodeLabel(apiError.value.code) : '发生未知错误',
)
const requestId = computed(() => apiError.value?.requestId ?? null)
const allowedFields = computed(() => apiError.value?.allowedFields ?? [])

async function copyRequestId() {
  if (!requestId.value) return
  try {
    await navigator.clipboard?.writeText(requestId.value)
  } catch {
    /* 剪贴板不可用时静默 */
  }
}
</script>

<template>
  <div
    role="alert"
    class="rounded-[var(--radius-sm)] border-l-2 border-[var(--danger)] bg-[var(--danger-tint)] px-4 py-3"
  >
    <p class="text-[length:var(--text-base)] font-medium text-[var(--ink)]">
      {{ props.title ?? label }}
    </p>
    <p
      v-if="apiError"
      class="mt-1 text-[length:var(--text-sm)] leading-[var(--leading-sm)] text-[var(--ink-muted)]"
    >
      错误码 <code class="font-mono">{{ apiError.code }}</code>
      <template v-if="requestId">
        · 请求号 <code class="font-mono">{{ requestId }}</code>
        <button
          type="button"
          class="cs-focus ml-1 rounded-[var(--radius-xs)] px-1 text-[var(--brand)] underline"
          @click="copyRequestId"
        >
          复制
        </button>
      </template>
    </p>
    <p
      v-if="allowedFields.length"
      class="mt-1 text-[length:var(--text-sm)] leading-[var(--leading-sm)] text-[var(--ink-muted)]"
    >
      允许编辑的字段：<code class="font-mono">{{ allowedFields.join('、') }}</code>
    </p>
    <p
      v-if="props.suggestion"
      class="mt-1 text-[length:var(--text-sm)] leading-[var(--leading-sm)] text-[var(--ink-muted)]"
    >
      {{ props.suggestion }}
    </p>
    <div v-if="$slots.actions" class="mt-3 flex gap-2">
      <slot name="actions" />
    </div>
  </div>
</template>
