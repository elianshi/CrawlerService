-- 000001 control schema 初始表（T-P1-05；ADR-015、契约文档 §4、docs/02）。
-- 约定：全部租户表带 tenant_id；时间 timestamptz；ID 带前缀 ULID（text）；
-- 金额整数 micros（禁浮点）；版本行只增不改（仅状态列可变）。
-- 表名写全 control.<table>（schema 由 00-bootstrap.sh 预建，属 crawler_admin）。

-- ── tenants：P1 最小（dev 种子租户由 BOOTSTRAP_TENANT_ID 注入）──
CREATE TABLE control.tenants (
  id          text PRIMARY KEY,
  name        text NOT NULL DEFAULT '',
  status      text NOT NULL DEFAULT 'active',
  created_at  timestamptz NOT NULL DEFAULT now()
);

-- ── api_keys：Bearer API Key（sha256 + scopes + status）──
CREATE TABLE control.api_keys (
  id          text PRIMARY KEY,
  tenant_id   text NOT NULL REFERENCES control.tenants(id),
  key_hash    text NOT NULL,
  scopes      text[] NOT NULL DEFAULT '{}',
  status      text NOT NULL DEFAULT 'active',
  revoked_at  timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (key_hash)
);
CREATE INDEX idx_api_keys_tenant ON control.api_keys (tenant_id);

-- ── analyses：站点分析（US-1）──
CREATE TABLE control.analyses (
  id               text PRIMARY KEY,
  tenant_id        text NOT NULL REFERENCES control.tenants(id),
  input_url        text NOT NULL,
  normalized_url   text NOT NULL,
  intent           text,
  options          jsonb NOT NULL DEFAULT '{}',
  status           text NOT NULL DEFAULT 'queued',
  error            jsonb,
  idempotency_key  text,
  trace_id         text,
  created_at       timestamptz NOT NULL DEFAULT now(),
  started_at       timestamptz,
  finished_at      timestamptz
);
CREATE INDEX idx_analyses_tenant_created ON control.analyses (tenant_id, created_at DESC);
CREATE UNIQUE INDEX idx_analyses_idempotency ON control.analyses (tenant_id, idempotency_key)
  WHERE idempotency_key IS NOT NULL;

