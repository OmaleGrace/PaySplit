# PaySplit production-readiness checklist

This is a backend assessment implementation. The repository is structured for a sandbox deployment, but a successful build or deployment is not proof of financial production readiness.

## Implemented in this repository

- JWT authentication, refresh-token rotation, password hashing, email verification and password reset flows.
- Bytid KYC integration and signed webhook verification.
- Double-entry ledger with immutable entries and idempotent transaction references.
- Monthly split rules with priority ordering, original-salary percentage base, all-or-nothing insufficient-balance skips, and persisted skip reasons.
- Confirmed Paystack DVA pay-in identification by matching the receiving account number to an active salary account.
- Explicit-consent DVA provisioning request with verified-KYC and adult checks. Provisioning state is persisted so uncertain provider requests are not blindly repeated.
- Salary pay-in records and a worker that retries split execution for confirmed salary pay-ins that do not yet have a split run.
- Idempotent manual Run Now requests; clients must reuse their idempotency key for retries.
- Paystack transfer status reconciliation. The worker verifies the provider outcome and never blindly initiates another transfer.
- Idempotent ledger reversals for confirmed failed/reversed transfers, including retrying a reversal if a previous database/provider interruption left the original reservation pending.
- Admin authorization based on the database role, admin overview, user search/details, salary pay-in history, and masked account identifiers.
- Wallet lifecycle controls, in-app notification inbox/read state, CSV statements, PDF statements, OpenAPI and Postman documentation.
- Docker build and Render Docker deployment configuration.
- **Admin sandbox pay-in workflow** (`POST /admin/payins`, `GET /admin/payins[/{id}]`): eligibility enforced server-side (KYC verified + active salary account), Paystack test-mode initialisation, idempotent via `Idempotency-Key`, confirmed only by the signed provider webhook, and run through the same split path as customer salary. Every run is attributed to the admin and audited.
- **Admin profile and password** (`GET/PATCH /admin/me`, `POST /auth/change-password`), audited. Password reset and change revoke all refresh sessions.
- **Multi-instance safety:** the background worker takes a PostgreSQL advisory lock each tick (single-flight across instances), and credential endpoints use a PostgreSQL-backed shared rate limiter. Client IP uses the proxy-appended `X-Forwarded-For` hop (the leftmost value is client-controlled).
- **Automated verification:** `make e2e` runs the compiled API against a real PostgreSQL and a fake Paystack (pay-in -> signed webhook -> split -> ledger balance, duplicate webhook, idempotent replay, authorization, read-endpoint sweep). CI runs gofmt, vet, `go test -race` and the e2e.

## External setup still required

1. A PostgreSQL database with backups and point-in-time recovery enabled.
2. Paystack **test-mode** credentials and webhook configuration. DVA availability is account-dependent; Paystack documents that the feature requires the business to complete its go-live process. The test provider slug is `test-bank`.
3. Bytid sandbox credentials and a registered HTTPS webhook.
4. A configured transactional email provider (SMTP, Resend, or Brevo).
5. Exact production frontend origin(s) in `CORS_ALLOWED_ORIGINS` and an HTTPS `APP_BASE_URL`.
6. An existing registered account promoted to admin through the controlled database procedure in `scripts/bootstrap_admin.sql`.

## Items not represented as complete

- Provider-side reconciliation for a DVA request that times out after Paystack may have created the account. The API leaves the request pending/failed and requires an operator to verify the provider dashboard before any manual correction.
- Automatic reversal handling for every possible provider dispute/chargeback event. The current webhook path covers confirmed transfer failure/reversal and confirmed incoming pay-ins; dispute workflows require provider-specific implementation.
- A complete operational admin console UI (this repository is API-only).
- The global (all-route) rate limiter is still process-local; only credential endpoints are shared across instances.
- Full PostgreSQL integration tests, provider contract tests, load tests, penetration testing, and an independent financial-ledger review.
- Production credentials and provider account approvals. This assessment build rejects live Paystack and Bytid credentials; do not enable real-money flows by changing that guard without a separate compliance/security review.

## Verification status in this workspace

`gofmt` parsing, OpenAPI YAML parsing, Postman JSON parsing, and Render YAML parsing are performed before packaging. `go test ./...` is attempted, but if Go module downloads are blocked by the execution environment's network/DNS, the test suite cannot be claimed as passing. Run the full test suite in an environment with module proxy access and a PostgreSQL test database before submission/deployment.

## Known product gaps versus the PRD (not yet implemented)

- Wallet `category`, optional `target_amount`/progress and `description`; Beneficiary `category`; rule `status` beyond active/inactive (explicit Draft/Paused) and a user-facing rule `name`/priority cap of 10.
- Wallet-to-salary-account movement (FR-11, "Should have").
- First/last name fields (API uses a single `full_name`).
- User data export and account closure.
- `RunScheduledSplits` in `internal/splitter/scheduler.go` is not started anywhere and, if enabled, would split on a daily/weekly clock, which contradicts FR-08/FR-18 (expected date must never trigger a split). Remove it or gate it behind a confirmed-salary check before wiring it up.
