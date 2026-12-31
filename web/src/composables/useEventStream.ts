import { ref, type Ref } from 'vue'

/**
 * SSE 消费封装（T-P1-15；docs/05 §1.4 + contracts/events/analysis.schema.json）。
 *
 * 为什么不用 EventSource：需要携带 `Authorization: Bearer` 头，EventSource 不支持自定义头。
 *
 * 行为：
 * - 解析 `id:` / `event:` / `data:` 帧；`:` 开头为注释行（心跳，15s 一次，不计 seq）。
 * - 游标：记住最后处理的 seq，重连发 `Last-Event-ID: <seq>`。
 * - 去重：按 `event_id` 去重（至少一次投递可能重复）。
 * - 重连：指数退避 + 抖动（默认 1s → 30s 上限），期间 status='reconnecting'。
 * - 保留期/上限：404、410 或超过 maxRetries → status='expired'，由调用方改拉资源快照。
 * - 终态：terminalTypes 命中后停连并触发 onSettled（reason='terminal'）。
 */

export type EventStreamStatus =
  'idle' | 'connecting' | 'open' | 'reconnecting' | 'closed' | 'expired'

export type EventStreamOptions<T> = {
  url: string | (() => string)
  /** Bearer token 读取（每次连接时读，避免 store 循环依赖）。 */
  getToken?: () => string | null
  /** 终态事件 type；命中后停止重连并回调 onSettled。 */
  terminalTypes?: readonly string[]
  onHeartbeat?: () => void
  onEvent?: (event: T) => void
  onSettled?: (info: { reason: 'terminal' | 'expired' | 'closed'; lastSeq: number }) => void
  onStatusChange?: (status: EventStreamStatus) => void
  maxRetries?: number
  initialBackoffMs?: number
  maxBackoffMs?: number
  /** 事件缓冲上限（超出丢弃最旧，仅影响可回看历史；重放以 seq 为准）。 */
  maxEvents?: number
  signal?: AbortSignal
  fetchImpl?: typeof fetch
  sleepImpl?: (ms: number) => Promise<void>
}

export type EventStream<T> = {
  status: Ref<EventStreamStatus>
  lastEventId: Ref<string | null>
  lastSeq: Ref<number>
  events: Ref<T[]>
  error: Ref<unknown>
  /** 手动断开（组件卸载时调用）。 */
  close: () => void
  /** 手动重连（例如从过期恢复）。 */
  reconnect: () => void
}

const defaultSleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms))

