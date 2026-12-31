/** 计划详情 fixture（契约 OpenAPI §getPlan；后端未就绪时 USE_FIXTURE 数据源）。 */
import type { PlanDetailResponse } from '../../src/api/types'

export const fixturePlanDetail: PlanDetailResponse = {
  plan_id: 'pl_fixture0000000000000001',
  analysis_id: 'an_fixture0000000000000001',
  version: 1,
  status: 'validated',
  source: 'draft',
  supersedes: null,
  created_by: 'fixture',
  approved_by: null,
  approved_at: null,
  frozen_at: null,
  created_at: '2026-12-31T00:00:00Z',
  plan: {} as PlanDetailResponse['plan'],
  dry_run: {
    status: 'passed',
    checks: [{ check_id: 'schema', status: 'passed', detail: null }],
    estimated_pages: 12,
    estimated_duration_sec: 40,
    estimated_llm_cost_micros: 8000,
    sample_yield: [],
  },
  editable_fields: [
    'scope.max_pages',
    'scope.exclude_patterns',
    'scope.include_patterns',
    'scope.allowed_hosts',
    'strategy.per_host.delay_ms',
    'page_archetypes[*].fetch.mode',
    'knowledge.knowledge_base_id',
    'knowledge.kb_connection_id',
    'knowledge.chunking',
    'budget.max_llm_cost_micros',
    'recrawl.enabled',
  ],
  revisions: [
    { version: 1, source: 'draft', created_at: '2026-12-31T00:00:00Z', note: 'fixture' },
  ],
}
