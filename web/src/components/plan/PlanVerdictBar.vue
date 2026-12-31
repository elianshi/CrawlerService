<script setup lang="ts">
import { computed } from 'vue'
import CsButton from '../base/CsButton.vue'
import { formatConfidence, formatCostMicros, formatDuration } from '../../api/types'
import { texts } from '../../i18n/texts'
import type { DryRunSummary, PlanDetailResponse } from '../../api/types'

/**
 * 判定栏（u2-plan-review.md §2.2）：估算 / 时长 / 成本 / 置信度 / 干跑灯 + 唯一主操作。
 * 主操作随计划状态变化：draft 未干跑或失败 → 干跑校验；validated → 批准并冻结；
 * 编辑草稿中 → 保存新版本；approved/frozen → 无主操作（次操作「创建新版本修订」）。
 */
const props = defineProps<{
  plan: PlanDetailResponse
  analysisId: string
  dryRun: DryRunSummary | null
  repairRounds: number
  dryRunRunning?: boolean
  editDraftCount?: number
}>()

const emit = defineEmits<{
  dryRun: []
  approve: []
  reject: []
  save: []
  discard: []
  createRevision: []
}>()

const host = computed(() => {
  const seed = props.plan.plan?.scope?.seeds?.[0]
  if (!seed) return props.plan.plan_id
  try {
    return new URL(seed).host
  } catch {
    return seed
  }
})

const budget = computed(() => props.plan.plan?.budget)
const estimatedPages = computed(() => props.dryRun?.estimated_pages ?? null)
const estimatedOverBudget = computed(
  () =>
    estimatedPages.value !== null &&
    budget.value !== undefined &&
    estimatedPages.value > budget.value.max_pages,
)
const estimatedCost = computed(() => props.dryRun?.estimated_llm_cost_micros ?? null)
const costOverBudget = computed(
  () =>
    estimatedCost.value !== null &&
    budget.value !== undefined &&
    estimatedCost.value > budget.value.max_llm_cost_micros,
)
const confidence = computed(() => props.plan.plan?.confidence ?? null)
const lowConfidence = computed(() => confidence.value !== null && confidence.value < 0.6)
const highRiskCount = computed(
  () => (props.plan.plan?.risks ?? []).filter((risk) => risk.severity === 'high').length,
)

type DryLight = { glyph: string; label: string; tone: 'success' | 'warning' | 'danger' | 'neutral' }

const dryLight = computed<DryLight>(() => {
  if (props.dryRunRunning) return { glyph: '●', label: texts.u2.dry.running, tone: 'warning' }
  const status = props.dryRun?.status
  if (status === 'passed')
    return { glyph: '✓', label: texts.u2.dry.passed(props.repairRounds), tone: 'success' }
  if (status === 'failed') return { glyph: '✕', label: texts.u2.dry.failed, tone: 'danger' }
  if (status === 'running') return { glyph: '●', label: texts.u2.dry.running, tone: 'warning' }
  return { glyph: '○', label: texts.u2.dry.notRun, tone: 'neutral' }
})

const canApprove = computed(
  () =>
    props.plan.status === 'validated' &&
    props.dryRun?.status === 'passed' &&
    (props.editDraftCount ?? 0) === 0,
)

const primaryAction = computed(() => {
  if ((props.editDraftCount ?? 0) > 0)
    return { key: 'save' as const, label: texts.u2.action.save, variant: 'primary' as const }
  if (props.plan.status === 'approved' || props.plan.status === 'frozen') return null
  if (props.plan.status === 'validated' && props.dryRun?.status === 'passed')
    return { key: 'approve' as const, label: texts.u2.action.approve, variant: 'seal' as const }
  return { key: 'dryRun' as const, label: texts.u2.action.dryRun, variant: 'primary' as const }
})

function onPrimary() {
  const action = primaryAction.value
  if (!action) return
  if (action.key === 'save') emit('save')
  else if (action.key === 'approve') emit('approve')
  else emit('dryRun')
}
</script>