export function useEventStream<T>(options: EventStreamOptions<T>): EventStream<T> {
  const {
    url,
    getToken,
    terminalTypes = [],
    onHeartbeat,
    onEvent,
    onSettled,
    onStatusChange,
    maxRetries = 12,
    initialBackoffMs = 1000,
    maxBackoffMs = 30_000,
    maxEvents = 500,
    signal,
    fetchImpl = globalThis.fetch.bind(globalThis),
    sleepImpl = defaultSleep,
  } = options

  const status = ref<EventStreamStatus>('idle')
  const lastEventId = ref<string | null>(null)
  const lastSeq = ref(0)
  const events = ref<T[]>([]) as Ref<T[]>
  const error = ref<unknown>(null)

  const seen = new Set<string>()
  let controller: AbortController | null = null
  let stopped = false
  let settled = false
  let attempt = 0

  function setStatus(next: EventStreamStatus) {
    status.value = next
    onStatusChange?.(next)
  }

  function handleFrame(raw: string) {
    let id: string | null = null
    let eventType: string | null = null
    const dataLines: string[] = []
    let commentOnly = false

    for (const line of raw.split('\n')) {
      if (line === '') continue
      if (line.startsWith(':')) {
        commentOnly = true
        continue
      }
      const colon = line.indexOf(':')
      const field = colon === -1 ? line : line.slice(0, colon)
      let value = colon === -1 ? '' : line.slice(colon + 1)
      if (value.startsWith(' ')) value = value.slice(1)
      if (field === 'id') id = value
      else if (field === 'event') eventType = value
      else if (field === 'data') dataLines.push(value)
    }

    if (dataLines.length === 0) {
      if (commentOnly) onHeartbeat?.()
      return
    }

    let payload: unknown
    try {
      payload = JSON.parse(dataLines.join('\n'))
    } catch {
      return
    }
    const record = (payload ?? {}) as Record<string, unknown>

    const eventId = typeof record.event_id === 'string' ? record.event_id : null
    if (eventId) {
      if (seen.has(eventId)) return // 重复投递
      seen.add(eventId)
    }

    if (typeof record.seq === 'number') {
      lastSeq.value = record.seq
      lastEventId.value = String(record.seq)
    } else if (id !== null && id !== '') {
      const parsed = Number.parseInt(id, 10)
      if (!Number.isNaN(parsed)) {
        lastSeq.value = parsed
        lastEventId.value = id
      }
    }

    const type = typeof record.type === 'string' ? record.type : eventType
    const event = { ...record, type } as T
    events.value.push(event)
    if (events.value.length > maxEvents) events.value.splice(0, events.value.length - maxEvents)
    onEvent?.(event)

    if (type && terminalTypes.includes(type) && !settled) {
      settled = true
      stopped = true
      setStatus('closed')
      onSettled?.({ reason: 'terminal', lastSeq: lastSeq.value })
      controller?.abort()
    }
  }

  async function consume(response: Response) {
    const body = response.body
    if (!body) return
    const reader = body.getReader()
    const decoder = new TextDecoder()
    let buffer = ''
    try {
      for (;;) {
        const { done, value } = await reader.read()
        if (done) break
        buffer += decoder.decode(value, { stream: true })
        let boundary = buffer.indexOf('\n\n')
        while (boundary !== -1) {
          handleFrame(buffer.slice(0, boundary))
          buffer = buffer.slice(boundary + 2)
          boundary = buffer.indexOf('\n\n')
        }
      }
      if (buffer.trim()) handleFrame(buffer)
    } finally {
      reader.releaseLock()
    }
  }

  async function scheduleRetry() {
    attempt += 1
    if (attempt > maxRetries) {
      setStatus('expired')
      onSettled?.({ reason: 'expired', lastSeq: lastSeq.value })
      return
    }
    setStatus('reconnecting')
    const backoff = Math.min(initialBackoffMs * 2 ** (attempt - 1), maxBackoffMs)
    await sleepImpl(backoff)
    if (!stopped) await connect()
  }

  async function connect() {
    if (stopped) return
    controller = new AbortController()
    const headers: Record<string, string> = { Accept: 'text/event-stream' }
    const token = getToken?.()
    if (token) headers.Authorization = `Bearer ${token}`
    if (lastEventId.value !== null) headers['Last-Event-ID'] = lastEventId.value

    let response: Response
    try {
      response = await fetchImpl(typeof url === 'function' ? url() : url, {
        headers,
        signal: controller.signal,
      })
    } catch (cause) {
      if (stopped || signal?.aborted) return
      error.value = cause
      await scheduleRetry()
      return
    }

    if (!response.ok) {
      if (response.status === 404 || response.status === 410) {
        setStatus('expired')
        onSettled?.({ reason: 'expired', lastSeq: lastSeq.value })
        return
      }
      error.value = new Error(`SSE ${response.status}`)
      setStatus('reconnecting')
      await scheduleRetry()
      return
    }

    attempt = 0
    setStatus('open')
    try {
      await consume(response)
    } catch (cause) {
      if (stopped || signal?.aborted) return
      error.value = cause
    }
    if (stopped || settled) {
      if (!settled) setStatus('closed')
      return
    }
    await scheduleRetry()
  }

  function close() {
    stopped = true
    controller?.abort()
    if (status.value !== 'expired') setStatus('closed')
  }

  function reconnect() {
    stopped = false
    settled = false
    attempt = 0
    seen.clear()
    void connect()
  }

  const onExternalAbort = () => close()
  signal?.addEventListener('abort', onExternalAbort)

  void connect()

  return { status, lastEventId, lastSeq, events, error, close, reconnect }
}
