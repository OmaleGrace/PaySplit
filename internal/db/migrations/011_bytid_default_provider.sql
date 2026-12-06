-- Keep the default provider aligned with the configured KYC integration.
ALTER TABLE kyc_records ALTER COLUMN provider SET DEFAULT 'bytid';
