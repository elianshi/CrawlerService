<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { RouterLink, useRoute } from 'vue-router'
import CsBadge from '../components/base/CsBadge.vue'
import CsButton from '../components/base/CsButton.vue'
import CsDialog from '../components/base/CsDialog.vue'
import CsEmptyState from '../components/base/CsEmptyState.vue'
import CsErrorSummary from '../components/base/CsErrorSummary.vue'
import CsSpinner from '../components/base/CsSpinner.vue'
import CsTabs from '../components/base/CsTabs.vue'
import CsTextarea from '../components/base/CsTextarea.vue'
import CsTextInput from '../components/base/CsTextInput.vue'
import DiffView from '../components/plan/DiffView.vue'
import DryRunPanel from '../components/plan/DryRunPanel.vue'
import EditableFieldRow from '../components/plan/EditableFieldRow.vue'
import EvidenceList from '../components/plan/EvidenceList.vue'
import PlanFieldRow from '../components/plan/PlanFieldRow.vue'
import PlanSection from '../components/plan/PlanSection.vue'
import PlanVersionHistory from '../components/plan/PlanVersionHistory.vue'
import PlanVerdictBar from '../components/plan/PlanVerdictBar.vue'
import {
  approvePlan,
  dryRunPlan,
  editPlan,
  getPlan,
  listPlanRevisions,
  rejectPlan,
} from '../api/plans'
import { isApiError, toApiError } from '../api/error-types'
import { usePlanEditor } from '../composables/usePlanEditor'
import { formatConfidence, formatCostMicros } from '../api/types'
import { texts } from '../i18n/texts'
import type { DryRunSummary, PlanDetailResponse, RevisionItem, SiteProfile } from '../api/types'

/**
 * U2 计划审查台（US-2/3/4；u2-plan-review.md）。
 * 只读分节 + 白名单编辑 + 干跑结果 + 批准/拒绝 + 版本历史与 diff。
 * 数据源：GET /v1/plans/{id}（fixture 可切）；编辑 PATCH；批准 POST approve；拒绝 POST reject。
 */

const route = useRoute()
const analysisId = computed(() => String(route.params.analysisId ?? ''))
const planId = computed(() => String(route.query.plan ?? ''))

const plan = ref<PlanDetailResponse | null>(null)
const revisions = ref<RevisionItem[]>([])
const loading = ref(true)
const loadError = ref<unknown>(null)
const actionError = ref<unknown>(null)
const dryRunRunning = ref(false)
const toast = ref<string | null>(null)

const activeTab = ref<'evidence' | 'dryrun' | 'versions'>('evidence')
const highlightEvidence = ref<string | null>(null)
const approveOpen = ref(false)
const rejectOpen = ref(false)
const diffOpen = ref(false)
const diffVersion = ref<number | null>(null)
const approveNote = ref('')
const rejectReason = ref('')
const approving = ref(false)
const rejecting = ref(false)

const editor = usePlanEditor({ plan: () => plan.value })

const FETCH_MODE_OPTIONS = [
  { value: 'http', label: 'http（HTTP 直抓）' },
  { value: 'headless_browser', label: 'headless_browser（无头浏览器渲染）' },
  { value: 'fingerprint_browser_mcp', label: 'fingerprint_browser_mcp（指纹浏览器 MCP）' },
  { value: 'cli', label: 'cli（命令行抓取器）' },
  { value: 'provider', label: 'provider（外部 Provider）' },
]

onMounted(load)

async function load() {
  if (!planId.value) {
    loading.value = false
    return
  }
  loading.value = true
  loadError.value = null
  try {
    plan.value = await getPlan(planId.value)
    revisions.value = (await listPlanRevisions(planId.value)).items
  } catch (cause) {
    loadError.value = toApiError(cause)
  } finally {
    loading.value = false
  }
}

const repairRounds = computed(
  () => revisions.value.filter((item) => item.source === 'dry_run_fix').length,
)

async function onDryRun() {
  if (!plan.value) return
  dryRunRunning.value = true
  actionError.value = null
  try {
    await dryRunPlan(plan.value.plan_id)
    plan.value = await getPlan(plan.value.plan_id)
    revisions.value = (await listPlanRevisions(plan.value.plan_id)).items
    activeTab.value = 'dryrun'
  } catch (cause) {
    actionError.value = toApiError(cause)
  } finally {
    dryRunRunning.value = false
  }
}

