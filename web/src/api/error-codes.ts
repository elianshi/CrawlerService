/**
 * 错误码 → 中文文案映射（docs/05 §1.2 typed error）。
 * 约定：组件与 store 只按 `code` 分支，不比较 message；details 用于补充明细。
 */

export const ERROR_CODE_LABELS: Readonly<Record<string, string>> = {
  // 通用
  invalid_request: '请求参数不合法',
  unauthorized: '未授权，请检查访问令牌',
  forbidden: '没有权限执行该操作',
  not_found: '资源不存在',
  conflict: '状态冲突，请刷新后重试',
  rate_limited: '请求过于频繁，请稍后再试',
  internal_error: '服务内部错误，请稍后重试',
  // 分析
  analysis_in_progress: '分析仍在进行中',
  url_rejected_by_guard: 'URL 被安全守卫拒绝',
  robots_disallowed: 'robots.txt 不允许抓取该地址',
  site_unreachable: '目标站点不可达',
  analysis_budget_exceeded: '分析预算已超出上限',
  plan_validation_failed: '计划未通过校验',
  plan_not_editable: '该字段不可编辑',
  plan_not_approved: '计划尚未批准',
  // 任务
  task_not_started: '任务尚未开始',
  task_terminal: '任务已结束，不能再操作',
  task_paused: '任务已暂停',
  replan_limit_reached: '重规划次数已达上限',
  // 知识库
  kb_connection_invalid: '知识库连接配置不合法',
  kb_auth_failed: '知识库认证失败',
  kb_unsupported_capability: '知识库不支持该能力',
  kb_sync_failed: '知识库同步失败',
  secret_not_found: '凭据不存在',
  // 安全
  url_blocked_private_address: 'URL 指向内网或环回地址，已被拒绝',
  url_blocked_redirect: '重定向目标被守卫拒绝',
  injection_quarantined: '页面内容含疑似注入指令，已隔离',
  respect_robots_override_forbidden: '未授权覆盖 robots 设置',
}

/** 未收录的错误码退回通用文案，并把原 code 交给界面展示（便于排查）。 */
export function errorCodeLabel(code: string): string {
  return ERROR_CODE_LABELS[code] ?? `未知错误（${code}）`
}

/** 是否为可重试错误（网络/限流/内部错误）。 */
export function isRetryableErrorCode(code: string): boolean {
  return code === 'rate_limited' || code === 'internal_error' || code === 'site_unreachable'
}
