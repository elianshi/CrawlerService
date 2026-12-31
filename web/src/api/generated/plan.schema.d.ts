/** 由 contracts/crawl-plan.schema.json 生成（scripts/gen-api.mjs）；勿手改。 */
export type UrlPattern = {
    pattern: string,
    reason: string
  }

export type CrawlPlan = {
    plan_schema_version: "1.0",
    plan_id?: string,
    analysis_id?: string,
    version?: number,
    status?: "draft" | "validated" | "approved" | "frozen" | "superseded" | "rejected",
    source?: "draft" | "dry_run_fix" | "human_edit" | "runtime_replan",
    supersedes?: number | null,
    created_by?: string,
    approved_by?: string | null,
    created_at?: string,
    approved_at?: string | null,
    frozen_at?: string | null,
    scope: {
    seeds: Array<string>,
    allowed_hosts: Array<string>,
    include_patterns: Array<UrlPattern>,
    exclude_patterns: Array<UrlPattern>,
    url_templates: Array<{
    template: string,
    archetype_id: string,
    estimated_count: number,
    sample_urls: Array<string>,
    confidence: number
  }>,
    max_depth: number,
    max_pages: number,
    max_bytes: number,
    content_types: Array<"text/html" | "application/xhtml+xml" | "text/plain" | "text/markdown" | "application/json" | "application/xml" | "application/pdf" | "application/vnd.openxmlformats-officedocument.wordprocessingml.document" | "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" | "application/vnd.openxmlformats-officedocument.presentationml.presentation">,
    languages: Array<string>,
    respect_robots: boolean,
    robots_override_reason?: string | null,
    include_attachments: boolean
  },
    strategy: {
    default_fetch: {
    mode: "http" | "headless_browser" | "fingerprint_browser_mcp" | "cli" | "provider",
    provider?: string | null,
    browser_fallback: boolean
  },
    per_host: {
    concurrency: number,
    delay_ms: number,
    max_rps: number
  },
    timeouts: {
    connect_ms: number,
    read_ms: number,
    total_ms: number
  },
    retries: {
    max_attempts: number,
    backoff_base_ms: number,
    max_backoff_ms: number,
    retry_statuses: Array<number>,
    respect_retry_after: boolean
  },
    pagination: {
    enabled: boolean,
    patterns: Array<{
    kind: "query_param" | "path_segment" | "next_link" | "infinite_scroll",
    param?: string | null,
    selector?: string | null,
    max_pages_per_list: number
  }>
  },
    extraction: {
    default_engine: "trafilatura" | "readability" | "crawl4ai" | "llm",
    llm_fallback: {
    enabled: boolean,
    max_page_ratio: number,
    max_cost_ratio: number
  }
  },
    dedup: {
    near_dup_threshold: number,
    simhash_bits: 64 | 128
  },
    change_detection: {
    etag: boolean,
    last_modified: boolean,
    content_hash: boolean,
    sitemap_lastmod: boolean
  }
  },
    page_archetypes: Array<{
    id: string,
    name: string,
    match: {
    url_patterns: Array<string>,
    content_types?: Array<string>
  },
    sample_urls: Array<string>,
    fetch: {
    mode: "http" | "headless_browser" | "fingerprint_browser_mcp" | "cli" | "provider",
    provider?: string | null,
    browser_fallback: boolean,
    render?: {
    wait_for_selector?: string | null,
    wait_ms?: number | null,
    scroll?: boolean | null
  } | null
  },
    extract: {
    engine: "trafilatura" | "readability" | "crawl4ai" | "llm",
    selectors: {
    content?: string | null,
    title?: string | null,
    breadcrumbs?: string | null,
    date?: string | null,
    author?: string | null
  },
    remove_selectors: Array<string>,
    markdown?: {
    keep_tables?: boolean,
    keep_code?: boolean
  } | null
  },
    expected_yield: {
    min_chars: number,
    quality_floor: number
  },
    priority_weight: number,
    confidence: number
  }>,
    knowledge: {
    knowledge_base_id?: string | null,
    kb_connection_id?: string | null,
    document_grouping: "page" | "merged_section" | "attachment",
    chunking: {
    strategy: "structure" | "recursive" | "sentence",
    max_tokens: number,
    overlap_tokens: number,
    parent_child: boolean,
    keep_tables_whole: boolean,
    keep_code_whole: boolean
  },
    contextualization: {
    enabled: boolean,
    mode: "llm" | "template",
    max_prefix_tokens: number
  },
    enrichment: {
    summary: boolean,
    keywords: boolean,
    qa: boolean,
    entities: boolean
  },
    metadata_map?: Record<string, unknown>
  },
    budget: {
    max_pages: number,
    max_bytes: number,
    max_duration_sec: number,
    max_llm_cost_micros: number,
    max_llm_calls: number
  },
    stopping: {
    rules: Array<{
    metric: "empty_content_rate" | "blocked_rate" | "js_shell_rate" | "near_dup_rate" | "injection_quarantine_rate" | "retry_rate" | "queue_growth_rate",
    op: "gt" | "gte" | "lt" | "lte",
    threshold: number,
    min_samples: number,
    action: "stop" | "pause_replan" | "alert_only"
  }>,
    saturation: {
    metric: "novelty",
    window_pages: number,
    threshold: number,
    min_pages: number
  }
  },
    recrawl: {
    enabled: boolean,
    default_interval_hours: number,
    min_interval_hours: number,
    max_interval_hours: number,
    change_signals: Array<"etag" | "last_modified" | "content_hash" | "sitemap_lastmod">,
    max_pages_per_round_ratio: number
  },
    rationale: string,
    confidence: number,
    low_confidence_fields?: Array<string>,
    evidence: Array<{
    id?: string,
    claim: string,
    url?: string | null,
    observed: string,
    method: "robots" | "sitemap" | "llms_txt" | "html" | "http_headers" | "rendered_dom" | "network_log" | "sample_extract" | "human_input",
    captured_at?: string
  }>,
    risks: Array<{
    code: "robots_restricted" | "bot_blocking" | "login_required" | "paywall_suspected" | "copyright_sensitive" | "pii_suspected" | "infinite_pagination" | "locale_mix" | "api_endpoint_fragile" | "terms_restricted" | "other",
    severity: "low" | "medium" | "high",
    description: string,
    mitigation?: string | null
  }>,
    unknowns: Array<{
    question: string,
    suggested_probe?: string | null
  }>
  }
