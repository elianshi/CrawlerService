import { describe, expect, it } from 'vitest'
import { nextTick, ref } from 'vue'
import { usePlanEditor } from '@/composables/usePlanEditor'
import { fixturePlanDetail } from '../fixtures/plan-detail'
import type { PlanDetailResponse } from '@/api/types'

/**
 * 白名单编辑草稿单测（T-P1-28）：
 * - 只允许 editable_fields 中的字段；
 * - `[*]` 通配字段 → 具体索引 JSON Pointer；
 * - old → new 草稿记录；pattern 操作带 reason；
 * - 版本切换清空草稿；409/不可编辑标记。
 */

function makeEditor(plan?: PlanDetailResponse | null) {
  const planRef = ref<PlanDetailResponse | null>(
    plan === undefined ? (fixturePlanDetail as unknown as PlanDetailResponse) : plan,
  )
  const editor = usePlanEditor({ plan: () => planRef.value })
  return { editor, planRef }
}

describe('usePlanEditor', () => {
  it('isEditable 只认白名单字段', () => {
    const { editor } = makeEditor()
    expect(editor.isEditable('scope.max_pages')).toBe(true)
    expect(editor.isEditable('page_archetypes[*].fetch.mode')).toBe(true)
    expect(editor.isEditable('scope.seeds')).toBe(false)
    expect(editor.isEditable('strategy.retries')).toBe(false)
  })

  it('setDraft 记录 old → new，toEdits 输出具体索引 Pointer', async () => {
    const { editor } = makeEditor()
    editor.setDraft('scope.max_pages', null, 'set', 800)
    editor.setDraft('page_archetypes[*].fetch.mode', 0, 'set', 'browser')
    expect(editor.count.value).toBe(2)

    const edits = editor.toEdits()
    expect(edits).toEqual([
      { op: 'set', path: '/scope/max_pages', value: 800 },
      { op: 'set', path: '/page_archetypes/0/fetch/mode', value: 'browser' },
    ])
    // 草稿带旧值（oldValue 来自当前 plan）
    const maxPagesDraft = editor.drafts.get('scope.max_pages@*')
    expect(maxPagesDraft?.oldValue).toBe(500)
    expect(maxPagesDraft?.newValue).toBe(800)
    await nextTick()
  })

  it('pattern 增删操作输出 {pattern, reason} 且 add 用 newValue、remove 用 oldValue', () => {
    const { editor } = makeEditor()
    // 两个不同字段各自成草稿（同字段同 index 会互相覆盖）
    editor.setDraft(
      'scope.include_patterns',
      null,
      'add_include_pattern',
      { pattern: '^/faq/' },
      'FAQ 不需要',
    )
    editor.setDraft('scope.exclude_patterns', null, 'remove_exclude_pattern', undefined)

    const edits = editor.toEdits()
    const add = edits.find((e) => e.op === 'add_include_pattern')
    const remove = edits.find((e) => e.op === 'remove_exclude_pattern')
    expect(add).toEqual({
      op: 'add_include_pattern',
      path: '/scope/include_patterns',
      value: { pattern: '^/faq/', reason: 'FAQ 不需要' },
    })
    // remove：value 取旧值中第一个 pattern（fixture 第一条是 ^/blog/）
    expect(remove).toEqual({
      op: 'remove_exclude_pattern',
      path: '/scope/exclude_patterns',
      value: { pattern: '^/blog/' },
    })
  })

  it('discardEntry / discardAll 清空草稿', () => {
    const { editor } = makeEditor()
    editor.setDraft('scope.max_pages', null, 'set', 800)
    editor.setDraft('scope.max_pages', null, 'set', 900) // 同 key 覆盖
    expect(editor.count.value).toBe(1)
    editor.discardEntry('scope.max_pages', null)
    expect(editor.hasDrafts.value).toBe(false)

    editor.setDraft('scope.max_pages', null, 'set', 800)
    editor.note.value = '说明'
    editor.discardAll()
    expect(editor.hasDrafts.value).toBe(false)
    expect(editor.note.value).toBe('')
  })

  it('plan 版本变化后草稿自动清空（避免基于旧值再改）', async () => {
    const { editor, planRef } = makeEditor()
    editor.setDraft('scope.max_pages', null, 'set', 800)
    expect(editor.hasDrafts.value).toBe(true)

    planRef.value = {
      ...(planRef.value as PlanDetailResponse),
      version: 3,
    }
    await nextTick()

    expect(editor.hasDrafts.value).toBe(false)
    expect(editor.conflict.value).toBeNull()
  })

  it('markConflict / markNotEditable 透出', () => {
    const { editor } = makeEditor()
    editor.markConflict(2)
    expect(editor.conflict.value).toBe(2)
    editor.markNotEditable(['scope.seeds', 'strategy.retries'])
    expect(editor.notEditable.value).toEqual(['scope.seeds', 'strategy.retries'])
  })

  it('currentValue 按 JSON Pointer 读取当前值', () => {
    const { editor } = makeEditor()
    expect(editor.currentValue('scope.max_pages', null)).toBe(500)
    expect(editor.currentValue('page_archetypes[*].fetch.mode', 0)).toBe('http')
    expect(editor.currentValue('scope.include_patterns', null)).toEqual([
      { pattern: '^/docs/', reason: '文档正文' },
    ])
  })
})
