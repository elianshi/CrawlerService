<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import CsTextInput from '../base/CsTextInput.vue'
import PlanFieldRow from './PlanFieldRow.vue'
import { usePlanEditor } from '../../composables/usePlanEditor'
import type { PlanDetailResponse } from '../../api/types'

/**
 * 可编辑字段行（T-P1-28）：白名单字段显示「编辑」→ 就地控件 + 旧值→新值预览。
 * 支持的控件按字段类型推断：整数/数字（max_pages、delay_ms、max_llm_cost_micros）、
 * 布尔（recrawl.enabled）、枚举 select（page_archetypes[*].fetch.mode）、KB 标识（knowledge.*）、模式列表（scope.*_patterns）。
 * 值的读写都经 usePlanEditor 草稿，父组件统一提交 PATCH。
 */
const props = defineProps<{
  field: string
  label: string
  plan: PlanDetailResponse
  index?: number | null
  editor: ReturnType<typeof usePlanEditor>
  mono?: boolean
  /** 数字输入的单位说明 */
  unit?: string
  /** 枚举字段（fetch.mode）的选项 */
  options?: { value: string; label: string }[]
}>()

const editing = ref(false)
const draftValue = ref('')
const patternDraft = ref('')
const reasonDraft = ref('')

const isEditable = computed(() => props.editor.isEditable(props.field))
const oldValue = computed(() => props.editor.currentValue(props.field, props.index ?? null))
const entry = computed(() => props.editor.drafts.get(`${props.field}@${props.index ?? '*'}`))

const kind = computed<'number' | 'boolean' | 'enum' | 'string' | 'patterns'>(() => {
  if (props.field.endsWith('_patterns')) return 'patterns'
  if (props.options?.length) return 'enum'
  if (props.field === 'recrawl.enabled') return 'boolean'
  if (typeof oldValue.value === 'number') return 'number'
  return 'string'
})

watch(
  () => props.editor.drafts.size,
  () => {
    if (!entry.value) {
      editing.value = false
      draftValue.value = display(oldValue.value)
    }
  },
)

function startEdit() {
  if (!isEditable.value) return
  const initial = entry.value?.newValue ?? oldValue.value
  draftValue.value = initial === null || initial === undefined ? '' : String(initial)
  patternDraft.value = ''
  reasonDraft.value = entry.value?.reason ?? ''
  editing.value = true
}

function commit() {
  const op =
    kind.value === 'patterns'
      ? props.field.includes('exclude')
        ? ('add_exclude_pattern' as const)
        : ('add_include_pattern' as const)
      : ('set' as const)
  const value =
    kind.value === 'patterns'
      ? { pattern: patternDraft.value, reason: reasonDraft.value }
      : draftValue.value
  props.editor.setDraft(props.field, props.index ?? null, op, value, reasonDraft.value || undefined)
  editing.value = false
}

function cancel() {
  props.editor.discardEntry(props.field, props.index ?? null)
  editing.value = false
}

function display(value: unknown): string {
  if (value === null || value === undefined) return '—'
  if (typeof value === 'boolean') return value ? '是' : '否'
  if (typeof value === 'object') return JSON.stringify(value)
  return String(value)
}
</script>

<template>
  <PlanFieldRow
    :label="props.label"
    :mono="props.mono ?? true"
    :field-path="props.field"
    :source="entry ? 'human' : 'model'"
  >
    <template v-if="!editing || !isEditable">
      {{ display(oldValue) }}
      <span v-if="props.unit" class="ml-1 text-[length:var(--text-xs)] text-[var(--ink-faint)]">{{
        props.unit
      }}</span>
    </template>
    <template v-else-if="kind === 'number'">
      <CsTextInput
        v-model="draftValue"
        type="number"
        input-mode="numeric"
        :data-testid="`u2-field-${props.field}-input`"
      />
    </template>
    <template v-else-if="kind === 'boolean'">
      <select
        v-model="draftValue"
        class="cs-focus rounded-[var(--radius-sm)] border border-[var(--border-strong)] bg-[var(--surface)] px-2 py-1"
      >
        <option :value="true">是</option>
        <option :value="false">否</option>
      </select>
    </template>
    <template v-else-if="kind === 'enum'">
      <select
        v-model="draftValue"
        class="cs-focus rounded-[var(--radius-sm)] border border-[var(--border-strong)] bg-[var(--surface)] px-2 py-1 font-mono text-[length:var(--text-sm)]"
        :data-testid="`u2-field-${props.field}-select`"
      >
        <option v-for="option in props.options" :key="option.value" :value="option.value">
          {{ option.label }}
        </option>
      </select>
    </template>
    <template v-else-if="kind === 'patterns'">
      <div class="flex flex-col gap-1">
        <CsTextInput
          v-model="patternDraft"
          mono
          placeholder="^/docs/"
          :data-testid="`u2-field-${props.field}-pattern`"
        />
        <CsTextInput v-model="reasonDraft" placeholder="理由（可选）" />
      </div>
    </template>
    <template v-else>
      <CsTextInput v-model="draftValue" :data-testid="`u2-field-${props.field}-input`" />
    </template>

    <template #actions>
      <template v-if="!editing && isEditable">
        <button
          type="button"
          class="cs-focus rounded-[var(--radius-xs)] text-[length:var(--text-sm)] text-[var(--brand)] underline"
          :data-testid="`u2-field-${props.field}-edit`"
          @click="startEdit"
        >
          编辑
        </button>
      </template>
      <template v-else-if="editing">
        <button
          type="button"
          class="cs-focus rounded-[var(--radius-xs)] text-[length:var(--text-sm)] text-[var(--brand)] underline"
          @click="commit"
        >
          确定
        </button>
        <button
          type="button"
          class="cs-focus rounded-[var(--radius-xs)] text-[length:var(--text-sm)] text-[var(--ink-muted)] underline"
          @click="cancel"
        >
          取消
        </button>
      </template>
    </template>
  </PlanFieldRow>

  <p
    v-if="entry"
    class="pl-0 font-mono text-[length:var(--text-xs)]"
    :data-testid="`u2-field-${props.field}-preview`"
  >
    <span class="text-[var(--ink-faint)] line-through">{{ display(entry.oldValue) }}</span>
    <span class="mx-1 text-[var(--ink-faint)]">→</span>
    <span class="text-[var(--ink)]">{{ display(entry.newValue) }}</span>
  </p>
</template>
