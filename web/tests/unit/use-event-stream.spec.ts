import { describe, expect, it, vi, type Mock } from 'vitest'
import { useEventStream } from '@/composables/useEventStream'

/**
 * SSE 封装单测（T-P1-15）：帧解析、event_id 去重、Last-Event-ID 重连、
 * 心跳、终态停连、404/410 过期、退避重试。
 * fetch 用可控的 ReadableStream 注入，sleepImpl 注入即时 resolve。
 */

type Frame = string

function sseResponse(frames: Frame[], init?: { status?: number }): Response {
  const status = init?.status ?? 200
  const encoder = new TextEncoder()
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const frame of frames) controller.enqueue(encoder.encode(frame))
      controller.close()
    },
  })
  return new Response(body, { status, headers: { 'Content-Type': 'text/event-stream' } })
}

/**
 * 永不结束（pending）的 SSE 响应：用于「流结束后进入重连」的用例，
 * 避免 ReadableStream close 后 connect() 立即重连造成忙循环。
 */
function pendingSseResponse(): Response {
  const body = new ReadableStream<Uint8Array>({
    start() {
      /* 不 enqueue、不 close */
    },
  })
  return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
}

function eventFrame(event: Record<string, unknown>, id?: number): string {
  const lines: string[] = []
  if (id !== undefined) lines.push(`id: ${id}`)
  lines.push(`event: ${String(event.type ?? 'message')}`)
  lines.push(`data: ${JSON.stringify(event)}`)
  return `${lines.join('\n')}\n\n`
}

const instantSleep = () => Promise.resolve()

type MockFetch = Mock<typeof fetch>

function makeStream(
  fetchImpl: MockFetch,
  extra: Partial<Parameters<typeof useEventStream>[0]> = {},
) {
  return useEventStream<{ type?: string; seq?: number; event_id?: string }>({
    url: '/v1/analyses/an_1/events',
    fetchImpl: fetchImpl as unknown as typeof fetch,
    sleepImpl: instantSleep,
    initialBackoffMs: 1,
    maxBackoffMs: 2,
    ...extra,
  })
}

/** 等待流进入稳定状态（微任务排空）。 */
async function settle() {
  for (let i = 0; i < 20; i += 1) await Promise.resolve()
}

describe('useEventStream', () => {
  it('解析帧：event_id 去重、seq 游标、事件入列', async () => {
    const onEvent = vi.fn()
    const fetchImpl: MockFetch = vi.fn(async () =>
      sseResponse([
        eventFrame({ event_id: 'e1', seq: 1, type: 'analysis.started' }),
        eventFrame({ event_id: 'e2', seq: 2, type: 'analysis.recon_completed' }),
        // 重复投递：同 event_id 应被丢弃
        eventFrame({ event_id: 'e2', seq: 2, type: 'analysis.recon_completed' }),
      ]),
    )

    const stream = makeStream(fetchImpl, { onEvent, maxRetries: 0 })
    await settle()

    expect(stream.status.value).toBe('expired') // maxRetries=0：流结束后首次重连即过期
    expect(stream.events.value).toHaveLength(2)
    expect(stream.lastSeq.value).toBe(2)
    expect(stream.lastEventId.value).toBe('2')
    expect(onEvent).toHaveBeenCalledTimes(2)
    stream.close()
  })

  it('心跳注释行不产生事件，只触发 onHeartbeat', async () => {
    const onHeartbeat = vi.fn()
    const fetchImpl: MockFetch = vi.fn(async () =>
      sseResponse([
        ': heartbeat\n\n',
        eventFrame({ event_id: 'e1', seq: 1, type: 'analysis.started' }),
      ]),
    )

    const stream = makeStream(fetchImpl, { onHeartbeat, maxRetries: 0 })
    await settle()

    expect(onHeartbeat).toHaveBeenCalledTimes(1)
    expect(stream.events.value).toHaveLength(1)
    stream.close()
  })

  it('重连携带 Last-Event-ID（游标续传）', async () => {
    const fetchImpl: MockFetch = vi
      .fn()
      .mockResolvedValueOnce(
        sseResponse([eventFrame({ event_id: 'e1', seq: 7, type: 'analysis.started' })]),
      )
      .mockResolvedValue(pendingSseResponse())

    const stream = makeStream(fetchImpl)
    await settle()

    expect(fetchImpl).toHaveBeenCalledTimes(2)
    const secondCallInit = (fetchImpl.mock.calls[1] as unknown as [string, RequestInit])[1]
    expect(secondCallInit.headers).toMatchObject({ 'Last-Event-ID': '7' })
    expect(stream.lastSeq.value).toBe(7)
    stream.close()
  })

  it('终态事件停连并触发 onSettled(reason=terminal)', async () => {
    const onSettled = vi.fn()
    const fetchImpl: MockFetch = vi.fn(async () =>
      sseResponse([
        eventFrame({ event_id: 'e1', seq: 1, type: 'analysis.started' }),
        eventFrame({ event_id: 'e2', seq: 2, type: 'analysis.ready' }),
      ]),
    )

    const stream = makeStream(fetchImpl, {
      terminalTypes: ['analysis.ready', 'analysis.failed'],
      onSettled,
    })
    await settle()

    expect(stream.status.value).toBe('closed')
    expect(onSettled).toHaveBeenCalledWith({ reason: 'terminal', lastSeq: 2 })
    // 终态后不再重连
    expect(fetchImpl).toHaveBeenCalledTimes(1)
  })

  it('404/410 → expired，由调用方改拉快照', async () => {
    const onSettled = vi.fn()
    const fetchImpl: MockFetch = vi.fn(async () => sseResponse([], { status: 410 }))

    const stream = makeStream(fetchImpl, { onSettled })
    await settle()

    expect(stream.status.value).toBe('expired')
    expect(onSettled).toHaveBeenCalledWith({ reason: 'expired', lastSeq: 0 })
    expect(fetchImpl).toHaveBeenCalledTimes(1)
  })

  it('超过 maxRetries → expired', async () => {
    const fetchImpl: MockFetch = vi.fn(async () => {
      throw new Error('network down')
    })

    const stream = makeStream(fetchImpl, { maxRetries: 2 })
    await settle()

    expect(stream.status.value).toBe('expired')
    // 首次 + 2 次重试
    expect(fetchImpl).toHaveBeenCalledTimes(3)
  })

  it('Bearer token 与 Accept 头', async () => {
    const fetchImpl: MockFetch = vi.fn(async () => pendingSseResponse())

    const stream = makeStream(fetchImpl, { getToken: () => 'tok_123' })
    await settle()

    const init = (fetchImpl.mock.calls[0] as unknown as [string, RequestInit])[1]
    expect(init.headers).toMatchObject({
      Accept: 'text/event-stream',
      Authorization: 'Bearer tok_123',
    })
    stream.close()
  })

  it('close() 后不再重连', async () => {
    const fetchImpl: MockFetch = vi.fn(async () => pendingSseResponse())

    const stream = makeStream(fetchImpl)
    await settle()
    const callsAfterClose = fetchImpl.mock.calls.length
    stream.close()
    await settle()

    expect(fetchImpl.mock.calls.length).toBe(callsAfterClose)
    expect(stream.status.value).toBe('closed')
  })
})
