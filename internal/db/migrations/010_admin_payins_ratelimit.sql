-- 010_admin_payins_ratelimit.sql
-- Admin-initiated sandbox salary pay-ins (FR-32) and a shared (multi-instance safe) rate-limit counter.
CREATE TABLE IF NOT EXISTS admin_payin_runs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    admin_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    salary_account_id UUID NOT NULL REFERENCES salary_accounts(id) ON DELETE RESTRICT,
    provider TEXT NOT NULL DEFAULT 'paystack',
    provider_reference TEXT NOT NULL UNIQUE,
    amount_kobo BIGINT NOT NULL CHECK (amount_kobo > 0),
    currency TEXT NOT NULL DEFAULT 'NGN',
    status TEXT NOT NULL DEFAULT 'initiated' CHECK (status IN ('initiated','confirmed','failed')),
    authorization_url TEXT,
    idempotency_key TEXT,
    salary_payin_id UUID REFERENCES salary_payins(id) ON DELETE RESTRICT,
    split_run_id UUID REFERENCES split_runs(id) ON DELETE RESTRICT,
    failure_reason TEXT,
    confirmed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_admin_payin_idem ON admin_payin_runs(admin_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_admin_payin_user ON admin_payin_runs(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_admin_payin_created ON admin_payin_runs(created_at DESC);
DROP TRIGGER IF EXISTS trg_admin_payin_runs_updated_at ON admin_payin_runs;
CREATE TRIGGER trg_admin_payin_runs_updated_at BEFORE UPDATE ON admin_payin_runs
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS rate_limit_counters (
    bucket TEXT NOT NULL,
    window_start TIMESTAMPTZ NOT NULL,
    hits INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (bucket, window_start)
);
CREATE INDEX IF NOT EXISTS idx_rate_limit_window ON rate_limit_counters(window_start);
