-- Promote an existing registered account to administrator.
-- Replace the email value before running. Never expose this file with credentials.
UPDATE users SET is_admin = TRUE WHERE lower(email) = lower('admin@example.com');
-- Confirm exactly one row was updated before using /api/v1/admin/*.
