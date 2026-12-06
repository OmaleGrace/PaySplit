-- 009_platform_admin_salary.sql
-- Additive platform capabilities. No provider account is fabricated: salary accounts
-- are populated only after a supported provider confirms provisioning.
ALTER TABLE users ADD COLUMN IF NOT EXISTS is_admin BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE users ADD COLUMN IF NOT EXISTS country_code TEXT NOT NULL DEFAULT 'NG';
ALTER TABLE users ADD COLUMN IF NOT EXISTS expected_payday SMALLINT;
ALTER TABLE users ADD CONSTRAINT users_expected_payday_range
    CHECK (expected_payday IS NULL OR expected_payday BETWEEN 1 AND 31);

CREATE TABLE IF NOT EXISTS salary_accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    provider TEXT NOT NULL,
    provider_customer_code TEXT,
    provider_account_id TEXT,
    account_name TEXT NOT NULL,
    account_number TEXT NOT NULL,
    bank_name TEXT NOT NULL,
    bank_code TEXT,
    currency TEXT NOT NULL DEFAULT 'NGN',
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','active','suspended','failed')),
    provider_metadata JSONB,
    provisioned_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE(provider, provider_account_id)
);
CREATE INDEX IF NOT EXISTS idx_salary_accounts_status ON salary_accounts(status);
DROP TRIGGER IF EXISTS trg_salary_accounts_updated_at ON salary_accounts;
CREATE TRIGGER trg_salary_accounts_updated_at BEFORE UPDATE ON salary_accounts
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE notifications ADD COLUMN IF NOT EXISTS read_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS idx_notifications_unread ON notifications(user_id, created_at DESC) WHERE read_at IS NULL;

-- Record provider settlement identity separately from generic payment references.
CREATE TABLE IF NOT EXISTS salary_payins (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    salary_account_id UUID REFERENCES salary_accounts(id) ON DELETE RESTRICT,
    provider TEXT NOT NULL,
    provider_reference TEXT NOT NULL,
    amount_kobo BIGINT NOT NULL CHECK (amount_kobo > 0),
    currency TEXT NOT NULL DEFAULT 'NGN',
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','confirmed','failed','reversed')),
    confirmed_at TIMESTAMPTZ,
    ledger_transaction_id UUID REFERENCES ledger_transactions(id) ON DELETE RESTRICT,
    split_run_id UUID REFERENCES split_runs(id) ON DELETE RESTRICT,
    metadata JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE(provider, provider_reference)
);
CREATE INDEX IF NOT EXISTS idx_salary_payins_user_created ON salary_payins(user_id, created_at DESC);
DROP TRIGGER IF EXISTS trg_salary_payins_updated_at ON salary_payins;
CREATE TRIGGER trg_salary_payins_updated_at BEFORE UPDATE ON salary_payins
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- One split rule per beneficiary or savings wallet (including disabled rules).
-- Keep legacy duplicate rules visible but disable all except the oldest active rule.
WITH ranked AS (
    SELECT id, ROW_NUMBER() OVER (PARTITION BY user_id, beneficiary_id ORDER BY created_at, id) AS rn
    FROM split_rules WHERE is_active = TRUE AND beneficiary_id IS NOT NULL
)
UPDATE split_rules SET is_active = FALSE WHERE id IN (SELECT id FROM ranked WHERE rn > 1);
WITH ranked AS (
    SELECT id, ROW_NUMBER() OVER (PARTITION BY user_id, savings_wallet_id ORDER BY created_at, id) AS rn
    FROM split_rules WHERE is_active = TRUE AND savings_wallet_id IS NOT NULL
)
UPDATE split_rules SET is_active = FALSE WHERE id IN (SELECT id FROM ranked WHERE rn > 1);
CREATE UNIQUE INDEX IF NOT EXISTS uq_split_rules_user_beneficiary
    ON split_rules(user_id, beneficiary_id) WHERE beneficiary_id IS NOT NULL AND is_active = TRUE;
CREATE UNIQUE INDEX IF NOT EXISTS uq_split_rules_user_savings_wallet
    ON split_rules(user_id, savings_wallet_id) WHERE savings_wallet_id IS NOT NULL AND is_active = TRUE;


-- Provisioning state machine prevents duplicate remote DVA requests after timeouts/restarts.
CREATE TABLE IF NOT EXISTS salary_account_provisioning (
    user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE RESTRICT,
    provider TEXT NOT NULL DEFAULT 'paystack',
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','active','failed')),
    step TEXT NOT NULL DEFAULT 'requested' CHECK (step IN ('requested','customer_requested','customer_created','dva_requested','active','failed')),
    provider_customer_code TEXT,
    consent_at TIMESTAMPTZ NOT NULL,
    failure_reason TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
DROP TRIGGER IF EXISTS trg_salary_account_provisioning_updated_at ON salary_account_provisioning;
CREATE TRIGGER trg_salary_account_provisioning_updated_at BEFORE UPDATE ON salary_account_provisioning
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE salary_account_provisioning ADD COLUMN IF NOT EXISTS consent_ip TEXT;
ALTER TABLE salary_account_provisioning ADD COLUMN IF NOT EXISTS consent_user_agent TEXT;
ALTER TABLE salary_account_provisioning ADD COLUMN IF NOT EXISTS consent_version TEXT NOT NULL DEFAULT 'v1';
