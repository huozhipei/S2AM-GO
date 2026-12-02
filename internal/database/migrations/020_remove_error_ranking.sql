-- 018 保留为历史迁移，已部署数据库通过此迁移移除错误率排名字段。
ALTER TABLE sites
  DROP COLUMN IF EXISTS error_dimension_enabled,
  DROP COLUMN IF EXISTS error_priority_weight,
  DROP COLUMN IF EXISTS error_window_seconds,
  DROP COLUMN IF EXISTS error_page_budget,
  DROP COLUMN IF EXISTS error_request_threshold,
  DROP COLUMN IF EXISTS error_coverage,
  DROP COLUMN IF EXISTS error_last_sync_at;
ALTER TABLE upstream_accounts
  DROP COLUMN IF EXISTS error_rate,
  DROP COLUMN IF EXISTS error_rate_requests,
  DROP COLUMN IF EXISTS error_rate_sampled_at;
-- 旧评分解释包含已移除的惩罚项时，等待新算法重新计算。
UPDATE upstream_accounts SET score_last=NULL,score_suggest_priority=NULL,score_suggest_reason=NULL,score_suggest_at=NULL
WHERE score_suggest_reason LIKE '% err=%';
