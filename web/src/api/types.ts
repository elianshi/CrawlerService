/**
 * 视图模型类型（T-P1-15）。
 * 契约字段一律保持 snake_case（不重命名、不 camelCase 化）；此处只做两件事：
 * 1) 从生成类型（src/api/generated/，由 scripts/gen-api.mjs 产出）派生接口响应的具体类型；
 * 2) 派生展示用字段（金额/时长/置信度/时间）与编辑路径工具，注明来源。
 * 权威：contracts/openapi/control-api.yaml、crawl-plan.schema.json、site-profile.schema.json、events/analysis.schema.json。
 */
import type { CrawlPlan, SiteProfile } from './generated'
import type { components, paths } from './generated/openapi'

export type { CrawlPlan, SiteProfile }

/** 契约 schema 别名：权威在 contracts/，此处只重导出，业务模块不重复写 $ref 路径。 */
export type CreateAnalysisRequest = components['schemas']['CreateAnalysisRequest']
export type AnalysisCreatedResponse = components['schemas']['AnalysisCreatedResponse']
export type AnalysisDetailResponse = components['schemas']['AnalysisDetailResponse']
export type PlanDetailResponse = components['schemas']['PlanDetailResponse']
export type EditPlanRequest = components['schemas']['EditPlanRequest']
export type EditPlanResponse = components['schemas']['EditPlanResponse']
export type RevisionItem = components['schemas']['RevisionItem']
/** GET /v1/plans/{id}/revisions 200 响应（items + cursor 分页 next_cursor，OpenAPI §listPlanRevisions）。 */
export type ListRevisionsResponse = {
  items: RevisionItem[]
  next_cursor?: string | null
}

/** GET /v1/analyses/{analysis_id} 响应（docs/05 §2.2）。 */
export type AnalysisDetail = {
  analysis_id: string
  status: 'queued' | 'analyzing' | 'ready' | 'failed' | 'cancelled'
  input?: { url: string; intent?: string | null }
  site_profile?: SiteProfile | null
  latest_plan?: { plan_id: string; version: number; status: string } | null
  error?: { code: string; message?: string; details?: unknown[]; request_id?: string } | null
  created_at?: string
}

/** POST /v1/analyses 响应 201（docs/05 §2.1）。 */
export type AnalysisCreated = {
  analysis_id: string
  status: string
  created_at: string
  links?: { self?: string; events?: string }
}

/** POST /v1/analyses 请求体（docs/05 §2.1；options 上限受租户/系统限额约束）。 */
export type CreateAnalysisBody = {
  url: string
  intent?: string | null
  options?: {
    language_hints?: string[]
    max_pages?: number
    max_llm_cost_micros?: number
    knowledge_base_id?: string | null
    kb_connection_id?: string | null
    auto_approve?: boolean
  }
}

/** GET /v1/plans/{plan_id} 响应（T-P1-20 / OpenAPI §getPlan）。 */
export type PlanDetail = {
  plan_id: string
  analysis_id: string
  version: number
  status: 'draft' | 'validated' | 'approved' | 'frozen' | 'superseded' | 'rejected'
  source: 'draft' | 'dry_run_fix' | 'human_edit' | 'runtime_replan'
  supersedes?: number | null
  created_by?: string
  approved_by?: string | null
  approved_at?: string | null
  frozen_at?: string | null
  created_at?: string
  plan: CrawlPlan
  dry_run?: DryRunSummary | null
  editable_fields: string[]
  revisions?: RevisionSummary[]
}

export type DryRunCheck = {
  check_id: string
  status: 'passed' | 'failed' | 'requires_human'
  detail?: string | null
}

/** 契约中 dry_run 字段均可选（OpenAPI §getPlan），这里保持同样宽松。 */
export type DryRunSummary = {
  status?: 'running' | 'passed' | 'failed'
  checks?: DryRunCheck[]
  estimated_pages?: number | null
  estimated_duration_sec?: number | null
  estimated_llm_cost_micros?: number | null
  sample_yield?: { url?: string; markdown_chars?: number; quality?: number }[]
}

export type RevisionSummary = {
  version: number
  source: string
  created_at: string
  note?: string | null
  /** GET /v1/plans/{id}/revisions 才有：dry-run-fix 轮次与逐项 diff。 */
  round?: number | null
  changes?: { path: string; old_value?: unknown; new_value?: unknown; reason?: string }[]
  llm_invocation_id?: string | null
}

