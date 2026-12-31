import { apiGet, apiPatch, apiPost } from './http'
import type { EditPlanResponse, PlanDetail, RevisionSummary } from './types'

/**
 * 计划接口（docs/05 §3；T-P1-20/26/27）。fixture 与真实接口切换点在此，组件不感知。
 * 编辑：仅 editable_fields；base_version 乐观锁（冲突 409 → ApiError.code='conflict'）。
 */

const USE_FIXTURE = import.meta.env.VITE_USE_FIXTURE === 'true'

export async function getPlan(planId: string, version?: number, signal?: AbortSignal): Promise<PlanDetail> {
  if (USE_FIXTURE) return fixturePlan(planId)
  return apiGet<PlanDetail>(`/v1/plans/${planId}`, version ? { version } : undefined, signal)
}

export async function editPlan(
  planId: string,
  body: { base_version: number; edits: { op: string; path: string; value?: unknown }[]; note?: string },
  signal?: AbortSignal,
): Promise<EditPlanResponse> {
  if (USE_FIXTURE) return fixtureEdit(planId, body)
  return apiPatch<EditPlanResponse>(`/v1/plans/${planId}`, body, signal)
}

export async function dryRunPlan(planId: string, signal?: AbortSignal): Promise<{ plan_id: string; version: number; status: string }> {
  if (USE_FIXTURE) return { plan_id: planId, version: 1, status: 'validated' }
  return apiPost(`/v1/plans/${planId}/dry-run`, undefined, { signal })
}

export async function approvePlan(
  planId: string,
  body: { base_version: number; note?: string },
  signal?: AbortSignal,
): Promise<{ plan_id: string; version: number; status: string }> {
  if (USE_FIXTURE) return { plan_id: planId, version: body.base_version, status: 'approved' }
  return apiPost(`/v1/plans/${planId}/approve`, body, { signal })
}

export async function rejectPlan(
  planId: string,
  body: { base_version: number; reason: string },
  signal?: AbortSignal,
): Promise<{ plan_id: string; version: number; status: string }> {
  if (USE_FIXTURE) return { plan_id: planId, version: body.base_version, status: 'rejected' }
  return apiPost(`/v1/plans/${planId}/reject`, body, { signal })
}

export async function listPlanRevisions(
  planId: string,
  signal?: AbortSignal,
): Promise<{ items: RevisionSummary[] }> {
  if (USE_FIXTURE) return fixtureRevisions()
  return apiGet(`/v1/plans/${planId}/revisions`, undefined, signal)
}

// ---------- fixture ----------

async function fixturePlan(planId: string): Promise<PlanDetail> {
  const { fixturePlanDetail } = await import('../../tests/fixtures/plan-detail')
  return { ...(fixturePlanDetail as PlanDetail), plan_id: planId }
}

function fixtureEdit(planId: string, body: { base_version: number; edits: unknown[] }): EditPlanResponse {
  return {
    plan_id: planId,
    version: body.base_version + 1,
    status: 'draft',
    requires_dry_run: true,
    validation: { edits: body.edits.length },
  }
}

async function fixtureRevisions(): Promise<{ items: RevisionSummary[] }> {
  const { fixtureRevisions: load } = await import('../../tests/fixtures/plan-revisions')
  return load()
}
