import { ApiError } from './error-types'

/**
 * 统一 fetch 封装（docs/05 §1）。
 * - Base：`/v1`（dev 由 Vite 代理到 control-api；生产由 nginx 反代）。`VITE_API_BASE_URL` 可覆盖为绝对地址。
 * - 认证：`Authorization: Bearer <token>`；token 来自 session store（sessionStorage），不入 URL / 日志。
 * - 幂等：创建类 POST 传 `Idempotency-Key`，响应头 `Idempotent-Replay: true` 通过 `replayed` 透出。
 * - 错误：响应体 `{error:{code,message,details,request_id}}` 统一解析为 ApiError；只按 code 分支。
 */

export type ApiBase = { baseUrl: string; token: string | null }

/** 默认 base 取 VITE_API_BASE_URL（如跨域时后端绝对地址）；未设置则 `/v1`（dev 由 Vite 代理）。 */
let runtimeBase = import.meta.env.VITE_API_BASE_URL || '/v1'
let runtimeToken: string | null = null

export function configureApi(config: { baseUrl?: string; token?: string | null }): void {
  if (config.baseUrl !== undefined) runtimeBase = config.baseUrl
  if ('token' in config) runtimeToken = config.token ?? null
}

export function apiUrl(path: string): string {
  return path.startsWith('http') ? path : `${runtimeBase.replace(/\/$/, '')}${path}`
}

export type RequestOptions = {
  method?: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE'
  body?: unknown
  query?: Record<string, string | number | boolean | undefined | null>
  idempotencyKey?: string
  signal?: AbortSignal
}

export type ApiResult<T> = { data: T; replayed: boolean }

function buildQuery(query: RequestOptions['query']): string {
  if (!query) return ''
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(query)) {
    if (value === undefined || value === null || value === '') continue
    params.set(key, String(value))
  }
  const qs = params.toString()
  return qs ? `?${qs}` : ''
}

async function parseError(response: Response): Promise<ApiError> {
  let payload: unknown = null
  try {
    payload = await response.json()
  } catch {
    payload = null
  }
  const envelope = (payload as { error?: Record<string, unknown> } | null)?.error ?? {}
  const code = typeof envelope.code === 'string' ? envelope.code : `http_${response.status}`
  return new ApiError({
    code,
    message: typeof envelope.message === 'string' ? envelope.message : response.statusText,
    details: (envelope.details as ApiError['details']) ?? [],
    requestId: typeof envelope.request_id === 'string' ? envelope.request_id : null,
    status: response.status,
    allowedFields: Array.isArray(envelope.allowed_fields)
      ? (envelope.allowed_fields as string[])
      : undefined,
    replayed: response.headers.get('idempotent-replay') === 'true',
  })
}

export async function apiFetch<T>(
  path: string,
  options: RequestOptions = {},
): Promise<ApiResult<T>> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (options.body !== undefined) headers['Content-Type'] = 'application/json'
  if (runtimeToken) headers.Authorization = `Bearer ${runtimeToken}`
  if (options.idempotencyKey) headers['Idempotency-Key'] = options.idempotencyKey

  let response: Response
  try {
    response = await fetch(apiUrl(`${path}${buildQuery(options.query)}`), {
      method: options.method ?? 'GET',
      headers,
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
      signal: options.signal,
    })
  } catch (cause) {
    throw new ApiError({
      code: 'network_error',
      message: '无法连接到服务端',
      details: [],
      requestId: null,
      status: 0,
      cause,
    })
  }

  const replayed = response.headers.get('idempotent-replay') === 'true'

  if (!response.ok) {
    const error = await parseError(response)
    // parseError 已按响应头置 replayed；此处仅兜底（ApiError.replayed 为 readonly）
    if (!error.replayed && replayed) {
      throw Object.assign(
        new ApiError({
          code: error.code,
          message: error.message,
          details: error.details,
          requestId: error.requestId,
          status: error.status,
          allowedFields: error.allowedFields,
          replayed: true,
          cause: error,
        }),
        { name: 'ApiError' },
      )
    }
    throw error
  }

  if (response.status === 204) return { data: undefined as T, replayed }
  const text = await response.text()
  if (!text) return { data: undefined as T, replayed }
  return { data: JSON.parse(text) as T, replayed }
}

export function apiGet<T>(
  path: string,
  query?: RequestOptions['query'],
  signal?: AbortSignal,
): Promise<T> {
  return apiFetch<T>(path, { query, signal }).then((r) => r.data)
}

export function apiPost<T>(
  path: string,
  body?: unknown,
  options: { idempotencyKey?: string; signal?: AbortSignal } = {},
): Promise<T> {
  return apiFetch<T>(path, {
    method: 'POST',
    body,
    idempotencyKey: options.idempotencyKey,
    signal: options.signal,
  }).then((r) => r.data)
}

export function apiPatch<T>(path: string, body: unknown, signal?: AbortSignal): Promise<T> {
  return apiFetch<T>(path, { method: 'PATCH', body, signal }).then((r) => r.data)
}
