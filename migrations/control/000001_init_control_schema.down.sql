-- 000001 down：按依赖逆序回滚（仅本地回滚用；生产优先 forward-fix）。
DROP TABLE IF EXISTS control.idempotency_keys;
DROP TABLE IF EXISTS control.audit_log;
DROP TABLE IF EXISTS control.outbox_events;
DROP TABLE IF EXISTS control.task_events;
DROP TABLE IF EXISTS control.llm_invocations;
DROP TABLE IF EXISTS control.dry_runs;
DROP TABLE IF EXISTS control.plan_revisions;
DROP TABLE IF EXISTS control.crawl_plans;
DROP TABLE IF EXISTS control.site_profiles;
DROP TABLE IF EXISTS control.analysis_samples;
DROP TABLE IF EXISTS control.analyses;
DROP TABLE IF EXISTS control.api_keys;
DROP TABLE IF EXISTS control.tenants;