/** PATCH /v1/plans/{plan_id} 请求与响应（OpenAPI §editPlan）。 */
export type EditPlanOp =
  | 'set'
  | 'add_exclude_pattern'
  | 'remove_exclude_pattern'
  | 'add_include_pattern'
  | 'remove_include_pattern'

export type PlanEdit = { op: EditPlanOp; path: string; value?: unknown }

/** EditPlanResponse 契约见上方别名（components['schemas']['EditPlanResponse']）；此处不再重复定义。 */

/** 分析事件（contracts/events/analysis.schema.json 信封；data 由各事件定义）。 */
export type AnalysisEventType =
  | 'analysis.started'
  | 'analysis.recon_completed'
  | 'analysis.sampling_completed'
  | 'analysis.profile_completed'
  | 'analysis.plan_drafted'
  | 'analysis.dry_run_completed'
  | 'analysis.plan_repaired'
  | 'analysis.ready'
  | 'analysis.failed'
  | 'plan.dry_run_completed'
  | 'plan.updated'
  | 'plan.approved'

export type AnalysisEvent = {
  event_id: string
  seq: number
  type: AnalysisEventType
  tenant_id: string
  subject: { kind: 'analysis'; id: string }
  occurred_at: string
  data: Record<string, unknown>
  trace_id: string
}

// ---------- 展示派生（契约字段不变，这里只算展示值） ----------

/** 展示派生：契约金额为整数 micros（禁止浮点计费）→ 美元文案。来源：budget.max_llm_cost_micros 等。 */
export function formatCostMicros(micros: number | null | undefined): string {
  if (micros === null || micros === undefined) return '—'
  return `$${(micros / 1_000_000).toFixed(2)}`
}

/** 展示派生：估算时长（秒）→ 中文可读。来源：dry_run.estimated_duration_sec。 */
export function formatDuration(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined) return '—'
  if (seconds < 60) return `${seconds} 秒`
  const minutes = Math.floor(seconds / 60)
  const rest = seconds % 60
  return rest ? `${minutes} 分 ${rest} 秒` : `${minutes} 分`
}

/** 展示派生：RFC 3339 UTC → 本地时间。来源：created_at / approved_at 等。 */
export function formatDateTime(iso: string | null | undefined): string {
  if (!iso) return '—'
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return iso
  return date.toLocaleString('zh-CN', { hour12: false })
}

/** 展示派生：置信度 0–1 → 百分比。来源：confidence。 */
export function formatConfidence(value: number | null | undefined): string {
  if (value === null || value === undefined) return '—'
  return `${Math.round(value * 100)}%`
}

// ---------- 编辑路径工具 ----------

/**
 * 白名单字段 → JSON Pointer。
 * 契约：editable_fields 用 `[*]` 通配（如 page_archetypes[*].fetch.mode）；
 * PATCH edits.path 用具体索引（如 /page_archetypes/0/fetch/mode）。
 * 注意 `[*]` 展开为 `/0`（独立段），不是 `[0]` 后缀——JSON Pointer 的数组索引是路径段。
 */
export function editableFieldToPointer(field: string, index = 0): string {
  return `/${field.replace(/\[\*\]/, `/${index}`).replaceAll('.', '/')}`
}

/** 由白名单字段构造编辑项（set / pattern 增删）。 */
export function buildEdit(
  op: EditPlanOp,
  field: string,
  index: number | null,
  value: unknown,
): PlanEdit {
  const pointer =
    index === null ? editableFieldToPointer(field) : editableFieldToPointer(field, index)
  const edit: PlanEdit = { op, path: pointer }
  if (value !== undefined) edit.value = value
  return edit
}

/** 类型自检：契约若改名/删除这些路径，此处先报错（防静默漂移）。 */
export type _PathChecks = [
  paths['/v1/plans/{plan_id}']['get'],
  paths['/v1/plans/{plan_id}']['patch'],
  paths['/v1/plans/{plan_id}/dry-run']['post'],
  paths['/v1/plans/{plan_id}/approve']['post'],
  paths['/v1/plans/{plan_id}/revisions']['get'],
  paths['/v1/analyses/{analysis_id}']['get'],
  paths['/v1/analyses']['post'],
]
