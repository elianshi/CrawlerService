import { ref, shallowRef, type Ref } from 'vue'

/**
 * SSE 消费封装（T-P1-15；docs/05 §1.4 + contracts/events/analysis.schema.json）。
 * 为什么不用 EventSource：需要携带 `Authorization: Bearer` 头，EventSource 不支持自定义头。
 * 行为：
 * - 解析 `id:` / `event:` / `data:` 帧；`:` 开头为注释（心跳），不计 seq；
 * - 游标：记住最后处理的 seq，重连时发 `Last-Event-ID: <seq>`（并保留 `?since=` 兼容）；
 * - 去重：按 `event_id` 去重（至少一次投递可能重复）；
 * - 重连：指数退避 + 抖动（1s → 30s 上限），重连期间 `status = 'reconnecting'`；
 * - 保留期：服务端提示过期（事件 7 天）或超过 maxRetries 时不再重连，标记 `expired`，由调用方拉资源快照；
 * - 终态：调用方通过 terminalTypes 指定终态事件（如 analysis.ready / analysis.failed），命中后停连并触发 onSettled。
 */

export type EventStreamOptions<T> = {
  url: string
  /** 终态事件 type 列表；命中后停止重连并回调 onSettled。 */
  terminalTypes?: readonly string[]
  /** 心跳注释行（默认 `:` 开头即忽略）。 */
  onHeartbeat?: () => void
  onEvent?: (event: T) => void
  onSettled?: (info: { reason: 'terminal' | 'expired' | 'closed'; lastSeq: number }) => void
  onStatusChange?: (status: EventStreamStatus) => void
  maxRetries?: number
  initialBackoffMs?: number
  maxBackoffMs?: number
  signal?: AbortSignal
  fetchImpl?: typeof fetch
}

export type EventStreamStatus = 'idle' | 'connecting' | 'open' | 'reconnecting' | 'closed' | 'expired'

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

const sleep = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms))

export function useEventStream<T>(options: EventStreamOptions<T>): EventStream<T> {
  const {
    url,
    terminalTypes = [],
    onHeartbeat,
    onEvent,
    onSettled,
    onStatusChange,
    maxRetries = 12,
    initialBackoffMs = 1000,
    maxBackoffMs = 30_000,
    signal,
    fetchImpl = globalThis.fetch,
  } = options

  const status = ref<EventStreamStatus>('idle') as Ref<EventStreamStatus>
  const lastEventId = ref<string | null>(null)
  const lastSeq = ref(0)
  const events = ref([]) as Ref<T[]>
  const error = shallowRef<unknown>(null)

  const seen = new Set<string>()
  let controller: AbortController | null = null
  let stopped = false
  let attempt = 0
  let settled = false

  function setStatus(next: EventStreamStatus) {
    status.value = next
    onStatusChange?.(next)
  }

  function handleFrame(raw: string) {
    // 一帧可能含多行；`:` 开头是注释（心跳）
    let id: string | null = null
    let eventType = 'message'
    const dataLines: string[] = []
    let sawHeartbeat = false

    for (const line of raw.split('\n')) {
      if (line === '') continue
      if (line.startsWith(':')) {
        sawHeartbeat = true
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

    if (sawHeartbeat && dataLines.length === 0 && id === null) {
      onHeartbeat?.()
      return
    }
    if (dataLines.length === 0) return

    let payload: unknown
    try {
      payload = JSON.parse(dataLines.join('\n'))
    } catch {
      return
    }

    const eventId = typeof (payload as { event_id?: unknown }).event_id === 'string'
      ? (payload as { event_id: string }).event_id
      : null
    if (eventId) {
      if (seen.has(eventId)) return // 至少一次投递的重复事件
      seen.add(eventId)
      if (seen.size > 5000) seen.clear() // 长会话防膨胀（保留最近一批即可，重放靠 seq）
    }

    const seq = typeof (payload as { seq?: unknown }).seq === 'number' ? (payload as { seq: number }).seq : null
    if (seq !== null) {
      lastSeq.value = seq
      lastEventId.value = String(seq)
    } else if (id !== null) {
      lastSeq.value = Number.parseInt(id, 10) || lastSeq.value
      lastEventId.value = id
    }

    const event = { ...(payload as object), type: (payload as { type?: string }).type ?? eventType } as T
    events.value.push(event)
    onEvent?.(event)

    const type = (event as { type?: string }).type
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
    if (!body) {
      // 无 body（例如错误响应）：交给调用方按状态处理
      setStatus('closed')
      return
    }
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
          const frame = buffer.slice(0, boundary)
          buffer = buffer.slice(boundary + 2)
          handleFrame(frame)
          boundary = buffer.indexOf('\n\n')
        }
      }
      if (buffer.trim()) handleFrame(buffer)
    } finally {
      reader.releaseLock()
    }
  }

  async function connect() {
    if (stopped) return
    controller = new AbortController()
    const headers: Record<string, string> = { Accept: 'text/event-stream' }
    const token = readToken()
    if (token) headers.Authorization = `Bearer ${token}`
    if (lastEventId.value !== null) headers['Last-Event-ID'] = lastEventId.value

    let response: Response
    try {
      response = await fetchImpl(url, { headers, signal: controller.signal })
    } catch (cause) {
      if (signal?.aborted || stopped) return
      error.value = cause
      await scheduleRetry()
      return
    }

    if (!response.ok) {
      // 410 / 404 之类：保留期外或资源不存在 → 停止重连，交给调用方拉快照
      if (response.status === 404 || response.status === 410) {
        setStatus('expired')
        onSettled?.({ reason: 'expired', lastSeq: lastSeq.value })
        return
      }
      error.value = new Error(`SSE ${response.status}`)
      await scheduleRetry()
      return
    }

    attempt = 0
    setStatus('open')
    try {
      await consume(response)
    } catch (cause) {
      if (signal?.aborted || stopped) return
      error.value = cause
    }
    if (!stopped && !settled) await scheduleRetry()
    else if (!settled) setStatus('closed')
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
    const jitter = backoff * 0.2 * Math.random()
    await sleep(backoff + jitter)
    if (!stopped) await connect()
  }

  let tokenReader: () => string | null = () => null
  function readToken(): string | null {
    return tokenReader()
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
    void connect()
  }

  // 允许外部注入 token 读取（避免循环依赖 store）
  function setTokenReader(reader: () => string | null) {
    tokenReader = reader
  }

  const onExternalAbort = () => close()
  signal?.addEventListener('abort', onExternalAbort)

  void connect()

  return {
    status: status as Ref<EventStreamStatus>,
    lastEventId,
    lastSeq,
    events,
    error,
    close,
    reconnect,
  } as EventStream<T> & { setTokenReader: (reader: () => string | null) => void }
}
