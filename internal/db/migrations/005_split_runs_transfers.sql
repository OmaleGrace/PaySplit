-- 005_split_runs_transfers.sql
CREATE TYPE split_run_status AS ENUM ('pending', 'processing', 'completed', 'partial', 'failed');
CREATE TYPE transfer_status AS ENUM ('pending', 'processing', 'success', 'failed', 'reversed', 'abandoned');

CREATE TABLE IF NOT EXISTS split_runs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    wallet_id UUID NOT NULL REFERENCES wallets(id) ON DELETE RESTRICT,
    trigger_type TEXT NOT NULL, -- webhook, manual, scheduled
    trigger_reference TEXT, -- e.g. paystack charge reference / schedule key
    idempotency_key TEXT NOT NULL,
    status split_run_status NOT NULL DEFAULT 'pending',
    total_amount_kobo BIGINT NOT NULL CHECK (total_amount_kobo > 0),
    allocated_amount_kobo BIGINT NOT NULL DEFAULT 0,
    remainder_amount_kobo BIGINT NOT NULL DEFAULT 0,
    currency TEXT NOT NULL DEFAULT 'NGN',
    error_message TEXT,
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (idempotency_key)
);

CREATE INDEX IF NOT EXISTS idx_split_runs_user_id ON split_runs(user_id);
CREATE INDEX IF NOT EXISTS idx_split_runs_status ON split_runs(status);

DROP TRIGGER IF EXISTS trg_split_runs_updated_at ON split_runs;
CREATE TRIGGER trg_split_runs_updated_at
BEFORE UPDATE ON split_runs
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS split_run_items (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    split_run_id UUID NOT NULL REFERENCES split_runs(id) ON DELETE CASCADE,
    rule_id UUID REFERENCES split_rules(id) ON DELETE SET NULL,
    beneficiary_id UUID REFERENCES beneficiaries(id) ON DELETE SET NULL,
    savings_wallet_id UUID REFERENCES wallets(id) ON DELETE SET NULL,
    destination_type split_destination_type NOT NULL,
    amount_kobo BIGINT NOT NULL CHECK (amount_kobo >= 0),
    status transfer_status NOT NULL DEFAULT 'pending',
    ledger_transaction_id UUID REFERENCES ledger_transactions(id) ON DELETE SET NULL,
    error_message TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_split_run_items_run_id ON split_run_items(split_run_id);

DROP TRIGGER IF EXISTS trg_split_run_items_updated_at ON split_run_items;
CREATE TRIGGER trg_split_run_items_updated_at
BEFORE UPDATE ON split_run_items
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS transfers (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    split_run_id UUID REFERENCES split_runs(id) ON DELETE SET NULL,
    split_run_item_id UUID REFERENCES split_run_items(id) ON DELETE SET NULL,
    beneficiary_id UUID REFERENCES beneficiaries(id) ON DELETE SET NULL,
    amount_kobo BIGINT NOT NULL CHECK (amount_kobo > 0),
    currency TEXT NOT NULL DEFAULT 'NGN',
    reason TEXT,
    status transfer_status NOT NULL DEFAULT 'pending',
    paystack_transfer_code TEXT,
    paystack_recipient_code TEXT,
    reference TEXT NOT NULL UNIQUE,
    idempotency_key TEXT UNIQUE,
    attempt_count INT NOT NULL DEFAULT 0,
    last_attempt_at TIMESTAMPTZ,
    next_retry_at TIMESTAMPTZ,
    failure_reason TEXT,
    provider_response JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_transfers_user_id ON transfers(user_id);
CREATE INDEX IF NOT EXISTS idx_transfers_status ON transfers(status);
CREATE INDEX IF NOT EXISTS idx_transfers_reference ON transfers(reference);

DROP TRIGGER IF EXISTS trg_transfers_updated_at ON transfers;
CREATE TRIGGER trg_transfers_updated_at
BEFORE UPDATE ON transfers
FOR EACH ROW EXECUTE FUNCTION set_updated_at();