async function onSave() {
  if (!plan.value || !editor.hasDrafts.value) return
  editor.busy.value = true
  actionError.value = null
  try {
    const result = await editPlan(plan.value.plan_id, {
      base_version: plan.value.version,
      edits: editor.toEdits(),
      note: editor.note.value || undefined,
    })
    toast.value = result.requires_dry_run ? texts.u2.dry.needsDryRun : null
    plan.value = await getPlan(plan.value.plan_id, result.version)
    revisions.value = (await listPlanRevisions(plan.value.plan_id)).items
    editor.discardAll()
  } catch (cause) {
    if (isApiError(cause) && cause.status === 409) {
      editor.markConflict(plan.value.version + 1)
      actionError.value = cause
    } else if (isApiError(cause) && cause.code === 'plan_not_editable') {
      editor.markNotEditable(cause.allowedFields ?? [])
      actionError.value = cause
    } else {
      actionError.value = toApiError(cause)
    }
  } finally {
    editor.busy.value = false
  }
}

async function onApprove() {
  if (!plan.value) return
  approving.value = true
  actionError.value = null
  try {
    await approvePlan(plan.value.plan_id, {
      base_version: plan.value.version,
      note: approveNote.value || undefined,
    })
    approveOpen.value = false
    approveNote.value = ''
    plan.value = await getPlan(plan.value.plan_id)
    revisions.value = (await listPlanRevisions(plan.value.plan_id)).items
  } catch (cause) {
    actionError.value = toApiError(cause)
  } finally {
    approving.value = false
  }
}

async function onReject() {
  if (!plan.value || !rejectReason.value.trim()) return
  rejecting.value = true
  actionError.value = null
  try {
    await rejectPlan(plan.value.plan_id, {
      base_version: plan.value.version,
      reason: rejectReason.value.trim(),
    })
    rejectOpen.value = false
    rejectReason.value = ''
    plan.value = await getPlan(plan.value.plan_id)
  } catch (cause) {
    actionError.value = toApiError(cause)
  } finally {
    rejecting.value = false
  }
}

function onVersionDiff(version: number) {
  diffVersion.value = version
  diffOpen.value = true
}

function onVersionSwitch(version: number) {
  void (async () => {
    if (!plan.value) return
    plan.value = await getPlan(plan.value.plan_id, version)
  })()
}

/** 契约 dry_run 字段可选，视图类型要求非可选字段；集中转换一次。 */
const dryRunSummary = computed<DryRunSummary | null>(
  () => (plan.value?.dry_run ?? null) as DryRunSummary | null,
)

const statusLabel = computed(() => {
  if (!plan.value) return ''
  const status = plan.value.status as
    'draft' | 'validated' | 'approved' | 'frozen' | 'rejected' | 'superseded'
  const table = texts.u2.status
  return status in table ? table[status] : status
})

const siteType = computed(() => {
  const profile = (plan.value?.plan as { site_type?: string } | undefined)?.site_type
  return profile ?? plan.value?.plan?.scope?.languages?.join('/') ?? ''
})

const rationale = computed(() => plan.value?.plan?.rationale ?? '')
const lowConfidenceFields = computed(() => plan.value?.plan?.low_confidence_fields ?? [])
const evidence = computed(() => plan.value?.plan?.evidence ?? [])
const risks = computed(() => plan.value?.plan?.risks ?? [])
const unknowns = computed(() => plan.value?.plan?.unknowns ?? [])
const sections = computed(() => plan.value?.plan?.scope?.include_patterns ?? [])
const excludedPatterns = computed(() => plan.value?.plan?.scope?.exclude_patterns ?? [])
const urlTemplates = computed(() =>
  [...(plan.value?.plan?.scope?.url_templates ?? [])].sort(
    (a, b) => b.estimated_count - a.estimated_count,
  ),
)
const archetypes = computed(() => plan.value?.plan?.page_archetypes ?? [])
const isApproved = computed(
  () => plan.value?.status === 'approved' || plan.value?.status === 'frozen',
)
const canEdit = computed(
  () => plan.value !== null && !isApproved.value && plan.value.status !== 'superseded',
)

