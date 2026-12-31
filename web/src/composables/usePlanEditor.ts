import { computed, reactive, ref, watch } from 'vue'
import {
  buildEdit,
  editableFieldToPointer,
  type EditPlanOp,
  type PlanDetailResponse,
  type PlanEdit,
} from '../api/types'

/**
 * 白名单编辑草稿（T-P1-28 / US-4）。
 * - 只允许 `plan.editable_fields` 中的字段；其余字段无编辑入口。
 * - 控件按 `[*]` 通配字段生成，提交时展开为具体索引的 JSON Pointer（契约：edits.path 用 [n]）。
 * - 草稿记录 old → new 预览，供变更草稿条与 DiffView 使用。
 * - `base_version` 乐观锁：保存时带当前版本；409 由调用方处理（重新加载）。
 */

export type EditDraftEntry = {
  field: string
  index: number | null
  op: EditPlanOp
  oldValue: unknown
  newValue: unknown
  /** pattern 类操作的 reason（include/exclude 模式需要理由） */
  reason?: string
}

export type UsePlanEditorOptions = {
  plan: () => PlanDetailResponse | null
}

export function usePlanEditor(options: UsePlanEditorOptions) {
  const drafts = reactive(new Map<string, EditDraftEntry>())
  const note = ref('')
  const busy = ref(false)
  const conflict = ref<number | null>(null)
  const notEditable = ref<string[] | null>(null)

  const key = (field: string, index: number | null) => `${field}@${index ?? '*'}`

  const isEditable = (field: string): boolean =>
    (options.plan()?.editable_fields ?? []).some((item: string) => item === field)

  const entries = computed(() => [...drafts.values()])
  const count = computed(() => drafts.size)
  const hasDrafts = computed(() => drafts.size > 0)

  function currentValue(field: string, index: number | null): unknown {
    const plan = options.plan()?.plan
    if (!plan) return undefined
    const pointer = editableFieldToPointer(field, index ?? 0)
    return readPointer(plan as unknown as Record<string, unknown>, pointer)
  }

  function setDraft(
    field: string,
    index: number | null,
    op: EditPlanOp,
    newValue: unknown,
    reason?: string,
  ) {
    const entry: EditDraftEntry = {
      field,
      index,
      op,
      oldValue: currentValue(field, index),
      newValue,
      reason,
    }
    drafts.set(key(field, index), entry)
  }

  function discardEntry(field: string, index: number | null) {
    drafts.delete(key(field, index))
  }

  function discardAll() {
    drafts.clear()
    note.value = ''
    conflict.value = null
    notEditable.value = null
  }

  function toEdits(): PlanEdit[] {
    return entries.value.map((entry) => {
      if (
        entry.op === 'add_exclude_pattern' ||
        entry.op === 'remove_exclude_pattern' ||
        entry.op === 'add_include_pattern' ||
        entry.op === 'remove_include_pattern'
      ) {
        const value = entry.op.startsWith('add')
          ? {
              pattern: String(
                (entry.newValue as { pattern?: string })?.pattern ?? entry.newValue ?? '',
              ),
              reason: entry.reason ?? '',
            }
          : {
              // remove_*：oldValue 是当前列表（数组）或单个 {pattern}；取要删的那条
              pattern: String(
                pickPattern(entry.oldValue) ??
                  (entry.newValue as { pattern?: string })?.pattern ??
                  '',
              ),
            }
        return buildEdit(entry.op, entry.field, entry.index, value)
      }
      return buildEdit('set', entry.field, entry.index, entry.newValue)
    })
  }

  function markConflict(version: number) {
    conflict.value = version
  }

  function markNotEditable(fields: string[]) {
    notEditable.value = fields
  }

  watch(
    () => options.plan()?.version,
    () => {
      // 计划换版本（保存成功或切换）后清空草稿，避免基于旧值再改
      drafts.clear()
      note.value = ''
      conflict.value = null
      notEditable.value = null
    },
  )

  return {
    drafts,
    note,
    busy,
    conflict,
    notEditable,
    entries,
    count,
    hasDrafts,
    isEditable,
    currentValue,
    setDraft,
    discardEntry,
    discardAll,
    toEdits,
    markConflict,
    markNotEditable,
  }
}

/**
 * 从 oldValue（模式列表数组或单个 {pattern}）中取要删除的 pattern。
 * remove_* 的 newValue 为空，旧值即当前列表；契约未指明删哪条时取第一条（UI 逐条移除时由调用方传入具体条目）。
 */
function pickPattern(oldValue: unknown): string | undefined {
  if (Array.isArray(oldValue)) {
    const first = oldValue[0] as { pattern?: string } | undefined
    return typeof first?.pattern === 'string' ? first.pattern : undefined
  }
  const single = oldValue as { pattern?: string } | undefined
  return typeof single?.pattern === 'string' ? single.pattern : undefined
}

/** 按 JSON Pointer 读取值（支持 /a/b、/a/0/b）；只读，供编辑草稿取旧值。 */
export function readPointer(source: Record<string, unknown>, pointer: string): unknown {
  const segments = pointer
    .split('/')
    .filter(Boolean)
    .map((segment) => segment.replaceAll('~1', '/').replaceAll('~0', '~'))
  let current: unknown = source
  for (const segment of segments) {
    if (current === null || current === undefined) return undefined
    if (Array.isArray(current)) {
      const index = Number.parseInt(segment, 10)
      current = Number.isNaN(index) ? undefined : current[index]
    } else if (typeof current === 'object') {
      current = (current as Record<string, unknown>)[segment]
    } else {
      return undefined
    }
  }
  return current
}
