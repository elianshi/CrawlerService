/** 分析详情 fixture（契约 docs/05 §2.2；后端未就绪时 USE_FIXTURE 数据源）。 */
import type { AnalysisDetailResponse } from '../../src/api/types'

export const fixtureAnalysisDetail: AnalysisDetailResponse = {
  analysis_id: 'an_fixture0000000000000001',
  status: 'ready',
  input: { url: 'https://docs.example.com', intent: '产品文档，中文优先' },
  site_profile: null,
  latest_plan: null,
  error: null,
  created_at: '2026-12-31T00:00:00Z',
}
