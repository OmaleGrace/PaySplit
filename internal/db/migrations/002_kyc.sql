-- 002_kyc.sql
CREATE TYPE kyc_status AS ENUM ('pending', 'verified', 'failed', 'rejected');

CREATE TABLE IF NOT EXISTS kyc_records (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider TEXT NOT NULL DEFAULT 'dojah',
    verification_type TEXT NOT NULL, -- nin | bvn
    id_number_hash TEXT NOT NULL,
    id_number_last4 TEXT NOT NULL,
    first_name TEXT,
    last_name TEXT,
    date_of_birth DATE,
    status kyc_status NOT NULL DEFAULT 'pending',
    tier INT NOT NULL DEFAULT 0,
    provider_reference TEXT,
    provider_response JSONB,
    failure_reason TEXT,
    verified_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (user_id, verification_type)
);

CREATE INDEX IF NOT EXISTS idx_kyc_records_user_id ON kyc_records(user_id);
CREATE INDEX IF NOT EXISTS idx_kyc_records_status ON kyc_records(status);

DROP TRIGGER IF EXISTS trg_kyc_records_updated_at ON kyc_records;
CREATE TRIGGER trg_kyc_records_updated_at
BEFORE UPDATE ON kyc_records
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE IF NOT EXISTS kyc_verification_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kyc_record_id UUID REFERENCES kyc_records(id) ON DELETE SET NULL,
    event_type TEXT NOT NULL,
    status TEXT NOT NULL,
    details JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_kyc_events_user_id ON kyc_verification_events(user_id);
