import { describe, expect, it } from 'vitest'
import {
  buildEdit,
  editableFieldToPointer,
  formatConfidence,
  formatCostMicros,
  formatDateTime,
  formatDuration,
} from '@/api/types'

/** 展示派生与编辑路径工具单测（T-P1-15）。 */

describe('formatCostMicros', () => {
  it('micros → 美元两位小数', () => {
    expect(formatCostMicros(35_000)).toBe('$0.04')
    expect(formatCostMicros(200_000)).toBe('$0.20')
    expect(formatCostMicros(1_234_567)).toBe('$1.23')
  })
  it('null/undefined → 破折号', () => {
    expect(formatCostMicros(null)).toBe('—')
    expect(formatCostMicros(undefined)).toBe('—')
  })
})

describe('formatDuration', () => {
  it('秒 → 中文可读', () => {
    expect(formatDuration(45)).toBe('45 秒')
    expect(formatDuration(60)).toBe('1 分')
    expect(formatDuration(125)).toBe('2 分 5 秒')
    expect(formatDuration(3600)).toBe('60 分')
  })
  it('null/undefined → 破折号', () => {
    expect(formatDuration(null)).toBe('—')
  })
})

describe('formatDateTime', () => {
  it('RFC 3339 → 本地时间字符串', () => {
    const out = formatDateTime('2026-12-31T05:04:00Z')
    expect(out).not.toBe('—')
    expect(out).toMatch(/\d/)
  })
  it('空值 → 破折号；坏值原样返回', () => {
    expect(formatDateTime(null)).toBe('—')
    expect(formatDateTime('not-a-date')).toBe('not-a-date')
  })
})

describe('formatConfidence', () => {
  it('0–1 → 百分比', () => {
    expect(formatConfidence(0.85)).toBe('85%')
    expect(formatConfidence(0.9)).toBe('90%')
    expect(formatConfidence(1)).toBe('100%')
  })
  it('null/undefined → 破折号', () => {
    expect(formatConfidence(null)).toBe('—')
  })
})

describe('editableFieldToPointer', () => {
  it('[*] 通配 → 具体索引，点号 → 斜杠', () => {
    expect(editableFieldToPointer('scope.max_pages')).toBe('/scope/max_pages')
    expect(editableFieldToPointer('page_archetypes[*].fetch.mode', 0)).toBe(
      '/page_archetypes/0/fetch/mode',
    )
    expect(editableFieldToPointer('page_archetypes[*].fetch.mode', 2)).toBe(
      '/page_archetypes/2/fetch/mode',
    )
  })
})

describe('buildEdit', () => {
  it('index=null 时 [*] 按 0 展开；有值才带 value', () => {
    expect(buildEdit('set', 'scope.max_pages', null, 800)).toEqual({
      op: 'set',
      path: '/scope/max_pages',
      value: 800,
    })
    expect(buildEdit('set', 'scope.max_pages', null, undefined)).toEqual({
      op: 'set',
      path: '/scope/max_pages',
    })
    expect(
      buildEdit('add_exclude_pattern', 'scope.exclude_patterns', null, { pattern: '^/x/' }),
    ).toEqual({
      op: 'add_exclude_pattern',
      path: '/scope/exclude_patterns',
      value: { pattern: '^/x/' },
    })
    expect(buildEdit('set', 'page_archetypes[*].fetch.mode', 1, 'browser')).toEqual({
      op: 'set',
      path: '/page_archetypes/1/fetch/mode',
      value: 'browser',
    })
  })
})
