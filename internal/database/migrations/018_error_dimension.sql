ALTER TABLE sites
  ADD COLUMN IF NOT EXISTS error_dimension_enabled boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS error_priority_weight numeric(10,4) NOT NULL DEFAULT 0.5,
  ADD COLUMN IF NOT EXISTS error_window_seconds integer NOT NULL DEFAULT 3600,
  ADD COLUMN IF NOT EXISTS error_page_budget integer NOT NULL DEFAULT 20,
  ADD COLUMN IF NOT EXISTS error_request_threshold integer NOT NULL DEFAULT 20,
  ADD COLUMN IF NOT EXISTS error_coverage text NOT NULL DEFAULT 'ok',
  ADD COLUMN IF NOT EXISTS error_last_sync_at timestamptz;

ALTER TABLE upstream_accounts
  ADD COLUMN IF NOT EXISTS error_rate float8,
  ADD COLUMN IF NOT EXISTS error_rate_requests integer NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS error_rate_sampled_at timestamptz;

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'sites'::regclass
      AND conname = 'sites_error_priority_weight_check'
  ) THEN
    ALTER TABLE sites
      ADD CONSTRAINT sites_error_priority_weight_check
        CHECK (error_priority_weight >= 0 AND error_priority_weight <= 100);
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'sites'::regclass
      AND conname = 'sites_error_window_seconds_check'
  ) THEN
    ALTER TABLE sites
      ADD CONSTRAINT sites_error_window_seconds_check
        CHECK (error_window_seconds BETWEEN 300 AND 86400);
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'sites'::regclass
      AND conname = 'sites_error_page_budget_check'
  ) THEN
    ALTER TABLE sites
      ADD CONSTRAINT sites_error_page_budget_check
        CHECK (error_page_budget >= 1 AND error_page_budget <= 200);
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'sites'::regclass
      AND conname = 'sites_error_request_threshold_check'
  ) THEN
    ALTER TABLE sites
      ADD CONSTRAINT sites_error_request_threshold_check
        CHECK (error_request_threshold >= 1 AND error_request_threshold <= 10000);
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'sites'::regclass
      AND conname = 'sites_error_coverage_check'
  ) THEN
    ALTER TABLE sites
      ADD CONSTRAINT sites_error_coverage_check
        CHECK (error_coverage IN ('ok', 'partial', 'unavailable'));
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'upstream_accounts'::regclass
      AND conname = 'upstream_accounts_error_rate_check'
  ) THEN
    ALTER TABLE upstream_accounts
      ADD CONSTRAINT upstream_accounts_error_rate_check
        CHECK (error_rate IS NULL OR (error_rate >= 0 AND error_rate <= 1));
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'upstream_accounts'::regclass
      AND conname = 'upstream_accounts_error_rate_requests_check'
  ) THEN
    ALTER TABLE upstream_accounts
      ADD CONSTRAINT upstream_accounts_error_rate_requests_check
        CHECK (error_rate_requests >= 0);
  END IF;
END $$;
