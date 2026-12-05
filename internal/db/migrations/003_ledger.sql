-- 003_ledger.sql
CREATE TYPE ledger_account_type AS ENUM ('asset', 'liability', 'equity', 'revenue', 'expense');
CREATE TYPE ledger_entry_direction AS ENUM ('debit', 'credit');
CREATE TYPE transaction_status AS ENUM ('pending', 'successful', 'failed', 'reversed');

CREATE TABLE IF NOT EXISTS ledger_accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    account_type ledger_account_type NOT NULL,
    currency TEXT NOT NULL DEFAULT 'NGN',
    is_system BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (user_id, name, currency)
);

CREATE INDEX IF NOT EXISTS idx_ledger_accounts_user_id ON ledger_accounts(user_id);

CREATE TABLE IF NOT EXISTS ledger_transactions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    reference TEXT NOT NULL UNIQUE,
    idempotency_key TEXT UNIQUE,
    kind TEXT NOT NULL, -- deposit, split_transfer, savings_allocation, reversal, fee, adjustment
    description TEXT,
    status transaction_status NOT NULL DEFAULT 'pending',
    currency TEXT NOT NULL DEFAULT 'NGN',
    total_amount_kobo BIGINT NOT NULL CHECK (total_amount_kobo >= 0),
    metadata JSONB,
    source_provider TEXT, -- paystack, system
    source_reference TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_ledger_transactions_status ON ledger_transactions(status);
CREATE INDEX IF NOT EXISTS idx_ledger_transactions_created_at ON ledger_transactions(created_at);
CREATE INDEX IF NOT EXISTS idx_ledger_transactions_source_ref ON ledger_transactions(source_provider, source_reference);

DROP TRIGGER IF EXISTS trg_ledger_transactions_updated_at ON ledger_transactions;
CREATE TRIGGER trg_ledger_transactions_updated_at
BEFORE UPDATE ON ledger_transactions
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS ledger_entries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    ledger_transaction_id UUID NOT NULL REFERENCES ledger_transactions(id) ON DELETE RESTRICT,
    account_id UUID NOT NULL REFERENCES ledger_accounts(id) ON DELETE RESTRICT,
    direction ledger_entry_direction NOT NULL,
    amount_kobo BIGINT NOT NULL CHECK (amount_kobo > 0),
    balance_after_kobo BIGINT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_ledger_entries_tx_id ON ledger_entries(ledger_transaction_id);
CREATE INDEX IF NOT EXISTS idx_ledger_entries_account_id ON ledger_entries(account_id);
CREATE INDEX IF NOT EXISTS idx_ledger_entries_created_at ON ledger_entries(created_at);

-- Immutability: prevent updates/deletes on ledger_entries and financial ledger_transactions amount/reference changes.
CREATE OR REPLACE FUNCTION prevent_ledger_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'Ledger records are immutable';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_ledger_entries_no_update ON ledger_entries;
CREATE TRIGGER trg_ledger_entries_no_update
BEFORE UPDATE OR DELETE ON ledger_entries
FOR EACH ROW EXECUTE FUNCTION prevent_ledger_mutation();

-- Allow status updates on ledger_transactions but not financial fields.
CREATE OR REPLACE FUNCTION guard_ledger_transaction_update()
RETURNS TRIGGER AS $$
BEGIN
    IF NEW.reference <> OLD.reference
        OR NEW.idempotency_key IS DISTINCT FROM OLD.idempotency_key
        OR NEW.kind <> OLD.kind
        OR NEW.currency <> OLD.currency
        OR NEW.total_amount_kobo <> OLD.total_amount_kobo
        OR NEW.source_provider IS DISTINCT FROM OLD.source_provider
        OR NEW.source_reference IS DISTINCT FROM OLD.source_reference
        OR NEW.created_at <> OLD.created_at THEN
        RAISE EXCEPTION 'Financial transaction fields are immutable';
    END IF;
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_ledger_transactions_guard ON ledger_transactions;
CREATE TRIGGER trg_ledger_transactions_guard
BEFORE UPDATE ON ledger_transactions
FOR EACH ROW EXECUTE FUNCTION guard_ledger_transaction_update();
