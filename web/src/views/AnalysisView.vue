<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import AnalysisProgress from '../components/analysis/AnalysisProgress.vue'
import CsButton from '../components/base/CsButton.vue'
import CsEmptyState from '../components/base/CsEmptyState.vue'
import CsErrorSummary from '../components/base/CsErrorSummary.vue'
import CsSpinner from '../components/base/CsSpinner.vue'
import { useAnalysisStore } from '../stores/analyses'
import { texts } from '../i18n/texts'

/**
 * 分析页（US-1 的 S5–S9）：queued/analyzing 显示进度台账；ready 自动进入 U2 审查台；
 * failed 显示失败面板（重试分析 / 修改输入）。S11：刷新或返回时先取快照再接 SSE。
 */

const props = defineProps<{ analysisId: string }>()

const router = useRouter()
const store = useAnalysisStore()

const loadError = ref<unknown>(null)
const failure = ref<{ code: string; message?: string } | null>(null)

onMounted(async () => {
  const detail = await store.load(props.analysisId)
  if (!detail) loadError.value = store.error
  else if (detail.status === 'ready') openPlan(detail)
  else if (detail.status === 'failed' || detail.status === 'cancelled') {
    failure.value = { code: detail.error?.code ?? 'internal_error', message: detail.error?.message }
  }
})

function openPlan(detail: { latest_plan?: { plan_id?: string; version?: number } | null }) {
  const planId = detail.latest_plan?.plan_id
  if (!planId) return
  void router.replace({
    name: 'analysis-plan',
    params: { analysisId: props.analysisId },
    query: { plan: planId },
  })
}

function onReady(payload: { planId: string; version: number }) {
  void router.replace({
    name: 'analysis-plan',
    params: { analysisId: props.analysisId },
    query: { plan: payload.planId, version: payload.version },
  })
}

function onFailed(payload: { code: string; message?: string }) {
  failure.value = payload
  void store.load(props.analysisId)
}

const statusLabel = computed(() => store.detail?.status ?? '…')
const showProgress = computed(
  () =>
    !failure.value &&
    (store.detail?.status === 'queued' || store.detail?.status === 'analyzing' || !store.detail),
)

async function retry() {
  failure.value = null
  store.reset()
  const detail = await store.load(props.analysisId)
  if (!detail) loadError.value = store.error
  else if (detail.status === 'ready') openPlan(detail)
}

const failSuggestion = computed(() => {
  if (!failure.value) return undefined
  if (failure.value.code === 'analysis_budget_exceeded') return texts.u1.err.budget
  if (failure.value.code === 'site_unreachable' || failure.value.code === 'url_rejected_by_guard')
    return texts.u1.err.unreachable
  return undefined
})
</script>

<template>
  <div class="flex flex-col gap-[var(--space-5)] py-[var(--space-6)]">
    <RouterLink
      to="/"
      class="cs-focus self-start rounded-[var(--radius-xs)] text-[length:var(--text-sm)]"
    >
      {{ texts.u1.back }}
    </RouterLink>

    <CsSpinner v-if="store.loading && !store.detail" label="加载分析状态…" />

    <CsErrorSummary
      v-else-if="loadError && !store.detail"
      :error="loadError"
      :title="texts.u1.notFound.title"
    >
      <template #actions>
        <RouterLink to="/">
          <CsButton variant="primary">{{ texts.u1.notFound.action }}</CsButton>
        </RouterLink>
      </template>
    </CsErrorSummary>

    <template v-else-if="failure">
      <div data-testid="u1-fail-panel">
        <CsErrorSummary
          :error="{ code: failure.code, message: failure.message }"
          :title="texts.u1.fail.title"
          :suggestion="failSuggestion"
        >
          <template #actions>
            <CsButton variant="primary" data-testid="u1-retry" @click="retry">{{
              texts.u1.fail.actionRetry
            }}</CsButton>
            <RouterLink to="/">
              <CsButton variant="secondary" data-testid="u1-edit-input">{{
                texts.u1.fail.actionEdit
              }}</CsButton>
            </RouterLink>
          </template>
        </CsErrorSummary>
      </div>
      <p class="text-[length:var(--text-sm)] text-[var(--ink-muted)]">状态：{{ statusLabel }}</p>
    </template>

    <template v-else-if="showProgress">
      <AnalysisProgress
        :analysis-id="props.analysisId"
        :initial-status="store.detail?.status"
        @ready="onReady"
        @failed="onFailed"
      />
      <p class="font-mono text-[length:var(--text-xs)] text-[var(--ink-faint)]">
        分析编号 {{ props.analysisId }}
      </p>
    </template>

    <CsEmptyState
      v-else
      :title="texts.u1.notFound.title"
      description="这次分析可能已结束或不存在。"
    >
      <template #actions>
        <RouterLink to="/">
          <CsButton variant="primary">{{ texts.u1.notFound.action }}</CsButton>
        </RouterLink>
      </template>
    </CsEmptyState>
  </div>
</template>
