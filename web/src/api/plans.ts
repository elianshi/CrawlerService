import { apiGet, apiPatch, apiPost } from './http'
import type {
  EditPlanRequest,
  EditPlanResponse,
  ListRevisionsResponse,
  PlanDetailResponse,
  RevisionItem,
} from './types'

/**
 * 计划接口（docs/05 §3；T-P1-20/23/26/27 提供实现）。
 * fixture 与真实接口的切换点在这里；编辑仅 editable_fields，base_version 乐观锁（冲突 → code='conflict'）。
 */

const USE_FIXTURE = import.meta.env.VITE_USE_FIXTURE === 'true'

export async function getPlan(
  planId: string,
  version?: number,
  signal?: AbortSignal,
): Promise<PlanDetailResponse> {
  if (USE_FIXTURE) return fixturePlan(planId)
  return apiGet<PlanDetailResponse>(
    `/v1/plans/${planId}`,
    version ? { version } : undefined,
    signal,
  )
}

export async function editPlan(
  planId: string,
  body: EditPlanRequest,
  signal?: AbortSignal,
): Promise<EditPlanResponse> {
  if (USE_FIXTURE) return fixtureEdit(planId, body)
  return apiPatch<EditPlanResponse>(`/v1/plans/${planId}`, body, signal)
}

export async function dryRunPlan(
  planId: string,
  signal?: AbortSignal,
): Promise<{ plan_id: string; version: number; status: string }> {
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
  options?: { limit?: number; cursor?: string; signal?: AbortSignal },
): Promise<ListRevisionsResponse> {
  if (USE_FIXTURE) return fixtureRevisions()
  const query: Record<string, string | number | undefined> = {}
  if (options?.limit !== undefined) query.limit = options.limit
  if (options?.cursor !== undefined) query.cursor = options.cursor
  return apiGet<ListRevisionsResponse>(
    `/v1/plans/${planId}/revisions`,
    query.limit !== undefined || query.cursor !== undefined ? query : undefined,
    options?.signal,
  )
}

// ---------- fixture ----------

async function fixturePlan(planId: string): Promise<PlanDetailResponse> {
  const { fixturePlanDetail } = await import('../../tests/fixtures/plan-detail')
  // fixture 用 `as const` 冻结字面量，这里放宽为可变结构（运行时是同一份数据）
  return { ...(fixturePlanDetail as unknown as PlanDetailResponse), plan_id: planId }
}

function fixtureEdit(planId: string, body: EditPlanRequest): EditPlanResponse {
  return {
    plan_id: planId,
    version: body.base_version + 1,
    status: 'draft',
    requires_dry_run: true,
  }
}

async function fixtureRevisions(): Promise<ListRevisionsResponse> {
  const { fixtureRevisionItems } = await import('../../tests/fixtures/plan-revisions')
  return { items: fixtureRevisionItems as RevisionItem[], next_cursor: null }
}
