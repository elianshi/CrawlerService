<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { useAnalysisStore } from '../../stores/analyses'
import { useEventStream } from '../../composables/useEventStream'
import { useSessionStore } from '../../stores/session'
import { texts } from '../../i18n/texts'
import CsBadge from '../base/CsBadge.vue'
import type { AnalysisEvent } from '../../api/types'

/**
 * 分析进度台账（u1-submit.md §4.1；US-1 AC1/AC5）。
 * 5 个阶段 ↔ SSE 事件映射；事件缺摘要字段就不显示数字（不编造）。
 * SSE：Last-Event-ID 重连、event_id 去重、心跳不计 seq、断线显示 chip、终态后对账。
 */

const props = defineProps<{ analysisId: string; initialStatus?: string }>()
const emit = defineEmits<{
  ready: [payload: { planId: string; version: number }]
  failed: [payload: { code: string; message?: string }]
}>()

const store = useAnalysisStore()
const session = useSessionStore()

const PHASES = [
  { start: 'analysis.started', done: 'analysis.recon_completed' },
  { start: 'analysis.recon_completed', done: 'analysis.sampling_completed' },
  { start: 'analysis.sampling_completed', done: 'analysis.profile_completed' },
  { start: 'analysis.profile_completed', done: 'analysis.plan_drafted' },
  { start: 'analysis.plan_drafted', done: 'analysis.dry_run_completed' },
] as const

const elapsed = ref(0)
let timer: ReturnType<typeof setInterval> | null = null
let startedAt: number | null = null

const stream = useEventStream<AnalysisEvent>({
  url: store.eventsUrl(props.analysisId),
  getToken: () => session.token,
  terminalTypes: [...store.TERMINAL_EVENTS],
  onEvent: (event) => {
    store.pushEvent(event)
    if (event.type === 'analysis.started' && startedAt === null) startedAt = Date.now()
    if (event.type === 'analysis.ready') {
      const data = event.data as { plan_id?: string; version?: number }
      emit('ready', { planId: data.plan_id ?? '', version: data.version ?? 0 })
    }
    if (event.type === 'analysis.failed') {
      const data = event.data as { error?: { code?: string; message?: string } }
      emit('failed', { code: data.error?.code ?? 'internal_error', message: data.error?.message })
    }
  },
  onSettled: () => {
    // 终态/过期后以资源快照为准对账
    void store.load(props.analysisId)
  },
})

function startTimer() {
  if (timer) return
  startedAt ??= Date.now()
  timer = setInterval(() => {
    elapsed.value = Math.floor((Date.now() - (startedAt ?? Date.now())) / 1000)
  }, 1000)
}

onUnmounted(() => {
  stream.close()
  if (timer) clearInterval(timer)
})

const host = computed(() => {
  const url = store.detail?.input?.url
  if (!url) return ''
  try {
    return new URL(url).host
  } catch {
    return url
  }
})

const statusWord = computed(() => {
  const status = store.detail?.status ?? props.initialStatus ?? 'queued'
  if (status === 'queued') return texts.u1.progress.titleQueued
  if (host.value) return texts.u1.progress.titleAnalyzing(host.value)
  return texts.u1.progress.titleAnalyzing('…')
})

const elapsedText = computed(() => {
  const mm = String(Math.floor(elapsed.value / 60)).padStart(2, '0')
  const ss = String(elapsed.value % 60).padStart(2, '0')
  return texts.u1.progress.elapsed(`${mm}:${ss}`)
})

const connectionLabel = computed(() => {
  switch (stream.status.value) {
    case 'open':
      return texts.u1.progress.connectionOk
    case 'reconnecting':
      return texts.u1.progress.reconnecting
    case 'expired':
      return texts.u1.progress.reconciled
    default:
      return texts.u1.progress.connectionOk
  }
})

type PhaseState = 'pending' | 'active' | 'done' | 'failed'

function phaseState(index: number): PhaseState {
  const phase = PHASES[index]
  if (!phase) return 'pending'
  if (store.isFailed) {
    const failedIndex = store.events.findIndex((event) => event.type === 'analysis.failed')
    if (failedIndex >= 0) {
      // 失败发生在哪一阶段之后，该阶段即失败
      const lastDone = store.events
        .slice(0, failedIndex)
        .filter((event) => PHASES.some((p) => p.done === event.type))
        .map((event) => PHASES.findIndex((p) => p.done === event.type))
      const maxDone = lastDone.length ? Math.max(...lastDone) : -1
      if (index === maxDone + 1) return 'failed'
    }
  }
  if (store.events.some((event) => event.type === phase.done)) return 'done'
  if (store.events.some((event) => event.type === phase.start)) return 'active'
  return 'pending'
}