<template>
  <div
    class="sticky z-[var(--z-sticky)] flex flex-wrap items-center gap-x-5 gap-y-2 border-y border-[var(--border)] bg-[var(--surface)] px-4"
    style="top: var(--header-h); min-height: var(--subbar-h)"
  >
    <span class="font-mono text-[length:var(--text-sm)] text-[var(--ink)]" data-testid="u2-host">{{
      host
    }}</span>
    <span
      class="font-mono text-[length:var(--text-xs)]"
      :class="estimatedOverBudget ? 'text-[var(--warning)]' : 'text-[var(--ink-muted)]'"
      data-testid="u2-verdict-estimate"
    >
      {{
        estimatedPages === null
          ? `预算 ${budget?.max_pages ?? '—'} 页`
          : texts.u2.verdict.estimate(estimatedPages, budget?.max_pages ?? 0)
      }}
    </span>
    <span
      class="font-mono text-[length:var(--text-xs)] text-[var(--ink-muted)]"
      data-testid="u2-verdict-duration"
    >
      {{
        props.dryRun?.estimated_duration_sec
          ? texts.u2.verdict.duration(Math.round(props.dryRun.estimated_duration_sec / 60))
          : formatDuration(null)
      }}
    </span>
    <span
      class="font-mono text-[length:var(--text-xs)]"
      :class="costOverBudget ? 'text-[var(--warning)]' : 'text-[var(--ink-muted)]'"
      data-testid="u2-verdict-cost"
    >
      {{
        estimatedCost === null
          ? `上限 ${formatCostMicros(budget?.max_llm_cost_micros)}`
          : texts.u2.verdict.cost(
              formatCostMicros(estimatedCost),
              formatCostMicros(budget?.max_llm_cost_micros),
            )
      }}
    </span>
    <span
      class="font-mono text-[length:var(--text-xs)]"
      :class="lowConfidence ? 'text-[var(--warning)]' : 'text-[var(--ink-muted)]'"
      data-testid="u2-verdict-confidence"
    >
      {{
        confidence === null
          ? '置信度 —'
          : lowConfidence
            ? texts.u2.verdict.lowConfidence(formatConfidence(confidence))
            : texts.u2.verdict.confidence(formatConfidence(confidence))
      }}
    </span>
    <span
      v-if="highRiskCount > 0"
      class="font-mono text-[length:var(--text-xs)] text-[var(--warning)]"
    >
      高风险 {{ highRiskCount }}
    </span>
    <span
      class="font-mono text-[length:var(--text-xs)]"
      :class="{
        'text-[var(--success)]': dryLight.tone === 'success',
        'text-[var(--warning)]': dryLight.tone === 'warning',
        'text-[var(--danger)]': dryLight.tone === 'danger',
        'text-[var(--ink-faint)]': dryLight.tone === 'neutral',
      }"
      data-testid="u2-verdict-dry"
    >
      干跑 {{ dryLight.glyph }} {{ dryLight.label }}
    </span>

    <span class="ml-auto flex items-center gap-2">
      <CsButton
        v-if="(props.editDraftCount ?? 0) > 0"
        variant="ghost"
        size="sm"
        data-testid="u2-action-discard"
        @click="emit('discard')"
      >
        {{ texts.u2.action.discard }}
      </CsButton>
      <CsButton
        v-if="props.plan.status === 'approved' || props.plan.status === 'frozen'"
        variant="secondary"
        size="sm"
        data-testid="u2-action-createRevision"
        @click="emit('createRevision')"
      >
        {{ texts.u2.action.createRevision }}
      </CsButton>
      <CsButton
        v-if="primaryAction"
        :variant="primaryAction.variant"
        size="sm"
        :data-testid="`u2-action-${primaryAction.key}`"
        @click="onPrimary"
      >
        {{ primaryAction.label }}
      </CsButton>
      <span
        v-else-if="!canApprove && props.plan.status === 'draft'"
        class="text-[length:var(--text-xs)] text-[var(--ink-faint)]"
      >
        {{ texts.u2.dry.blockedApprove }}
      </span>
    </span>
  </div>
</template>
