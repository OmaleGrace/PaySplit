-- 004_wallets_beneficiaries_rules.sql
CREATE TYPE wallet_type AS ENUM ('main', 'savings');
CREATE TYPE wallet_status AS ENUM ('active', 'frozen', 'closed');
CREATE TYPE split_rule_type AS ENUM ('percentage', 'fixed', 'savings');
CREATE TYPE split_destination_type AS ENUM ('beneficiary', 'savings_wallet', 'internal');
CREATE TYPE pay_cycle_frequency AS ENUM ('one_off', 'daily', 'weekly', 'monthly');

CREATE TABLE IF NOT EXISTS wallets (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    type wallet_type NOT NULL,
    currency TEXT NOT NULL DEFAULT 'NGN',
    status wallet_status NOT NULL DEFAULT 'active',
    ledger_account_id UUID NOT NULL REFERENCES ledger_accounts(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (user_id, name)
);

CREATE INDEX IF NOT EXISTS idx_wallets_user_id ON wallets(user_id);

DROP TRIGGER IF EXISTS trg_wallets_updated_at ON wallets;
CREATE TRIGGER trg_wallets_updated_at
BEFORE UPDATE ON wallets
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS beneficiaries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    relationship TEXT,
    bank_name TEXT NOT NULL,
    bank_code TEXT NOT NULL,
    account_number TEXT NOT NULL,
    account_name TEXT NOT NULL,
    paystack_recipient_code TEXT,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (user_id, bank_code, account_number)
);

CREATE INDEX IF NOT EXISTS idx_beneficiaries_user_id ON beneficiaries(user_id);

DROP TRIGGER IF EXISTS trg_beneficiaries_updated_at ON beneficiaries;
CREATE TRIGGER trg_beneficiaries_updated_at
BEFORE UPDATE ON beneficiaries
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS split_rules (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    rule_type split_rule_type NOT NULL,
    destination_type split_destination_type NOT NULL,
    beneficiary_id UUID REFERENCES beneficiaries(id) ON DELETE RESTRICT,
    savings_wallet_id UUID REFERENCES wallets(id) ON DELETE RESTRICT,
    percent_bps INT CHECK (percent_bps > 0 AND percent_bps <= 10000),
    fixed_amount_kobo BIGINT CHECK (fixed_amount_kobo > 0),
    priority INT NOT NULL DEFAULT 100,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    pay_cycle_frequency pay_cycle_frequency NOT NULL DEFAULT 'monthly',
    minimum_balance_kobo BIGINT NOT NULL DEFAULT 0 CHECK (minimum_balance_kobo >= 0),
    currency TEXT NOT NULL DEFAULT 'NGN',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (
        (rule_type = 'percentage' AND percent_bps IS NOT NULL AND fixed_amount_kobo IS NULL) OR
        (rule_type IN ('fixed', 'savings') AND fixed_amount_kobo IS NOT NULL AND percent_bps IS NULL)
    ),
    CHECK (
        (destination_type = 'beneficiary' AND beneficiary_id IS NOT NULL) OR
        (destination_type = 'savings_wallet' AND savings_wallet_id IS NOT NULL) OR
        (destination_type = 'internal' AND beneficiary_id IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_split_rules_user_id ON split_rules(user_id);
CREATE INDEX IF NOT EXISTS idx_split_rules_active ON split_rules(user_id, is_active, priority);

DROP TRIGGER IF EXISTS trg_split_rules_updated_at ON split_rules;
CREATE TRIGGER trg_split_rules_updated_at
BEFORE UPDATE ON split_rules
FOR EACH ROW EXECUTE FUNCTION set_updated_at();
