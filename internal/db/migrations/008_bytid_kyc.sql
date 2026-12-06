-- 008_bytid_kyc.sql
-- Adds Bytid hosted-verification sessions and the columns needed to store Bytid results.
-- Additive only: existing kyc_records / kyc_verification_events rows (including any created
-- by the previous provider) are preserved untouched.

CREATE TABLE IF NOT EXISTS kyc_sessions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    provider TEXT NOT NULL DEFAULT 'bytid',
    provider_session_id TEXT,                 -- Bytid kyc request id
    reference TEXT NOT NULL UNIQUE,           -- our reference sent to Bytid (idempotency)
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'verified', 'rejected', 'failed', 'expired')),
    outcome TEXT,                             -- Bytid outcome: verified, face_mismatch, ...
    id_types TEXT[] NOT NULL DEFAULT ARRAY['nin', 'bvn'],
    id_type TEXT,                             -- nin | bvn, known once the customer picks one
    id_number_masked TEXT,                    -- as masked by Bytid (e.g. 222*****678); never the raw number
    provider_verification_id TEXT,            -- Bytid verification id behind the result
    face_match_status TEXT,
    face_match_score INT,
    liveness_status TEXT,
    session_url TEXT,                         -- hosted page link; owner-only, cleared when the session ends
    tier_granted INT NOT NULL DEFAULT 0,
    failure_reason TEXT,
    provider_metadata JSONB,                  -- sanitised: no identity data, no images
    expires_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_kyc_sessions_provider_session
    ON kyc_sessions (provider, provider_session_id) WHERE provider_session_id IS NOT NULL;
-- At most one open session per user: concurrent "start KYC" calls cannot create two paid sessions.
CREATE UNIQUE INDEX IF NOT EXISTS uq_kyc_sessions_one_pending
    ON kyc_sessions (user_id) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS idx_kyc_sessions_user ON kyc_sessions (user_id, created_at DESC);

DROP TRIGGER IF EXISTS trg_kyc_sessions_updated_at ON kyc_sessions;
CREATE TRIGGER trg_kyc_sessions_updated_at
BEFORE UPDATE ON kyc_sessions
FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Records created from a hosted session never see the raw ID number, so no hash is stored for them.
ALTER TABLE kyc_records ALTER COLUMN id_number_hash DROP NOT NULL;
ALTER TABLE kyc_records ADD COLUMN IF NOT EXISTS id_number_masked TEXT;
ALTER TABLE kyc_records ADD COLUMN IF NOT EXISTS session_id UUID REFERENCES kyc_sessions(id) ON DELETE SET NULL;
ALTER TABLE kyc_records ALTER COLUMN provider SET DEFAULT 'bytid';
-- provider_reference (existing) holds the Bytid verification id for Bytid-created records.
