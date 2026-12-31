import { describe, expect, it } from 'vitest'
import { fixtureAnalysisDetail } from '../fixtures/analysis-detail'
import { fixturePlanDetail } from '../fixtures/plan-detail'
import { fixtureRevisionItems } from '../fixtures/plan-revisions'

describe('契约 fixture（与 openapi 对齐）', () => {
  it('analysis fixture 必填字段齐全', () => {
    expect(fixtureAnalysisDetail.analysis_id).toMatch(/^an_[0-9A-Za-z]+$/)
    expect(['queued', 'analyzing', 'ready', 'failed', 'cancelled']).toContain(
      fixtureAnalysisDetail.status,
    )
  })

  it('plan fixture 必填字段齐全且白名单 11 项', () => {
    expect(fixturePlanDetail.plan_id).toMatch(/^pl_[0-9A-Za-z]+$/)
    expect(fixturePlanDetail.editable_fields).toHaveLength(11)
    expect(fixturePlanDetail.editable_fields).toContain('scope.include_patterns')
    expect(fixturePlanDetail.dry_run?.status).toBe('passed')
  })

  it('revisions fixture 含 dry-run-fix 轮次与 diff', () => {
    expect(fixtureRevisionItems.length).toBeGreaterThanOrEqual(2)
    const fixed = fixtureRevisionItems.find((r) => r.source === 'dry_run_fix')
    expect(fixed?.round).toBe(1)
    expect(fixed?.changes?.length).toBeGreaterThan(0)
  })
})