const phaseStates = computed(() => PHASES.map((_, index) => phaseState(index)))

function phaseSummary(index: number): string {
  const phase = PHASES[index]
  if (!phase) return ''
  const event = [...store.events].reverse().find((item) => item.type === phase.done)
  if (!event) return ''
  const data = event.data as Record<string, unknown>
  const parts: string[] = []
  if (typeof data.sitemap_urls_count === 'number')
    parts.push(`sitemap ${data.sitemap_urls_count} 条`)
  if (typeof data.url_templates_count === 'number') parts.push(`${data.url_templates_count} 个模板`)
  if (typeof data.samples_count === 'number') parts.push(`抽样 ${data.samples_count} 页`)
  if (typeof data.site_type === 'string') parts.push(`站点类型 ${data.site_type}`)
  if (typeof data.checks_passed === 'number' && typeof data.checks_failed === 'number')
    parts.push(`检查 ${data.checks_passed} 通过 / ${data.checks_failed} 未通过`)
  return parts.join(' · ')
}

const repairRows = computed(() =>
  store.events
    .filter((event) => event.type === 'analysis.plan_repaired')
    .map((event) => {
      const data = event.data as { round?: number; trigger_checks?: string[] }
      return {
        round: data.round ?? 1,
        summary: data.trigger_checks?.length
          ? texts.u1.progress.repairRow(data.round ?? 1, data.trigger_checks.join('、'))
          : texts.u1.progress.repairFallback,
      }
    }),
)

const stateLabel: Record<PhaseState, string> = {
  pending: texts.u1.progress.statePending,
  active: texts.u1.progress.stateActive,
  done: texts.u1.progress.stateDone,
  failed: texts.u1.progress.stateFailed,
}

const stateGlyph: Record<PhaseState, string> = { pending: '○', active: '●', done: '✓', failed: '✕' }
const stateClass: Record<PhaseState, string> = {
  pending: 'text-[var(--ink-faint)]',
  active: 'text-[var(--brand)]',
  done: 'text-[var(--success)]',
  failed: 'text-[var(--danger)]',
}

startTimer()
</script>

<template>
  <section class="flex flex-col gap-[var(--space-4)]" data-testid="u1-progress">
    <div class="flex flex-wrap items-baseline justify-between gap-3">
      <div>
        <p
          class="text-[length:var(--text-xl)] leading-[var(--leading-xl)] font-semibold"
          aria-live="polite"
        >
          {{ statusWord }}
        </p>
        <p
          class="mt-1 font-mono text-[length:var(--text-sm)] text-[var(--ink-muted)]"
          aria-hidden="true"
        >
          {{ elapsedText }}
        </p>
      </div>
      <CsBadge
        :tone="stream.status.value === 'reconnecting' ? 'warning' : 'success'"
        data-testid="u1-reconnecting"
      >
        {{ connectionLabel }}
      </CsBadge>
    </div>

    <ol class="flex flex-col divide-y divide-[var(--border)] border-y border-[var(--border)]">
      <li
        v-for="(phase, index) in PHASES"
        :key="phase.done"
        :data-testid="`u1-phase-${index}`"
        class="flex flex-col gap-1 py-3"
      >
        <div class="flex items-baseline gap-3">
          <span class="font-mono text-[length:var(--text-xs)] text-[var(--ink-faint)]">
            {{ String(index + 1).padStart(2, '0') }}
          </span>
          <span class="text-[length:var(--text-base)] font-semibold">{{
            texts.u1.progress.phases[index]
          }}</span>
          <span
            :data-testid="`u1-phase-${index}-state`"
            :class="['text-[length:var(--text-sm)]', stateClass[phaseStates[index]!]]"
          >
            {{ stateGlyph[phaseStates[index]!] }} {{ stateLabel[phaseStates[index]!] }}
          </span>
        </div>
        <p class="pl-8 text-[length:var(--text-sm)] text-[var(--ink-faint)]">
          {{ texts.u1.progress.phaseDesc[index] }}
        </p>
        <p
          v-if="phaseSummary(index)"
          class="pl-8 font-mono text-[length:var(--text-xs)] text-[var(--ink-muted)]"
        >
          {{ phaseSummary(index) }}
        </p>
        <p
          v-for="repair in repairRows"
          :key="`${index}-${repair.round}`"
          class="pl-8 text-[length:var(--text-sm)] text-[var(--warning)]"
          data-testid="u1-repair-row"
        >
          {{ repair.summary }}
        </p>
      </li>
    </ol>
  </section>
</template>
