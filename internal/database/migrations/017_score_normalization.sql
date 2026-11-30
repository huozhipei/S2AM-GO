ALTER TABLE sites
  ADD COLUMN IF NOT EXISTS score_normalization_enabled boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS reference_rate numeric(14,6),
  ADD COLUMN IF NOT EXISTS score_band_threshold numeric(10,6) NOT NULL DEFAULT 0.05,
  ADD COLUMN IF NOT EXISTS score_debounce_count integer NOT NULL DEFAULT 3,
  ADD COLUMN IF NOT EXISTS score_min_hold_seconds integer NOT NULL DEFAULT 600,
  ADD COLUMN IF NOT EXISTS score_token_threshold bigint NOT NULL DEFAULT 10000,
  ADD COLUMN IF NOT EXISTS score_freshness_hours numeric(8,2) NOT NULL DEFAULT 24,
  ADD COLUMN IF NOT EXISTS score_observe_mode boolean NOT NULL DEFAULT true;

ALTER TABLE upstream_accounts
  ADD COLUMN IF NOT EXISTS score_last float8,
  ADD COLUMN IF NOT EXISTS score_suggest_priority integer,
  ADD COLUMN IF NOT EXISTS score_suggest_reason text,
  ADD COLUMN IF NOT EXISTS score_suggest_at timestamptz;

CREATE TABLE IF NOT EXISTS account_score_state (
  account_id uuid PRIMARY KEY REFERENCES upstream_accounts(id) ON DELETE CASCADE,
  site_id uuid NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  current_band integer NOT NULL DEFAULT -1,
  pending_band integer,
  pending_count integer NOT NULL DEFAULT 0,
  last_changed_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now()
);

DO $$
BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'sites'::regclass
      AND conname = 'sites_reference_rate_check'
  ) THEN
    ALTER TABLE sites
      ADD CONSTRAINT sites_reference_rate_check
        CHECK (reference_rate IS NULL OR reference_rate > 0);
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'sites'::regclass
      AND conname = 'sites_score_band_threshold_check'
  ) THEN
    ALTER TABLE sites
      ADD CONSTRAINT sites_score_band_threshold_check
        CHECK (score_band_threshold >= 0 AND score_band_threshold <= 10);
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'sites'::regclass
      AND conname = 'sites_score_debounce_count_check'
  ) THEN
    ALTER TABLE sites
      ADD CONSTRAINT sites_score_debounce_count_check
        CHECK (score_debounce_count >= 1 AND score_debounce_count <= 20);
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'sites'::regclass
      AND conname = 'sites_score_min_hold_seconds_check'
  ) THEN
    ALTER TABLE sites
      ADD CONSTRAINT sites_score_min_hold_seconds_check
        CHECK (score_min_hold_seconds >= 0 AND score_min_hold_seconds <= 86400);
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'sites'::regclass
      AND conname = 'sites_score_token_threshold_check'
  ) THEN
    ALTER TABLE sites
      ADD CONSTRAINT sites_score_token_threshold_check
        CHECK (score_token_threshold >= 0 AND score_token_threshold <= 10000000);
  END IF;

  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
    WHERE conrelid = 'sites'::regclass
      AND conname = 'sites_score_freshness_hours_check'
  ) THEN
    ALTER TABLE sites
      ADD CONSTRAINT sites_score_freshness_hours_check
        CHECK (score_freshness_hours >= 0 AND score_freshness_hours <= 720);
  END IF;
END $$;

CREATE INDEX IF NOT EXISTS account_score_state_site_idx
  ON account_score_state(site_id);
