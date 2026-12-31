import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { analysisEventsUrl, getAnalysis } from '../api/analyses'
import { toApiError } from '../api/error-types'
import type { AnalysisDetailResponse, AnalysisEvent } from '../api/types'

/** 分析终态事件（命中后停连并对账）。 */
const TERMINAL_EVENTS = ['analysis.ready', 'analysis.failed'] as const

export const useAnalysisStore = defineStore('analyses', () => {
  const detail = ref<AnalysisDetailResponse | null>(null)
  const events = ref<AnalysisEvent[]>([])
  const loading = ref(false)
  const error = ref<unknown>(null)
  const lastSeq = ref(0)

  const isReady = computed(() => detail.value?.status === 'ready')
  const isFailed = computed(
    () => detail.value?.status === 'failed' || detail.value?.status === 'cancelled',
  )
  const latestPlan = computed(() => detail.value?.latest_plan ?? null)

  async function load(
    analysisId: string,
    signal?: AbortSignal,
  ): Promise<AnalysisDetailResponse | null> {
    loading.value = true
    error.value = null
    try {
      detail.value = await getAnalysis(analysisId, signal)
      lastSeq.value = lastSeqOf(detail.value)
      return detail.value
    } catch (cause) {
      error.value = toApiError(cause)
      return null
    } finally {
      loading.value = false
    }
  }

  function pushEvent(event: AnalysisEvent) {
    // 去重（至少一次投递）+ 保序（按 seq）
    if (events.value.some((item) => item.event_id === event.event_id)) return
    events.value.push(event)
    events.value.sort((a, b) => a.seq - b.seq)
    if (events.value.length > 500) events.value.splice(0, events.value.length - 500)
    lastSeq.value = Math.max(lastSeq.value, event.seq)
  }

  function reset() {
    detail.value = null
    events.value = []
    error.value = null
    lastSeq.value = 0
  }

  function lastSeqOf(_detail: AnalysisDetailResponse | null): number {
    // 快照不带 seq；SSE 从 0 开始重放由服务端按 Last-Event-ID 处理
    return 0
  }

  return {
    detail,
    events,
    loading,
    error,
    lastSeq,
    isReady,
    isFailed,
    latestPlan,
    load,
    pushEvent,
    reset,
    eventsUrl: analysisEventsUrl,
    TERMINAL_EVENTS,
  }
})
