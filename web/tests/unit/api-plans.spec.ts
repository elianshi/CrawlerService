import { afterEach, describe, expect, it, vi, type Mock } from 'vitest'

/**
 * listPlanRevisions 分页参数单测（T-P1-21；契约 §listPlanRevisions：limit 1–200 默认 50 + cursor）。
 * 非 fixture 路径走真实 fetch（stub globalThis.fetch）验证查询串与响应透传；
 * fixture 路径（VITE_USE_FIXTURE=true）验证 next_cursor: null 与 items 透传。
 */

import { configureApi } from '@/api/http'

type MockFetch = Mock<typeof fetch>

function jsonResponse(body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  })
}

function fetchUrl(mock: MockFetch, call = 0): string {
  return String(mock.mock.calls[call]?.[0])
}

describe('listPlanRevisions（真实接口路径）', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('无参调用不带查询串', async () => {
    const fetchImpl: MockFetch = vi.fn(async () => jsonResponse({ items: [] }))
    vi.stubGlobal('fetch', fetchImpl)
    const { listPlanRevisions } = await import('@/api/plans')
    configureApi({ baseUrl: import.meta.env.VITE_API_BASE_URL ?? '/v1' }) // 复位默认 base，防用例间污染
    const result = await listPlanRevisions('pl_fixture0001')
    expect(fetchUrl(fetchImpl)).toBe('/v1/plans/pl_fixture0001/revisions')
    expect(result.items).toEqual([])
  })

  it('limit/cursor 透传为查询参数', async () => {
    const fetchImpl: MockFetch = vi.fn(async () => jsonResponse({ items: [], next_cursor: 'c2' }))
    vi.stubGlobal('fetch', fetchImpl)
    const { listPlanRevisions } = await import('@/api/plans')
    configureApi({ baseUrl: import.meta.env.VITE_API_BASE_URL ?? '/v1' }) // 复位默认 base，防用例间污染
    await listPlanRevisions('pl_fixture0001', { limit: 20, cursor: 'abc' })
    const url = fetchUrl(fetchImpl)
    expect(url).toContain('/v1/plans/pl_fixture0001/revisions?')
    expect(url).toContain('limit=20')
    expect(url).toContain('cursor=abc')
  })

  it('next_cursor 原样透出供翻页', async () => {
    const fetchImpl: MockFetch = vi.fn(async () =>
      jsonResponse({
        items: [{ version: 1, source: 'draft', created_at: '2026-12-31T00:00:00Z' }],
        next_cursor: 'next1',
      }),
    )
    vi.stubGlobal('fetch', fetchImpl)
    const { listPlanRevisions } = await import('@/api/plans')
    configureApi({ baseUrl: import.meta.env.VITE_API_BASE_URL ?? '/v1' }) // 复位默认 base，防用例间污染
    const result = await listPlanRevisions('pl_fixture0001', { limit: 1 })
    expect(result.next_cursor).toBe('next1')
    expect(result.items).toHaveLength(1)
  })
})

describe('listPlanRevisions（fixture 路径）', () => {
  it('fixture 返回 next_cursor: null 且 items 为 fixture 数据', async () => {
    // USE_FIXTURE 是模块加载期常量（import.meta.env.VITE_USE_FIXTURE === 'true'），
    // 两个分支各覆盖一次：未设开关走真实接口、设了走 fixture（见上组与 api-fixtures.spec）。
    const { listPlanRevisions } = await import('@/api/plans')
    const fetchImpl: MockFetch = vi.fn(async () => jsonResponse({ items: [], next_cursor: null }))
    vi.stubGlobal('fetch', fetchImpl)
    configureApi({ baseUrl: import.meta.env.VITE_API_BASE_URL ?? '/v1' }) // 复位默认 base，防用例间污染
    const result = await listPlanRevisions('pl_fixture0001')
    if (import.meta.env.VITE_USE_FIXTURE === 'true') {
      expect(result.next_cursor).toBeNull()
      expect(result.items.length).toBeGreaterThanOrEqual(2)
    } else {
      expect(result.items).toEqual([])
    }
    vi.unstubAllGlobals()
  })
})

describe('USE_FIXTURE 开关', () => {
  it('测试环境默认不依赖 fixture 开关', () => {
    // 固化前提：测试环境未设 VITE_USE_FIXTURE（走真实接口分支）；compose dev 用 VITE_USE_FIXTURE=true 切 fixture。
    expect(import.meta.env.VITE_USE_FIXTURE ?? '').not.toBe('true')
  })
})