-- ── analysis_samples：分析/干跑抽样（docs/02 补录表）──
CREATE TABLE control.analysis_samples (
  id               text PRIMARY KEY,
  analysis_id      text NOT NULL REFERENCES control.analyses(id) ON DELETE CASCADE,
  url              text NOT NULL,
  normalized_url   text NOT NULL,
  template         text,
  purpose          text NOT NULL DEFAULT 'analysis',
  fetch_mode       text,
  outcome          text,
  http_status      integer,
  content_hash     text,
  raw_key          text,
  markdown_key     text,
  robots_decision  jsonb,
  metrics          jsonb,
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_analysis_samples_analysis ON control.analysis_samples (analysis_id);

-- ── site_profiles：站点画像（LLM site_profile 产物）──
CREATE TABLE control.site_profiles (
  id                  text PRIMARY KEY,
  analysis_id         text NOT NULL REFERENCES control.analyses(id) ON DELETE CASCADE,
  profile             jsonb NOT NULL,
  profile_version     text NOT NULL DEFAULT '1.0',
  llm_invocation_id   text,
  created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_site_profiles_analysis ON control.site_profiles (analysis_id);

-- ── crawl_plans：采集计划（版本化；UNIQUE(analysis_id, version)）──
CREATE TABLE control.crawl_plans (
  id              text PRIMARY KEY,
  analysis_id     text NOT NULL REFERENCES control.analyses(id) ON DELETE CASCADE,
  tenant_id       text NOT NULL REFERENCES control.tenants(id),
  version         integer NOT NULL,
  status          text NOT NULL DEFAULT 'draft',
  source          text NOT NULL DEFAULT 'draft',
  supersedes      integer,
  plan_json       jsonb NOT NULL,
  editable_fields jsonb NOT NULL DEFAULT '[]',
  created_by      text NOT NULL DEFAULT 'system',
  approved_by     text,
  approved_at     timestamptz,
  frozen_at       timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (analysis_id, version)
);
CREATE INDEX idx_crawl_plans_tenant ON control.crawl_plans (tenant_id, analysis_id);

-- ── plan_revisions：修订记录（diff：原值/新值/原因）──
CREATE TABLE control.plan_revisions (
  id                text PRIMARY KEY,
  plan_id           text NOT NULL REFERENCES control.crawl_plans(id) ON DELETE CASCADE,
  tenant_id         text NOT NULL REFERENCES control.tenants(id),
  version           integer NOT NULL,
  source            text NOT NULL,
  note              text,
  round             integer,
  changes           jsonb NOT NULL DEFAULT '[]',
  llm_invocation_id text,
  created_at        timestamptz NOT NULL DEFAULT now(),
  UNIQUE (plan_id, version)
);
CREATE INDEX idx_plan_revisions_plan ON control.plan_revisions (plan_id, version DESC);

-- ── dry_runs：干跑（校验 + 估算 + 抽样产出评估）──
CREATE TABLE control.dry_runs (
  id                           text PRIMARY KEY,
  plan_id                      text NOT NULL REFERENCES control.crawl_plans(id) ON DELETE CASCADE,
  tenant_id                    text NOT NULL REFERENCES control.tenants(id),
  plan_version                 integer NOT NULL,
  status                       text NOT NULL DEFAULT 'running',
  checks                       jsonb NOT NULL DEFAULT '[]',
  estimated_pages              integer,
  estimated_duration_sec       integer,
  estimated_llm_cost_micros    bigint,
  sample_yield                 jsonb,
  repair_rounds                jsonb,
  created_at                   timestamptz NOT NULL DEFAULT now(),
  finished_at                  timestamptz
);
CREATE INDEX idx_dry_runs_plan ON control.dry_runs (plan_id, plan_version);

-- ── llm_invocations：LLM 调用计量（成本整数 micros）──
CREATE TABLE control.llm_invocations (
  id               text PRIMARY KEY,
  tenant_id        text NOT NULL REFERENCES control.tenants(id),
  analysis_id      text,
  task_kind        text NOT NULL,
  prompt_id        text NOT NULL,
  prompt_version   text NOT NULL,
  prompt_sha256    text NOT NULL,
  model            text NOT NULL,
  model_tier       text NOT NULL,
  attempt_no       integer NOT NULL DEFAULT 1,
  input_tokens     integer NOT NULL DEFAULT 0,
  output_tokens    integer NOT NULL DEFAULT 0,
  cost_micros      bigint NOT NULL DEFAULT 0,
  latency_ms       integer NOT NULL DEFAULT 0,
  status           text NOT NULL,
  error_code       text,
  response_key     text,
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_llm_invocations_tenant ON control.llm_invocations (tenant_id, created_at DESC);
CREATE INDEX idx_llm_invocations_analysis ON control.llm_invocations (analysis_id);

-- ── task_events：事件账本（SSE 重放源；seq 在 subject 内单调）──
CREATE TABLE control.task_events (
  event_id      text PRIMARY KEY,
  tenant_id     text NOT NULL REFERENCES control.tenants(id),
  subject_kind  text NOT NULL,
  subject_id    text NOT NULL,
  seq           bigint NOT NULL,
  type          text NOT NULL,
  occurred_at   timestamptz NOT NULL DEFAULT now(),
  data          jsonb NOT NULL DEFAULT '{}',
  trace_id      text,
  UNIQUE (subject_kind, subject_id, seq)
);
CREATE INDEX idx_task_events_subject ON control.task_events (subject_kind, subject_id, seq);

-- ── outbox_events：Outbox（P1 仅建表+写入；消费 P2/P3）──
CREATE TABLE control.outbox_events (
  id            text PRIMARY KEY,
  event_id      text NOT NULL,
  topic         text NOT NULL,
  payload       jsonb NOT NULL DEFAULT '{}',
  created_at    timestamptz NOT NULL DEFAULT now(),
  published_at  timestamptz
);
CREATE INDEX idx_outbox_events_unpublished ON control.outbox_events (created_at)
  WHERE published_at IS NULL;

-- ── audit_log：审计（只追加）──
CREATE TABLE control.audit_log (
  id            text PRIMARY KEY,
  tenant_id     text NOT NULL REFERENCES control.tenants(id),
  actor         text NOT NULL,
  action        text NOT NULL,
  subject_kind  text NOT NULL,
  subject_id    text NOT NULL,
  details       jsonb NOT NULL DEFAULT '{}',
  request_id    text,
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_audit_log_tenant ON control.audit_log (tenant_id, created_at DESC);

-- ── idempotency_keys：幂等键（24h；PK(tenant_id, key, scope)）──
CREATE TABLE control.idempotency_keys (
  tenant_id      text NOT NULL REFERENCES control.tenants(id),
  key            text NOT NULL,
  scope          text NOT NULL,
  response_code  integer NOT NULL,
  response_body  jsonb NOT NULL,
  expires_at     timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, key, scope)
);
CREATE INDEX idx_idempotency_keys_expires ON control.idempotency_keys (expires_at);