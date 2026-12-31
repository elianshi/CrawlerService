/**
 * 视图模型类型：字段名与契约一致（snake_case，不重命名）；只在此派生展示用字段并注明来源。
 * 权威定义：contracts/openapi/control-api.yaml、contracts/crawl-plan.schema.json、
 * contracts/site-profile.schema.json、contracts/events/analysis.schema.json。
 * `src/api/generated/` 为 openapi-typescript 生成产物，本文件从生成类型派生，避免手写漂移。
 */
// 视图模型别名：契约落库对应 schema 后由 gen-api.mjs 派生（当前为占位 object，见 generated/types.d.ts）
import type {
  PlanDetail,
  AnalysisDetail,
  AnalysisCreated,
  CreateAnalysisRequest,
  EditPlanRequest,
  EditPlanResponse,
  RevisionItem,
} from './generated/index'

export type {
  PlanDetail,
  AnalysisDetail,
  AnalysisCreated,
  CreateAnalysisRequest,
  EditPlanRequest,
  EditPlanResponse,
  RevisionItem,
}

/** 分析事件（信封 + data），来自 contracts/events/analysis.schema.json。 */
export type AnalysisEvent = {
  event_id: string
  seq: number
  type:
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
  tenant_id: string
  subject: { kind: 'analysis'; id: string }
  occurred_at: string
  data: Record<string, unknown>
  trace_id: string
}

/** 计划编辑白名单（P1 冻结 11 项，含 scope.include_patterns）。 */
export type EditableField =
  | 'scope.max_pages'
  | 'scope.exclude_patterns'
  | 'scope.include_patterns'
  | 'scope.allowed_hosts'
  | 'strategy.per_host.delay_ms'
  | 'page_archetypes[*].fetch.mode'
  | 'knowledge.knowledge_base_id'
  | 'knowledge.kb_connection_id'
  | 'knowledge.chunking'
  | 'budget.max_llm_cost_micros'
  | 'recrawl.enabled'

/** 编辑操作（PATCH /v1/plans/{id}）；path 为 JSON Pointer，数组元素用 [n] 索引。 */
export type PlanEditOp =
  | 'set'
  | 'add_exclude_pattern'
  | 'remove_exclude_pattern'
  | 'add_include_pattern'
  | 'remove_include_pattern'

export type PlanEdit = {
  op: PlanEditOp
  path: string
  value?: unknown
}

/** 展示派生：micros → 美元金额（契约金额为整数 micros，禁止浮点计费）。 */
export function formatCostMicros(micros: number | null | undefined): string {
  if (micros === null || micros === undefined) return '—'
  return `$${(micros / 1_000_000).toFixed(2)}`
}

/** 展示派生：估算时长（秒）→ 人类可读。 */
export function formatDuration(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined) return '—'
  if (seconds < 60) return `${seconds} 秒`
  const minutes = Math.floor(seconds / 60)
  const rest = seconds % 60
  return rest ? `${minutes} 分 ${rest} 秒` : `${minutes} 分`
}

/** 展示派生：RFC 3339 UTC → 本地可读时间。 */
export function formatDateTime(iso: string | null | undefined): string {
  if (!iso) return '—'
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return iso
  return date.toLocaleString('zh-CN', { hour12: false })
}

/** 展示派生：置信度 → 百分比文案（契约 0–1）。 */
export function formatConfidence(value: number | null | undefined): string {
  if (value === null || value === undefined) return '—'
  return `${Math.round(value * 100)}%`
}

/** 编辑路径：把白名单字段（`[*]` 通配）展开为具体索引的 JSON Pointer。 */
export function editableFieldToPointer(field: EditableField, index = 0): string {
  return `/${field.replace(/\[\*\]/, `[${index}]`).replaceAll('.', '/')}`
}

/** 由白名单字段构造编辑项（set / pattern 增删）。 */
export function buildEdit(
  op: PlanEditOp,
  field: EditableField,
  index: number | null,
  value: unknown,
): PlanEdit {
  const pointer =
    index === null ? editableFieldToPointer(field) : editableFieldToPointer(field, index)
  const edit: PlanEdit = { op, path: pointer }
  if (value !== undefined) edit.value = value
  return edit
}