const tabs = computed(() => [
  {
    id: 'evidence',
    label: texts.u2.tabs.evidence,
    badge: evidence.value.length ? String(evidence.value.length) : undefined,
  },
  { id: 'dryrun', label: texts.u2.tabs.dryrun },
  {
    id: 'versions',
    label: texts.u2.tabs.versions,
    badge: revisions.value.length ? String(revisions.value.length) : undefined,
  },
])

function hostOf(seed: string | undefined): string {
  if (!seed) return ''
  try {
    return new URL(seed).host
  } catch {
    return seed
  }
}
</script>

<template>
  <div class="flex flex-col gap-4 py-[var(--space-5)]">
    <RouterLink
      :to="{ name: 'analysis', params: { analysisId } }"
      class="cs-focus self-start rounded-[var(--radius-xs)] text-[length:var(--text-sm)]"
    >
      ← 分析
    </RouterLink>

    <CsSpinner v-if="loading" label="加载计划…" />

    <CsErrorSummary v-else-if="loadError" :error="loadError" title="找不到这份计划">
      <template #actions>
        <RouterLink :to="{ name: 'analyze-submit' }">
          <CsButton variant="primary">{{ texts.u1.notFound.action }}</CsButton>
        </RouterLink>
      </template>
    </CsErrorSummary>

    <CsEmptyState
      v-else-if="!plan"
      :title="texts.u1.notFound.title"
      description="该分析没有生成计划。"
    >
      <template #actions>
        <RouterLink :to="{ name: 'analyze-submit' }">
          <CsButton variant="primary">{{ texts.u1.notFound.action }}</CsButton>
        </RouterLink>
      </template>
    </CsEmptyState>

    <template v-else>
      <!-- 标题行 -->
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 class="font-mono text-[length:var(--text-lg)] leading-[var(--leading-lg)]">
            {{ texts.u2.crumb(hostOf(plan.plan.scope.seeds[0]), plan.version) }}
          </h1>
          <p
            class="mt-1 flex flex-wrap items-center gap-2 text-[length:var(--text-sm)] text-[var(--ink-muted)]"
          >
            <CsBadge tone="info">{{ statusLabel }}</CsBadge>
            <span class="font-mono">{{ plan.plan_id }} · v{{ plan.version }}</span>
            <span v-if="siteType" class="font-mono">{{ siteType }}</span>
            <span>置信度 {{ formatConfidence(plan.plan.confidence) }}</span>
          </p>
          <p
            v-if="isApproved"
            class="mt-2 inline-block border-2 border-[var(--seal)] bg-[var(--seal-tint)] px-3 py-1 text-[length:var(--text-sm)] font-semibold text-[var(--seal-on-paper)]"
          >
            {{ texts.u2.locked(plan.version) }}
          </p>
        </div>
        <CsButton
          v-if="plan.status !== 'approved' && plan.status !== 'frozen'"
          variant="secondary"
          size="sm"
          @click="rejectOpen = true"
        >
          {{ texts.u2.action.reject }}
        </CsButton>
      </div>

      <PlanVerdictBar
        :plan="plan"
        :analysis-id="analysisId"
        :dry-run="dryRunSummary"
        :repair-rounds="repairRounds"
        :dry-run-running="dryRunRunning"
        :edit-draft-count="editor.count.value"
        @dry-run="onDryRun"
        @approve="approveOpen = true"
        @reject="rejectOpen = true"
        @save="onSave"
        @discard="editor.discardAll()"
        @create-revision="canEdit = true"
      />

      <CsErrorSummary
        v-if="actionError"
        :error="actionError"
        :suggestion="
          editor.conflict.value ? texts.u2.edit.conflict(editor.conflict.value ?? 0) : undefined
        "
      />
      <p
        v-else-if="toast"
        role="status"
        class="rounded-[var(--radius-sm)] bg-[var(--brand-tint)] px-3 py-2 text-[length:var(--text-sm)] text-[var(--brand)]"
      >
        {{ toast }}
      </p>

      <!-- 变更草稿条 -->
      <div
        v-if="editor.hasDrafts.value"
        class="sticky z-[var(--z-sticky)] flex items-center justify-between gap-3 rounded-[var(--radius-sm)] bg-[var(--brand-tint)] px-4 py-2"
        style="top: calc(var(--header-h) + var(--subbar-h))"
        data-testid="u2-edit-draft-bar"
      >
        <span class="text-[length:var(--text-sm)] text-[var(--brand)]">{{
          texts.u2.edit.draftBar(editor.count.value)
        }}</span>
        <div class="flex items-center gap-2">
          <CsTextInput v-model="editor.note.value" placeholder="备注（可选）" class="max-w-64" />
          <CsButton variant="ghost" size="sm" @click="editor.discardAll()">{{
            texts.u2.action.discard
          }}</CsButton>
          <CsButton
            variant="primary"
            size="sm"
            :loading="editor.busy.value"
            data-testid="u2-action-save"
            @click="onSave"
          >
            {{ texts.u2.action.save }}
          </CsButton>
        </div>
      </div>

      <div
        class="grid gap-[var(--space-5)] lg:grid-cols-[minmax(0,1fr)_var(--rail-w-md)] xl:grid-cols-[minmax(0,1fr)_var(--rail-w)]"
      >
        <!-- 正文分节 -->
        <div class="flex flex-col">
          <PlanSection
            :index="1"
            :title="texts.u2.section.scope"
            section-id="scope"
            :description="`种子 ${plan.plan.scope.seeds.length} · 允许主机 ${plan.plan.scope.allowed_hosts.join('、')}`"
          >
            <PlanFieldRow label="种子" mono>
              <span
                v-for="seed in plan.plan.scope.seeds.slice(0, 5)"
                :key="seed"
                class="block break-all"
                >{{ seed }}</span
              >
              <span v-if="plan.plan.scope.seeds.length > 5" class="text-[var(--ink-faint)]"
                >+{{ plan.plan.scope.seeds.length - 5 }}</span
              >
            </PlanFieldRow>
            <EditableFieldRow
              v-if="editor.isEditable('scope.allowed_hosts')"
              field="scope.allowed_hosts"
              label="允许主机"
              :plan="plan"
              :editor="editor"
            />
            <PlanFieldRow v-else label="允许主机" mono>{{
              plan.plan.scope.allowed_hosts.join('、')
            }}</PlanFieldRow>

            <div class="mt-3">
              <h3 class="mb-1 text-[length:var(--text-sm)] font-medium text-[var(--ink-muted)]">
                包含模式
              </h3>
              <ul class="flex flex-col gap-1">
                <li
                  v-for="pattern in sections"
                  :key="pattern.pattern"
                  class="flex flex-wrap items-baseline gap-2"
                >
                  <code class="font-mono text-[length:var(--text-sm)]">{{ pattern.pattern }}</code>
                  <span class="text-[length:var(--text-sm)] text-[var(--ink-muted)]">{{
                    pattern.reason
                  }}</span>
                </li>
              </ul>
              <EditableFieldRow
                v-if="editor.isEditable('scope.include_patterns')"
                field="scope.include_patterns"
                label="添加包含模式"
                :plan="plan"
                :editor="editor"
                :index="null"
              />
            </div>

            <div class="mt-3">
              <h3 class="mb-1 text-[length:var(--text-sm)] font-medium text-[var(--ink-muted)]">
                排除模式
              </h3>
              <ul class="flex flex-col gap-1">
                <li
                  v-for="pattern in excludedPatterns"
                  :key="pattern.pattern"
                  class="flex flex-wrap items-baseline gap-2"
                >
                  <code
                    class="font-mono text-[length:var(--text-sm)] line-through decoration-[var(--ink-faint)]"
                    >{{ pattern.pattern }}</code
                  >
                  <span class="text-[length:var(--text-sm)] text-[var(--ink-muted)]">{{
                    pattern.reason
                  }}</span>
                </li>
              </ul>
              <EditableFieldRow
                v-if="editor.isEditable('scope.exclude_patterns')"
                field="scope.exclude_patterns"
                label="添加排除模式"
                :plan="plan"
                :editor="editor"
                :index="null"
              />
            </div>

            <div v-if="urlTemplates.length" class="mt-4" data-testid="u2-scope-map">
              <h3 class="mb-2 text-[length:var(--text-sm)] font-medium text-[var(--ink-muted)]">
                URL 模板地图（按估计数量排序）
              </h3>
              <ul class="flex flex-col gap-1">
                <li
                  v-for="template in urlTemplates"
                  :key="template.template"
                  class="flex items-center gap-2"
                >
                  <code class="w-56 shrink-0 truncate font-mono text-[length:var(--text-xs)]">{{
                    template.template
                  }}</code>
                  <span class="h-2 flex-1 rounded-full bg-[var(--brand-tint)]">
                    <span
                      class="block h-2 rounded-full bg-[var(--brand)]"
                      :style="{
                        width: `${Math.min(100, Math.round((template.estimated_count / Math.max(1, urlTemplates[0]?.estimated_count ?? 1)) * 100))}%`,
                      }"
                    />
                  </span>
                  <span class="font-mono text-[length:var(--text-xs)] text-[var(--ink-muted)]"
                    >est. {{ template.estimated_count }} 页</span
                  >
                  <span class="font-mono text-[length:var(--text-xs)] text-[var(--ink-faint)]"
                    >置信 {{ template.confidence }}</span
                  >
                </li>
              </ul>
            </div>
          </PlanSection>

          <PlanSection
            :index="2"
            :title="texts.u2.section.strategy"
            section-id="strategy"
            description="抓取模式、限速、超时重试、分页、抽取、去重"
          >
            <PlanFieldRow label="默认抓取模式" mono>{{
              plan.plan.strategy.default_fetch.mode
            }}</PlanFieldRow>
            <EditableFieldRow
              v-if="editor.isEditable('strategy.per_host.delay_ms')"
              field="strategy.per_host.delay_ms"
              label="按 host 间隔"
              unit="ms"
              :plan="plan"
              :editor="editor"
            />
            <PlanFieldRow v-else label="按 host 间隔" mono
              >{{ plan.plan.strategy.per_host.delay_ms }} ms</PlanFieldRow
            >
            <PlanFieldRow label="并发 / 上限" mono
              >{{ plan.plan.strategy.per_host.concurrency }} /
              {{ plan.plan.strategy.per_host.max_rps }} rps</PlanFieldRow
            >
            <PlanFieldRow label="超时" mono
              >连接 {{ plan.plan.strategy.timeouts.connect_ms }} ms · 读
              {{ plan.plan.strategy.timeouts.read_ms }} ms · 总
              {{ plan.plan.strategy.timeouts.total_ms }} ms</PlanFieldRow
            >
            <PlanFieldRow label="抽取引擎" mono>{{
              plan.plan.strategy.extraction.default_engine
            }}</PlanFieldRow>
          </PlanSection>

          <PlanSection
            :index="3"
            :title="texts.u2.section.archetypes"
            section-id="archetypes"
            description="每类页面的匹配、抓取、抽取与预期产出"
          >
            <div class="flex flex-col gap-3">
              <article
                v-for="(archetype, index) in archetypes"
                :id="`u2-archetype-card-${archetype.id}`"
                :key="archetype.id"
                :data-testid="`u2-archetype-card-${archetype.id}`"
                class="rounded-[var(--radius-md)] border border-[var(--border)] p-3"
              >
                <header class="flex flex-wrap items-baseline gap-2">
                  <h3 class="text-[length:var(--text-md)] font-semibold">{{ archetype.name }}</h3>
                  <span class="font-mono text-[length:var(--text-xs)] text-[var(--ink-faint)]">{{
                    archetype.id
                  }}</span>
                  <span
                    class="font-mono text-[length:var(--text-xs)]"
                    :class="
                      (archetype.confidence ?? 1) < 0.6
                        ? 'text-[var(--warning)]'
                        : 'text-[var(--ink-muted)]'
                    "
                  >
                    置信 {{ archetype.confidence }}
                  </span>
                </header>
                <p class="mt-2 font-mono text-[length:var(--text-xs)] text-[var(--ink-muted)]">
                  匹配 {{ archetype.match.url_patterns.join('、') }}
                </p>
                <EditableFieldRow
                  v-if="editor.isEditable('page_archetypes[*].fetch.mode')"
                  field="page_archetypes[*].fetch.mode"
                  label="抓取模式"
                  :plan="plan"
                  :editor="editor"
                  :index="index"
                  :options="FETCH_MODE_OPTIONS"
                />
                <PlanFieldRow v-else label="抓取模式" mono>{{ archetype.fetch.mode }}</PlanFieldRow>
                <PlanFieldRow label="抽取" mono>
                  {{ archetype.extract.engine }} · 内容 {{ archetype.extract.selectors.content }} ·
                  标题 {{ archetype.extract.selectors.title }}
                </PlanFieldRow>
                <PlanFieldRow label="预期产出" mono>
                  ≥ {{ archetype.expected_yield.min_chars }} 字 · 质量下限
                  {{ archetype.expected_yield.quality_floor }}
                </PlanFieldRow>
                <p
                  v-if="archetype.sample_urls.length"
                  class="mt-2 font-mono text-[length:var(--text-xs)] text-[var(--ink-muted)]"
                >
                  样本 {{ archetype.sample_urls.length }} 个：{{ archetype.sample_urls.join('、') }}
                </p>
              </article>
            </div>
          </PlanSection>

          <PlanSection
            :index="4"
            :title="texts.u2.section.knowledge"
            section-id="knowledge"
            description="入库形态：知识库、分组、切片、上下文增强"
          >
            <EditableFieldRow
              v-if="editor.isEditable('knowledge.knowledge_base_id')"
              field="knowledge.knowledge_base_id"
              label="知识库"
              :plan="plan"
              :editor="editor"
            />
            <PlanFieldRow v-else label="知识库" mono>{{
              plan.plan.knowledge.knowledge_base_id ?? '—'
            }}</PlanFieldRow>
            <PlanFieldRow label="文档分组" mono>{{
              plan.plan.knowledge.document_grouping
            }}</PlanFieldRow>
            <PlanFieldRow label="切片" mono>
              {{ plan.plan.knowledge.chunking.strategy }} · max
              {{ plan.plan.knowledge.chunking.max_tokens }} tokens · 父子
              {{ plan.plan.knowledge.chunking.parent_child ? '开' : '关' }}
            </PlanFieldRow>
            <PlanFieldRow label="上下文增强" mono>{{
              plan.plan.knowledge.contextualization.enabled ? '开' : '关'
            }}</PlanFieldRow>
          </PlanSection>

          <PlanSection
            :index="5"
            :title="texts.u2.section.budget"
            section-id="budget"
            description="页数、字节、时长、LLM 成本与调用上限"
          >
            <EditableFieldRow
              v-if="editor.isEditable('scope.max_pages')"
              field="scope.max_pages"
              label="页数上限"
              unit="页"
              :plan="plan"
              :editor="editor"
            />
            <PlanFieldRow v-else label="页数上限" mono>{{
              plan.plan.scope.max_pages
            }}</PlanFieldRow>
            <PlanFieldRow label="字节上限" mono>{{ plan.plan.budget.max_bytes }}</PlanFieldRow>
            <PlanFieldRow label="时长上限" mono
              >{{ plan.plan.budget.max_duration_sec }} 秒</PlanFieldRow
            >
            <EditableFieldRow
              v-if="editor.isEditable('budget.max_llm_cost_micros')"
              field="budget.max_llm_cost_micros"
              label="LLM 成本上限"
              unit="micros"
              :plan="plan"
              :editor="editor"
            />
            <PlanFieldRow v-else label="LLM 成本上限" mono>{{
              formatCostMicros(plan.plan.budget.max_llm_cost_micros)
            }}</PlanFieldRow>
            <PlanFieldRow label="LLM 调用上限" mono>{{
              plan.plan.budget.max_llm_calls
            }}</PlanFieldRow>
          </PlanSection>

          <PlanSection
            :index="6"
            :title="texts.u2.section.stopping"
            section-id="stopping"
            description="停止规则、饱和度与重爬策略"
          >
            <PlanFieldRow
              v-for="rule in plan.plan.stopping.rules"
              :key="`${rule.metric}${rule.op}`"
              label="停止规则"
              mono
            >
              {{ rule.metric }} {{ rule.op }} {{ rule.threshold }}（样本 ≥ {{ rule.min_samples }}）→
              {{ rule.action }}
            </PlanFieldRow>
            <PlanFieldRow label="饱和度" mono>
              {{ plan.plan.stopping.saturation.metric }} &lt;
              {{ plan.plan.stopping.saturation.threshold }} 于
              {{ plan.plan.stopping.saturation.window_pages }} 页
            </PlanFieldRow>
            <EditableFieldRow
              v-if="editor.isEditable('recrawl.enabled')"
              field="recrawl.enabled"
              label="重爬"
              :plan="plan"
              :editor="editor"
            />
            <PlanFieldRow v-else label="重爬" mono>{{
              plan.plan.recrawl.enabled ? '开' : '关'
            }}</PlanFieldRow>
          </PlanSection>

          <PlanSection
            :index="7"
            :title="texts.u2.section.risk"
            section-id="risk"
            description="风险与未知项（高 → 中 → 低）"
          >
            <p
              v-if="!risks.length && !unknowns.length"
              class="text-[length:var(--text-sm)] text-[var(--success)]"
            >
              {{ texts.u2.risk.empty }}
            </p>
            <ul class="flex flex-col gap-2">
              <li
                v-for="(risk, index) in [...risks].sort(
                  (a, b) =>
                    ['high', 'medium', 'low'].indexOf(b.severity) -
                    ['high', 'medium', 'low'].indexOf(a.severity),
                )"
                :key="risk.code"
                :data-testid="`u2-risk-${index + 1}`"
                class="rounded-[var(--radius-sm)] border border-[var(--border)] p-2"
              >
                <p class="flex items-center gap-2 text-[length:var(--text-sm)]">
                  <span
                    :class="
                      risk.severity === 'high'
                        ? 'text-[var(--danger)]'
                        : risk.severity === 'medium'
                          ? 'text-[var(--warning)]'
                          : 'text-[var(--ink-faint)]'
                    "
                  >
                    {{ risk.severity === 'high' ? '●' : risk.severity === 'medium' ? '◐' : '○' }}
                    {{
                      risk.severity === 'high'
                        ? texts.u2.risk.high
                        : risk.severity === 'medium'
                          ? texts.u2.risk.mid
                          : texts.u2.risk.low
                    }}
                  </span>
                  <code class="font-mono text-[length:var(--text-xs)]">{{ risk.code }}</code>
                </p>
                <p class="mt-1 text-[length:var(--text-sm)] text-[var(--ink)]">
                  {{ risk.description }}
                </p>
                <p
                  v-if="risk.mitigation"
                  class="mt-1 rounded-[var(--radius-xs)] bg-[var(--surface-2)] px-2 py-1 text-[length:var(--text-sm)] text-[var(--ink-muted)]"
                >
                  {{ texts.u2.risk.mitigation }}：{{ risk.mitigation }}
                </p>
              </li>
              <li
                v-for="(unknown, index) in unknowns"
                :key="unknown.question"
                :data-testid="`u2-unknown-${index + 1}`"
                class="rounded-[var(--radius-sm)] border border-dashed border-[var(--border)] p-2"
              >
                <p class="text-[length:var(--text-sm)] text-[var(--ink)]">{{ unknown.question }}</p>
                <p
                  v-if="unknown.suggested_probe"
                  class="mt-1 font-mono text-[length:var(--text-xs)] text-[var(--ink-muted)]"
                >
                  建议探测：{{ unknown.suggested_probe }}
                </p>
              </li>
            </ul>
          </PlanSection>

          <PlanSection
            :index="8"
            :title="texts.u2.section.rationale"
            section-id="rationale"
            description="模型结论（已附证据）与低置信字段"
          >
            <p class="max-w-[var(--measure)] text-[length:var(--text-base)] text-[var(--ink)]">
              {{ rationale }}
            </p>
            <p
              v-if="lowConfidenceFields.length"
              class="mt-2 text-[length:var(--text-sm)] text-[var(--warning)]"
            >
              ? 低置信：{{ lowConfidenceFields.join(' · ') }}
            </p>
          </PlanSection>

          <PlanSection
            :index="9"
            :title="texts.u2.section.versions"
            section-id="versions"
            description="版本治理（倒序）"
          >
            <PlanVersionHistory
              :revisions="revisions"
              :current-version="plan.version"
              @diff="onVersionDiff"
              @switch="onVersionSwitch"
            />
          </PlanSection>
        </div>

        <!-- 右侧栏 -->
        <aside
          class="flex flex-col gap-3 lg:sticky"
          style="top: calc(var(--header-h) + var(--subbar-h) + var(--space-3)); align-self: start"
        >
          <CsTabs v-model:active="activeTab" :tabs="tabs" />
          <div
            v-show="activeTab === 'evidence'"
            role="tabpanel"
            :aria-labelledby="`tab-evidence`"
            class="max-h-[70vh] overflow-y-auto pr-1"
          >
            <EvidenceList
              :evidence="(evidence as SiteProfile['evidence']) ?? []"
              :highlight-id="highlightEvidence"
            />
          </div>
          <div
            v-show="activeTab === 'dryrun'"
            role="tabpanel"
            :aria-labelledby="`tab-dryrun`"
            class="max-h-[70vh] overflow-y-auto pr-1"
          >
            <DryRunPanel :dry-run="dryRunSummary" :revisions="revisions" :running="dryRunRunning" />
          </div>
          <div
            v-show="activeTab === 'versions'"
            role="tabpanel"
            :aria-labelledby="`tab-versions`"
            class="max-h-[70vh] overflow-y-auto pr-1"
          >
            <PlanVersionHistory
              :revisions="revisions"
              :current-version="plan.version"
              @diff="onVersionDiff"
              @switch="onVersionSwitch"
            />
          </div>
        </aside>
      </div>
    </template>

    <!-- 批准对话框 -->
    <CsDialog
      :open="approveOpen"
      :title="texts.u2.approve.dialogTitle"
      initial-focus="cancel"
      data-testid="u2-approve-dialog"
      @close="approveOpen = false"
    >
      <template #actions>
        <CsButton
          variant="seal"
          :loading="approving"
          data-testid="u2-approve-confirm"
          @click="onApprove"
        >
          {{ texts.u2.approve.confirm }}
        </CsButton>
      </template>
      <p class="text-[length:var(--text-base)] text-[var(--ink-muted)]">
        {{ texts.u2.approve.dialogBody }}
      </p>
      <p v-if="plan" class="mt-2 font-mono text-[length:var(--text-sm)] text-[var(--ink)]">
        v{{ plan.version }} · 估算 {{ plan.dry_run?.estimated_pages ?? '—' }} 页 · 成本
        {{ formatCostMicros(plan.dry_run?.estimated_llm_cost_micros) }} · 干跑
        {{ repairRounds }} 轮修订
      </p>
      <label class="mt-3 block text-[length:var(--text-sm)] text-[var(--ink-muted)]">
        {{ texts.u2.approve.noteLabel }}
        <CsTextInput v-model="approveNote" class="mt-1" />
      </label>
    </CsDialog>

    <!-- 拒绝对话框 -->
    <CsDialog
      :open="rejectOpen"
      :title="texts.u2.reject.dialogTitle"
      initial-focus="confirm"
      data-testid="u2-reject-dialog"
      @close="rejectOpen = false"
    >
      <template #cancel-label>取消</template>
      <template #actions>
        <CsButton
          variant="danger"
          :loading="rejecting"
          :disabled="!rejectReason.trim()"
          @click="onReject"
          >拒绝</CsButton
        >
      </template>
      <label class="block text-[length:var(--text-sm)] text-[var(--ink-muted)]">
        {{ texts.u2.reject.reasonLabel }}
        <CsTextarea v-model="rejectReason" :rows="2" class="mt-1" />
      </label>
    </CsDialog>

    <DiffView
      :open="diffOpen"
      :revision="revisions.find((item) => item.version === diffVersion) ?? null"
      :compare-to="diffVersion ?? undefined"
      @close="diffOpen = false"
    />
  </div>
</template>
