ALTER TABLE sites
  ADD COLUMN IF NOT EXISTS ranking_policy jsonb NOT NULL DEFAULT '{}',
  ADD COLUMN IF NOT EXISTS next_ranking_sample_at timestamptz NOT NULL DEFAULT now(),
  ADD COLUMN IF NOT EXISTS ranking_sample_lease_until timestamptz,
  ADD COLUMN IF NOT EXISTS ranking_sample_at timestamptz,
  ADD COLUMN IF NOT EXISTS ranking_sample_error text;

CREATE TABLE IF NOT EXISTS account_cost_samples (
  account_id uuid NOT NULL REFERENCES upstream_accounts(id) ON DELETE CASCADE,
  usage_id bigint NOT NULL,
  sampled_at timestamptz NOT NULL,
  stratum text NOT NULL,
  tokens bigint NOT NULL CHECK(tokens > 0),
  input_tokens bigint NOT NULL CHECK(input_tokens >= 0),
  cost double precision NOT NULL CHECK(cost >= 0),
  cost_source text NOT NULL,
  PRIMARY KEY(account_id,usage_id)
);
CREATE INDEX IF NOT EXISTS account_cost_samples_window ON account_cost_samples(account_id,sampled_at);
ALTER TABLE upstream_accounts
  ADD COLUMN IF NOT EXISTS cost_snapshot jsonb NOT NULL DEFAULT '{}';

CREATE TABLE IF NOT EXISTS account_trial_state (
  account_id uuid PRIMARY KEY REFERENCES upstream_accounts(id) ON DELETE CASCADE,
  site_id uuid NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
  status text NOT NULL CHECK(status IN ('active','restoring','finished')),
  original_priority integer NOT NULL,
  trial_priority integer NOT NULL,
  started_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  finished_at timestamptz,
  reason text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS account_trial_one_active ON account_trial_state(site_id) WHERE status IN ('active','restoring');
ALTER TABLE sites
  ADD COLUMN IF NOT EXISTS next_trial_check_at timestamptz NOT NULL DEFAULT now(),
  ADD COLUMN IF NOT EXISTS trial_check_lease_until timestamptz,
  ADD COLUMN IF NOT EXISTS trial_last_started_at timestamptz;
