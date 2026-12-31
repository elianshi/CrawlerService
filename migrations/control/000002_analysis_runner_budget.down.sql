-- 000002 down：回滚 T-P1-13 新增列与表。
ALTER TABLE control.analyses
  DROP COLUMN IF EXISTS stop_reason,
  DROP COLUMN IF EXISTS budget,
  DROP COLUMN IF EXISTS usage,
  DROP COLUMN IF EXISTS lease_owner,
  DROP COLUMN IF EXISTS lease_expires_at;