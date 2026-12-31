/** 统一错误对象：组件只读 code / allowedFields / requestId。 */
export class ApiError extends Error {
  readonly code: string
  readonly details: unknown[]
  readonly requestId: string | null
  readonly status: number
  readonly allowedFields: string[] | undefined
  readonly replayed: boolean
  override readonly cause?: unknown

  constructor(init: {
    code: string
    message: string
    details: unknown[]
    requestId: string | null
    status: number
    allowedFields?: string[]
    replayed?: boolean
    cause?: unknown
  }) {
    super(init.message)
    this.name = 'ApiError'
    this.code = init.code
    this.details = init.details
    this.requestId = init.requestId
    this.status = init.status
    this.allowedFields = init.allowedFields
    this.replayed = init.replayed ?? false
    this.cause = init.cause
  }
}

export function isApiError(value: unknown): value is ApiError {
  return value instanceof ApiError
}

/** 把任意抛出物规整成 ApiError（store / composable 用）。 */
export function toApiError(value: unknown): ApiError {
  if (isApiError(value)) return value
  return new ApiError({
    code: 'internal_error',
    message: value instanceof Error ? value.message : String(value),
    details: [],
    requestId: null,
    status: 0,
    cause: value,
  })
}
