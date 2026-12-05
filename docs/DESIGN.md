# PaySplit Design

## Overview

PaySplit is a salary-splitting backend that accepts incoming deposits (Paystack test mode), records them in a double-entry ledger, and executes user-defined split rules to allocate funds to savings wallets and/or beneficiaries (via Paystack transfers). The system prioritizes financial correctness, idempotency, and auditability.

## Architecture

The codebase follows a modular, package-oriented structure (clean/hexagonal-ish boundaries):

- `cmd/api` - wiring (config, DB, services, router, background jobs)
- `internal/*` - domain modules (auth, kyc, wallet, beneficiary, splitter, payments, ledger, transactions)
- `internal/db/migrations` - SQL schema migrations

### Key design principles

1. **Ledger is the source of truth** for balances.
2. **Integer money (kobo)** for all calculations/storage.
3. **Idempotency everywhere money moves** (webhooks, deposits, split runs, transfers).
4. **No trust in client confirmation** for payments; verify with Paystack.
5. **Immutable financial records** (ledger entries are append-only).

## Data model (high level)

- `users` - user accounts
- `auth_sessions` - refresh token sessions (hashed refresh token)
- `password_reset_tokens`, `email_verification_tokens` - hashed one-time tokens
- `kyc_records` + `kyc_verification_events` - KYC status/history
- `wallets` - user wallets (main/savings) linked to ledger accounts
- `beneficiaries` - payout destinations (bank details + Paystack recipient code)
- `split_rules` - allocation rules (percentage/fixed/savings, priority, frequency)
- `split_runs` + `split_run_items` - execution records per split
- `transfers` - Paystack transfer attempts/state
- `ledger_accounts`, `ledger_transactions`, `ledger_entries` - double-entry ledger
- `webhook_events` - webhook idempotency/audit
- `notifications` - in-app/email notification records
- `audit_logs` - security/audit trail

## Double-entry ledger

### Account model

- User wallet accounts are **liability** accounts representing funds owed to the user (wallet balance).
- System accounts (e.g., `paystack_clearing`) are **asset** accounts.

Balance is computed from ledger entries with account-type-aware sign rules. Wallet balances are derived from the ledger (no mutable balance column).

### Posting rules

- **Deposit (Paystack confirmed)**:
  - Debit `paystack_clearing` (asset +)
  - Credit `user_main_wallet` (liability +)
  - Transaction kind: `deposit`, status: `successful`

- **Savings allocation (internal move main -> savings)**:
  - Debit `user_main_wallet` (liability -)
  - Credit `user_savings_wallet` (liability +)
  - Kind: `savings_allocation`, status: `successful`

- **Beneficiary transfer (disbursement)**:
  - Debit `user_main_wallet` (liability -)
  - Credit `paystack_clearing` (liability/clearing offset in this simplified model)
  - Kind: `split_transfer`, status: `pending` until Paystack confirms
  - On failure/reversal: post **reversal** transaction (debit clearing, credit user wallet) and mark original as failed

### Immutability & integrity

- DB triggers prevent UPDATE/DELETE on `ledger_entries`.
- DB trigger prevents mutation of financial fields on `ledger_transactions` (status/metadata updates allowed).
- Every posting is validated to be balanced (sum debits == sum credits).
- Unique references and optional idempotency keys prevent duplicates.

## Split engine

### Rule evaluation

- Only active rules are considered.
- Rules are sorted by `priority ASC`, then `created_at ASC`.
- Supported rule types:
  - `percentage` (basis points stored as `percent_bps`, rounded half-up)
  - `fixed` (kobo amount)
  - `savings` (fixed amount to a savings wallet)
- Destination types: `beneficiary`, `savings_wallet`, `internal`.

### Safety invariants

- `allocated + remainder == total` (enforced)
- allocations never exceed total (engine skips rules that don't fit and records warnings)
- insufficient balance blocks execution
- KYC must be verified before beneficiary disbursements

### Execution flow

1. Lock the main wallet row (`FOR UPDATE`) to serialize splits for the same wallet.
2. Check idempotency key (`split_runs.idempotency_key` unique). If exists, return existing run.
3. Load active rules and compute allocations.
4. Ensure available wallet balance covers total allocations.
5. Create `split_run` + `split_run_items`.
6. For each allocation:
   - savings/internal: post ledger entries immediately
   - beneficiary: create `transfers` row, post pending ledger reservation to clearing, then call Paystack transfer API
7. Update statuses based on transfer outcomes.
8. On transfer initiation failure: mark failed and post a reversal ledger transaction to return funds to the wallet.

## Paystack integration

### Deposit flow (test mode)

1. Client calls `POST /api/v1/payments/initialize` (authenticated) to get a Paystack authorization URL/reference.
2. User completes payment on Paystack (test).
3. Paystack sends webhook `charge.success` to `POST /api/v1/webhooks/paystack`.
4. Server verifies webhook signature (HMAC SHA512) and **verifies the transaction** via Paystack `GET /transaction/verify/:reference`.
5. Server posts an idempotent deposit ledger transaction and triggers split execution (idempotent by deposit reference).

This ensures we never credit wallets based on frontend confirmation alone.

### Transfers

- Beneficiaries are converted to Paystack transfer recipients (`/transferrecipient`).
- Transfers are initiated via `/transfer` with a unique reference.
- Transfer status is reconciled via webhooks (`transfer.success/failed/reversed`).
- Failed/reversed transfers trigger ledger reversals so funds are not lost.

### Webhook idempotency

- Webhook events are stored in `webhook_events` with a unique `(provider, event_key)`.
- Processing uses a claim/update step so duplicates are ignored safely.

## KYC (Dojah)

- Real sandbox API calls to Dojah NIN/BVN endpoints.
- Verification results stored in `kyc_records` with masked ID (last4) and hashed ID number.
- `kyc_verification_events` keeps an audit/history trail.
- Tiered limits:
  - Tier 0 (unverified): no disbursements
  - Tier 1 (NIN verified): 500,000 NGN daily / 200,000 NGN single
  - Tier 2 (BVN verified): 5,000,000 NGN daily / 2,000,000 NGN single
- Disbursement paths (split execution) require verified KYC.

## Security

- Argon2id password hashing
- JWT access + refresh tokens; refresh tokens hashed in DB; rotation on refresh
- Auth middleware for protected routes
- Rate limiting middleware (in-memory token bucket per IP)
- CORS configured via env
- Request ID middleware and structured logging
- Paystack webhook signature verification
- Input validation and safe JSON decoding (size limits, unknown fields rejected)
- No secrets in code; env-only config

## Background jobs

- **Split scheduler**: periodic job checks active rules with daily/weekly/monthly frequency and executes an idempotent scheduled split per period (uses available main wallet balance).
- **Transfer retry/reconcile worker**: lightweight periodic ticker (placeholder for reconciliation expansion). Transfer status is primarily reconciled via Paystack webhooks; failed initiations are reversed immediately.

## Known limitations / production next steps

- Add full integration tests using a real Postgres test instance (Testcontainers) and mocked Paystack/Dojah HTTP servers.
- Add admin/reconciliation endpoints and a stronger transfer polling reconciler.
- Add per-user/per-route rate limits and distributed rate limiting (Redis) for multi-instance deployments.
- Implement Paystack DVA creation when account supports it in test mode.
- Add pagination totals/cursors and more granular audit events.
- Add money-moving limits enforcement at execution time (tier daily/single caps) with rolling-window accounting.
