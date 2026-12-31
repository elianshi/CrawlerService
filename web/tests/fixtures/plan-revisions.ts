/** 修订列表 fixture（契约 OpenAPI §listPlanRevisions；后端未就绪时 USE_FIXTURE 数据源）。 */
import type { RevisionItem } from '../../src/api/types'

export const fixtureRevisionItems: RevisionItem[] = [
  {
    version: 1,
    source: 'draft',
    created_at: '2026-12-31T00:00:00Z',
    note: 'fixture 初始版本',
    round: null,
    changes: [],
    llm_invocation_id: null,
  },
  {
    version: 2,
    source: 'dry_run_fix',
    created_at: '2026-12-31T00:01:00Z',
    note: '干跑自动修订',
    round: 1,
    changes: [
      {
        path: '/page_archetypes/0/fetch/mode',
        old_value: 'http',
        new_value: 'headless_browser',
        reason: 'SPA 壳页 HTTP 抓取空内容',
      },
    ],
    llm_invocation_id: 'llm_fixture0000000000000001',
  },
]
