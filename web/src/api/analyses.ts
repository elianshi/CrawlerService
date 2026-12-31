import { apiGet, apiPost } from './http'
import type { AnalysisCreated, AnalysisDetail, CreateAnalysisBody } from './types'

/**
 * 分析接口（docs/05 §2）。fixture 与真实接口的切换点就在这里：
 * `USE_FIXTURE` 为真（或后端未就绪）时返回 tests/fixtures 的样本，组件与 store 不感知差异。
 */

const USE_FIXTURE = import.meta.env.VITE_USE_FIXTURE === 'true'

export async function createAnalysis(body: CreateAnalysisBody, idempotencyKey?: string): Promise<AnalysisCreated> {
  if (USE_FIXTURE) return fixtureCreated(body)
  return apiPost<AnalysisCreated>('/v1/analyses', body, { idempotencyKey })
}

export async function getAnalysis(analysisId: string, signal?: AbortSignal): Promise<AnalysisDetail> {
  if (USE_FIXTURE) return fixtureDetail(analysisId)
  return apiGet<AnalysisDetail>(`/v1/analyses/${analysisId}`, undefined, signal)
}

export function analysisEventsUrl(analysisId: string): string {
  return `/v1/analyses/${analysisId}/events`
}

// ---------- fixture（契约未冻结/后端未就绪时用；结构对齐 docs/05 §2） ----------

function fixtureCreated(body: CreateAnalysisBody): AnalysisCreated {
  return {
    analysis_id: 'an_fixture0000000001',
    status: 'queued',
    created_at: new Date().toISOString(),
    links: {
      self: `/v1/analyses/an_fixture0000000001`,
      events: `/v1/analyses/an_fixture0000000001/events`,
    },
    // input 仅用于 fixture 回显；真实响应不含（docs/05 §2.1 只回 4 字段）
    ...(body.intent ? { input: { url: body.url, intent: body.intent } } : {}),
  } as AnalysisCreated
}

async function fixtureDetail(analysisId: string): Promise<AnalysisDetail> {
  const { fixtureAnalysisDetail } = await import('../../tests/fixtures/analysis-detail')
  return { ...(fixtureAnalysisDetail as AnalysisDetail), analysis_id: analysisId }
}
