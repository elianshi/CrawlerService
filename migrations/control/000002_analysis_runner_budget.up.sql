-- 000002 分析编排器队列与预算（T-P1-13；docs/01 预算节、docs/03 §3.1/3.2）。
-- 约定：版本行只增不改（仅状态/租约列可变）；时间 timestamptz；金额整数 micros。
--
-- analyses 增列（DB 队列认领 + 预算/用量 + 停止原因）：
--   lease_owner / lease_expires_at — runner 认领（FOR UPDATE SKIP LOCKED 后写入）；
--     重启恢复：租约过期的 analyzing 行可被重新认领，已收集样本按 URL 去重不重复。
--   budget  — 分析预算（请求数/字节/时长/LLM 成本/调用数；原子预留的限额侧）。
--   usage   — 已消耗（原子预留的消耗侧；与 budget 同结构）。
--   stop_reason — 预算耗尽/站点不可达等停止原因（analysis.failed 的 data.partial=true）。

ALTER TABLE control.analyses
  ADD COLUMN stop_reason      text,
  ADD COLUMN budget           jsonb,
  ADD COLUMN usage            jsonb,
  ADD COLUMN lease_owner      text,
  ADD COLUMN lease_expires_at timestamptz;

CREATE INDEX idx_analyses_claim ON control.analyses (status, lease_expires_at);