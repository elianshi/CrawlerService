import { apiGet, apiPost } from './http'
import type {
  AnalysisCreatedResponse,
  AnalysisDetailResponse,
  CreateAnalysisRequest,
} from './types'

/**
 * 分析接口（docs/05 §2；T-P1-12 提供实现）。
 * fixture 与真实接口的切换点在这里：`VITE_USE_FIXTURE=true` 或后端未就绪时返回 fixture，
 * 组件与 store 不感知差异（契约冻结后只切数据源）。
 */

const USE_FIXTURE = import.meta.env.VITE_USE_FIXTURE === 'true'

export async function createAnalysis(
  body: CreateAnalysisRequest,
  idempotencyKey?: string,
): Promise<AnalysisCreatedResponse> {
  if (USE_FIXTURE) return fixtureCreated()
  return apiPost<AnalysisCreatedResponse>('/v1/analyses', body, { idempotencyKey })
}

export async function getAnalysis(
  analysisId: string,
  signal?: AbortSignal,
): Promise<AnalysisDetailResponse> {
  if (USE_FIXTURE) return fixtureDetail(analysisId)
  return apiGet<AnalysisDetailResponse>(`/v1/analyses/${analysisId}`, undefined, signal)
}

export function analysisEventsUrl(analysisId: string): string {
  return `/v1/analyses/${analysisId}/events`
}

// ---------- fixture（契约 docs/05 §2 的形状；后端就绪后删除分支即可） ----------

function fixtureCreated(): AnalysisCreatedResponse {
  return {
    analysis_id: 'an_fixture0000000000000001',
    status: 'queued',
    created_at: new Date().toISOString(),
    links: {
      self: '/v1/analyses/an_fixture0000000000000001',
      events: '/v1/analyses/an_fixture0000000000000001/events',
    },
  }
}

async function fixtureDetail(analysisId: string): Promise<AnalysisDetailResponse> {
  const { fixtureAnalysisDetail } = await import('../../tests/fixtures/analysis-detail')
  return { ...(fixtureAnalysisDetail as AnalysisDetailResponse), analysis_id: analysisId }
}
