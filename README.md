# PaySplit

PaySplit is a Go backend for automated salary splitting. When a user receives income (via Paystack test payments), PaySplit records the deposit in a double-entry ledger, evaluates the user's split rules, allocates funds to savings wallets or beneficiaries, and initiates Paystack transfers (test mode) for beneficiary disbursements.

This repository implements the PaySplit Talent Nation Backend Engineer assessment as a working, testable API.

## Demo video

Watch the PaySplit project walkthrough on Loom:

**[▶ Watch the PaySplit demo](https://www.loom.com/share/7964de5c341c484f91221e9182d790bd)**

The walkthrough complements the API reference, Postman collection, and demo flow documented below.

## What’s implemented

- **Auth**: register/login, Argon2id password hashing, JWT access + refresh tokens, refresh rotation, logout (session revocation), forgot/reset password, email verification.
- **KYC (Bytid)**: NIN/BVN lookup, hosted verification sessions with liveness + face match, signed webhooks, verification status/history, and enforced tier-based single-transfer and rolling 24-hour disbursement limits.
- **Wallets**: main + savings wallets, ledger-derived balances, wallet transaction history, and rename/freeze/reactivate/close lifecycle controls.
- **Beneficiaries**: CRUD, bank account resolution via Paystack, transfer recipient creation (Paystack).
- **Split rules**: monthly percentage/fixed/savings rules, deterministic priority, one rule per beneficiary/savings wallet, ownership validation, preview, and all-or-nothing insufficient-balance handling. Percentage rules use the original salary amount as their base.
- **Split execution**: manual execution with mandatory idempotency keys and automatic execution after verified Paystack test-mode pay-ins. Expected payday is informational and never triggers an allocation by itself.
- **Financial ledger**: double-entry ledger entries, immutable ledger entries, balanced postings, unique references, pending/success/failed statuses, and reversals only after definitive provider rejection or confirmed failure.
- **Paystack (test mode)**: transaction initialize/verify, webhook signature verification, transfer recipient creation, transfers, transfer status updates via webhooks.
- **Notifications**: in-app + transactional email notifications (Brevo/SMTP/Resend/noop), authenticated inbox listing, and read/unread controls. Best-effort delivery never interrupts financial transactions.
- **Admin API**: database-authorised admin access, overview metrics, searchable/paginated user list, masked salary-account details, salary pay-in history, admin profile/password management, and admin-initiated sandbox pay-ins (`/admin/payins`) that run through the same webhook and split path as a customer salary.
- **Salary profile**: expected payday management and a salary-account status endpoint. Account details are shown only once a provider confirms them. If Paystack Dedicated Virtual Accounts are not enabled for the test integration, an optional, clearly labelled **simulated sandbox account** can be enabled with `SANDBOX_SIMULATED_SALARY_ACCOUNT=true` (off by default, test keys only). It is flagged `simulated: true` in the API and stored with provider `sandbox_simulated`; funds reach it only through the admin sandbox pay-in.
- **Security**: input validation, auth middleware, rate limiting, CORS, request IDs, safe errors, webhook signature verification, SQL parameterization (pgx).
- **Docs**: OpenAPI spec, Postman collection, design/tool-choice docs, curl examples.



### Disbursement safety rules

- Tier 1 permits up to **₦200,000 per transfer** and **₦500,000 over a rolling 24-hour window**.
- Tier 2 permits up to **₦2,000,000 per transfer** and **₦5,000,000 over a rolling 24-hour window**.
- Pending, processing, and successful transfers count toward the rolling daily limit; failed/reversed transfers do not.
- Unverified users may still receive savings-wallet allocations. Beneficiary rules are recorded as skipped until KYC is verified.
- A transfer request with an ambiguous outcome is never automatically refunded or re-submitted. The original Paystack reference is reconciled first.

## Tech stack

- **Go 1.25+**
- **PostgreSQL** (persistent store)
- **pgx/pgxpool** (DB driver/pool)
- **Chi** (HTTP router)
- **JWT** (golang-jwt/jwt/v5)
- **Argon2id** (password hashing)
- **Paystack test API** (payments/transfers)
- **Bytid API** (KYC: NIN/BVN, liveness, face match, hosted verification)
- **Go test** (unit tests)

See [docs/TOOLS.md](docs/TOOLS.md) for the rationale behind each choice.

## Project structure

```
cmd/api/                 # application entrypoint + background jobs
internal/
  auth/                  # auth models, JWT, service, handlers, middleware
  beneficiary/           # beneficiary CRUD + Paystack bank resolve/recipient
  config/                # env config loading/validation
  crypto/                # Argon2id hashing, token hashing
  db/                    # pgx pool + migration runner
  db/migrations/         # SQL migrations
  email/                 # email sender (noop/smtp/resend/brevo)
  httpx/                 # router, middleware, responses, validation
  kyc/                   # Bytid client, KYC service, hosted sessions, webhook handler
  ledger/                # double-entry ledger service
  money/                 # kobo money helpers
  notify/                # notification persistence + sending
  payments/              # Paystack client, webhooks, payment handlers
  splitter/              # split rule engine, runner, handlers
  transactions/          # transaction history/receipt/statement handlers
  wallet/                # wallet service/handlers
api/                     # OpenAPI + Postman
docs/                    # design, tools, curl examples
scripts/                 # migration helper
```

## Setup

### Prerequisites

- Go 1.25+ (see `go.mod`)
- PostgreSQL 14+ (local or hosted)
- (Optional) `psql` CLI for running migrations manually

### 1. Configure environment

```bash
cp .env.example .env
```

Edit `.env` and set at least:

- `DATABASE_URL` (PostgreSQL connection string)
- `JWT_SECRET` (min 32 chars)

For real sandbox integrations also set:

- `PAYSTACK_SECRET_KEY` (Paystack **test** secret key, starts with `sk_test_...`)
- `BYTID_API_KEY` (Bytid sandbox key, starts with `uvk_test_`) and `BYTID_WEBHOOK_SECRET` (the `whsec_...` signing secret of your Bytid webhook endpoint)

> **Never** use Paystack live keys. This project is designed for sandbox/test mode only.

### 2. Create database

```bash
createdb paysplit
# or using psql:
# psql -c 'CREATE DATABASE paysplit;'
```

Set `DATABASE_URL`, for example:

```
DATABASE_URL=postgres://postgres:postgres@localhost:5432/paysplit?sslmode=disable
```

### 3. Run migrations

Migrations run automatically on API startup. You can also run them manually:

```bash
make migrate
# or
./scripts/migrate.sh
```

### 4. Run the API

```bash
make run
# or
go run ./cmd/api
```

The server listens on `PORT` (default `8080`).

Health check:

```bash
curl http://localhost:8080/health
```

## API documentation

- OpenAPI spec: [`api/openapi.yaml`](api/openapi.yaml)
- Postman collection: [`api/postman_collection.json`](api/postman_collection.json)
- Curl examples: [`docs/CURL_EXAMPLES.md`](docs/CURL_EXAMPLES.md)

Base URL (local): `http://localhost:8080/api/v1`

### Core flow (happy path)

1. **Register** → creates user and default wallets (main + savings).
2. **Login** → get access/refresh tokens.
3. **Complete KYC** (Bytid hosted verification or supported ID lookup) → required before beneficiary disbursements.
4. **Request a salary account** with `POST /salary/account/provision` and explicit consent. The endpoint requires verified adult eligibility and a Paystack account with DVA access.
5. **Add beneficiaries** (bank account resolved via Paystack when configured).
6. **Create monthly split rules** (percentage/fixed/savings) and preview an allocation.
7. **Receive a confirmed payment into the dedicated salary account** → Paystack's signed `charge.success` event is verified, matched to the receiving account number, recorded as a salary pay-in, and triggers the split engine.
8. **Run Now** when needed via `/splits/execute`, using an idempotency key that is reused for retries.
9. **View transactions, receipts, CSV/PDF statements and notifications**.

A generic Paystack one-time wallet pay-in is recorded as a wallet deposit; it is not classified as salary and does not automatically trigger salary split rules.

## Sandbox credentials & notes

### Paystack (test mode, required for real payment flows)

You can use your existing Paystack test credentials via environment variables (no live keys).

1. Create/login to your Paystack account and switch to **Test mode**.
2. In Paystack Dashboard, go to **Settings → API Keys & Webhooks**.
3. Copy your **Test Secret Key** (`sk_test_...`).
4. Set in `.env`:
   - `PAYSTACK_SECRET_KEY=sk_test_...`
   - `PAYSTACK_BASE_URL=https://api.paystack.co` (default)
   - `PAYSTACK_WEBHOOK_SECRET=` (optional; if empty, the app verifies webhook signatures using `PAYSTACK_SECRET_KEY`)
5. Configure webhook URL (test): `POST {APP_BASE_URL}/api/v1/webhooks/paystack`
   - Paystack signs webhooks with HMAC SHA512. The app verifies `X-Paystack-Signature` and also verifies the transaction with Paystack before crediting.

**Safety/behavior:**
- **Never use live credentials.** The app rejects keys starting with `sk_live_`.
- Transfers require Paystack test transfers to be enabled/funded on your account. Definitive Paystack request rejections can be reversed; network errors, timeouts, rate limits, conflicts, and server errors remain `processing` with funds reserved until the reconciliation worker verifies the original reference. The worker never initiates a second transfer.
- The Paystack integration supports one-time test-mode pay-ins and verified webhooks, plus a customer-linked DVA provisioning request. DVA creation is provider/account dependent: Paystack documents availability for businesses that have completed its go-live process, and test accounts use `test-bank`. The endpoint reports pending/failed rather than inventing account details when Paystack does not confirm assignment. Provider requests left in an uncertain state require manual provider-side reconciliation; they are not automatically resubmitted.

### Bytid (KYC: NIN/BVN, liveness, face match)

KYC uses the real [Bytid API](https://www.bytid.com/docs) (`https://api.bytid.com/v1`). Nothing is simulated: a user is marked verified **only** when Bytid's own API response confirms it. With no key configured, KYC reports "not configured" and users stay unverified.

**1. Get credentials**
1. Sign up at https://www.bytid.com/sign-up. A free sandbox key (`uvk_test_...`) is created for you; sandbox calls never touch real registries and are free.
2. In the dashboard open **API keys** and copy the key into `BYTID_API_KEY`. If you restrict the key's scopes, it needs `identity` (lookups), `kyc` (hosted verification) and `liveness`/`read` as used. If you set an IP allowlist, allow your server's addresses.
3. Going live is a key swap (`uvk_live_...`): live access must be approved by Bytid (`live_not_enabled` otherwise) and live checks are paid from a prepaid wallet (`insufficient_balance` when empty).

**2. Register the webhook**
1. In the Bytid dashboard open **Webhooks** and add an HTTPS endpoint (sandbox and live have separate endpoints):
   `https://<your-host>/api/v1/webhooks/bytid`
2. Copy the endpoint's signing secret (`whsec_...`) into `BYTID_WEBHOOK_SECRET`.
3. Locally, expose your server with a tunnel (e.g. `ngrok http 8080`) and register the tunnel URL. Use the dashboard's **test** button: PaySplit answers `200 {"status":"ignored"}` for `webhook.test` once the signature checks out, which confirms the secret is right.
4. Webhooks are an optimisation. If one is delayed or lost, `GET /kyc/sessions/{id}` asks Bytid for the current state, so users still get their result.

**3. Environment variables**

| Variable | Purpose |
|---|---|
| `BYTID_API_KEY` | API key (`uvk_test_...` sandbox, `uvk_live_...` live). Server-side only. |
| `BYTID_BASE_URL` | Defaults to `https://api.bytid.com/v1`. |
| `BYTID_WEBHOOK_SECRET` | Signing secret (`whsec_...`). Without it every webhook is rejected. |
| `BYTID_REDIRECT_URL` | Optional https URL the customer returns to after the hosted flow. |
| `BYTID_REQUIRE_NAME_MATCH` | Optional. Compare the name on the verified ID with the account name. Defaults to on for live keys, off for sandbox keys (all sandbox identities are "ADAEZE TEST OKAFOR"). |

**4. How KYC works**

| Path | Endpoint | Result |
|---|---|---|
| ID lookup | `POST /kyc/verify` (Bytid `POST /identity/nin` or `/identity/bvn`) | Tier 1 when Bytid finds the ID and confirms the supplied first and last name (and date of birth, if sent). |
| Hosted verification | `POST /kyc/sessions` → user opens `verification_url` → `GET /kyc/sessions/{id}` (Bytid `POST /kyc/requests`) | Tier 2 when the customer's ID is found, a live selfie passes liveness and matches the ID photo. |

Hosted flow: PaySplit creates the Bytid verification link and stores the session (one open session per user, so repeated calls never create or pay for a second one) → the user completes it on Bytid's page → Bytid sends `kyc.completed` and/or the app polls the session → PaySplit validates the signature, **fetches the result from Bytid's API with its own key**, re-checks every claim (ID verified, face matched, liveness passed) and only then writes the verification and grants the tier.

Sandbox test IDs: an `id_number` ending in `00` is not found, `99` simulates a registry outage, `98` is verified but the face does not match, anything else is verified (identity: ADAEZE TEST OKAFOR, born 1990-01-15). The hosted page's sandbox flow is described in the Bytid docs.

**5. Security properties**
- Webhooks must carry a valid `Bytid-Signature` (HMAC-SHA256 of `"<t>.<raw body>"`, replay window 5 minutes); anything else gets `401` and is not stored or processed.
- Events are stored in `webhook_events` (`provider='bytid'`) with a unique event id: duplicates are acknowledged and ignored, failed events are retried by Bytid (we answer 5xx), out-of-order events cannot change a finished session.
- A failed or rejected attempt can never downgrade an existing verification.
- Raw NIN/BVN numbers are never stored by the hosted flow (Bytid collects them); the lookup flow stores only the last 4 digits. Bytid-created records keep no ID hash. Sessions store the masked number Bytid returns and non-identifying metadata (no names, no images).
- A session's `verification_url` is only returned to its owner while the session is pending, and is deleted when the session ends.

**6. Limitations**
- Standalone liveness sessions, standalone face match with an uploaded selfie, document checks, AML screening, driver's licence / voter's card / passport lookups and BVN iGree are available in the Bytid API but are not exposed by PaySplit. The hosted flow already performs liveness and face match, and avoids PaySplit handling selfie images.
- Bytid's documentation does not spell out the exact `data` of the `kyc.completed` event, so PaySplit reads only `id`/`reference` from it and takes everything else from `GET /kyc/requests/{id}`.
- Tier policy: lookup = tier 1, face-matched hosted verification = tier 2 (previously NIN = 1, BVN = 2). Existing records are untouched.
- Rejected sandbox/live checks cost nothing except BVN/NIN "not found" lookups (a flat ₦50 each in live mode, per Bytid).

### Email (Brevo / SMTP / Resend)

Transactional emails are supported and sent as best-effort (email failures are logged and **never interrupt financial transactions**).

Supported providers:
- `brevo` (Brevo API: `POST /v3/smtp/email`, authenticated with `api-key` header)
- `smtp`
- `resend`
- `noop` (default; records in-app notifications, no external email)

**Brevo setup (recommended when you have a Brevo account):**
1. Create/login to Brevo: https://app.brevo.com/
2. Create an API key: https://app.brevo.com/settings/keys/api
3. Set in `.env`:
   - `EMAIL_PROVIDER=brevo`
   - `BREVO_API_KEY=your_brevo_api_key`
   - `BREVO_BASE_URL=https://api.brevo.com`
   - `EMAIL_FROM=PaySplit <no-reply@yourdomain.com>` (sender must be valid for your Brevo account)

The app sends transactional emails for:
- Registration confirmation
- Email verification
- Password reset
- Successful payment notifications
- Completed split notifications
- Failed transfer notifications
- KYC status notifications

## Testing

Run the checks from the repository root:

```bash
# Confirm all Go files are formatted (prints files that need formatting)
gofmt -l .

# Static analysis and unit tests
go vet ./...
go test -race ./...

# Compile the API
go build ./cmd/api

# Full local integration flow (requires PostgreSQL, psql, and Python 3)
make e2e
```

`make e2e` starts the API against a throwaway PostgreSQL database and a fake Paystack server. It does not call real payment providers or move real money. See `docs/BUILD_VERIFICATION.md` for the verification status and `docs/DEMO_SCRIPT.md` for the walkthrough sequence.

The unit tests cover money parsing/rounding, crypto password hashing/token hashing, JWT generation/validation, webhook signature verification, and split allocation engine correctness (including rounding, priority, and no-over-allocation invariants). The GitHub Actions workflow also runs formatting, vet, race tests, a build, and the end-to-end checks.

## Deployment (Render)

A `render.yaml` is provided.

### Render setup

1. Create a new **Web Service** from this repo.
2. Set environment:
   - `DATABASE_URL` (Render PostgreSQL connection string)
   - `JWT_SECRET`
   - `PAYSTACK_SECRET_KEY` (test)
   - `PAYSTACK_WEBHOOK_SECRET` (optional)
   - `BYTID_API_KEY`, `BYTID_WEBHOOK_SECRET` (and optionally `BYTID_BASE_URL`, `BYTID_REDIRECT_URL`)
   - `APP_BASE_URL` (your Render URL)
3. Render builds from the included `Dockerfile` (`render.yaml` sets `env: docker`), so no separate build or start command is needed.
4. After the first deploy, register the webhooks: `POST {APP_BASE_URL}/api/v1/webhooks/paystack` (Paystack) and `POST {APP_BASE_URL}/api/v1/webhooks/bytid` (Bytid).

The app listens on the `PORT` env var provided by Render and exposes `GET /health`.

**Live API:** https://paysplit-api-j4o1.onrender.com

- Health: https://paysplit-api-j4o1.onrender.com/health
- Base URL: https://paysplit-api-j4o1.onrender.com/api/v1

Render's free tier sleeps after inactivity, so the first request can take about a minute to respond.

## Security notes

- Passwords hashed with Argon2id.
- JWT access tokens are short-lived; refresh tokens are stored hashed server-side and rotated.
- Webhook signatures verified (Paystack HMAC SHA512).
- No secrets hardcoded; all credentials via env vars.
- SQL uses parameterized queries.
- Ledger entries are immutable (DB triggers) and all money is stored as integer kobo.

## License

Assessment project.


## PaySplit v1 financial behavior

- Automatic splitting is event-driven by design: a confirmed salary pay-in (signed Paystack webhook) triggers the split for that pay cycle, and a unique pay-in reference plus a per-pay-in split-run key prevent a second run. There is deliberately no clock-based scheduler, because the PRD forbids splitting merely because the expected payday arrived. A background worker re-attempts splits for confirmed salary pay-ins that have no split run yet (missed-run recovery).
- Split rules are monthly only. Expected payday is stored as informational profile data and never triggers an allocation on its own.
- A confirmed pay-in to the user's active dedicated salary account is the automatic split trigger. Generic one-time wallet deposits are recorded but are not classified as salary.
- Percentage rules are calculated from the original confirmed salary amount, not the balance remaining after earlier rules.
- Fixed and percentage allocations are all-or-nothing. An unaffordable rule is skipped and its requested amount/reason is stored in the split run; later priority rules may still be considered if funds remain.
- Unallocated remainder stays in the main wallet. The app does not automatically allocate the remainder.
- Wallet targets do not lock funds. Manual external wallet funding and direct external wallet withdrawals are not part of v1.
- Wallet-to-salary-account movement is not exposed unless a provider explicitly supports it and a separate implementation is verified.

## Additional API routes added in this build

All routes below are under `/api/v1` and require a Bearer access token unless noted.

| Route | Purpose |
|---|---|
| `GET /salary/account` | Expected payday and masked salary-account provisioning status |
| `POST /salary/account/provision` | Request a Paystack DVA with `{"consent":true}`; requires verified adult KYC, DOB, phone, explicit consent and provider eligibility |
| `PUT /salary/expected-payday` | Set or clear expected payday (1–31); informational only |
| `GET /notifications` | List in-app notifications |
| `POST /notifications/{id}/read` | Mark one notification as read |
| `POST /notifications/read-all` | Mark all notifications as read |
| `PATCH /wallets/{id}` | Rename, freeze, reactivate, or safely close a wallet |
| `GET /admin/overview` | Admin metrics |
| `GET /admin/users?q=&limit=&offset=` | Search and paginate users |
| `GET /admin/users/{id}` | User details with masked salary account |
| `GET /admin/salary-payins` | Salary pay-in history |
| `POST /admin/payins` | Start an admin sandbox salary pay-in for a verified user with an active salary account (send an `Idempotency-Key` header). Returns a Paystack test checkout URL; the pay-in is confirmed only by the signed webhook |
| `GET /admin/payins`, `GET /admin/payins/{id}` | List and inspect admin pay-in runs and their split outcome |
| `GET /admin/me`, `PATCH /admin/me` | Admin profile |
| `POST /auth/change-password` | Change password (revokes refresh sessions) |

Admin access is checked against `users.is_admin` on every request. To promote an existing account, edit the email in `scripts/bootstrap_admin.sql`, then run it against the production database through your trusted database console. Never expose the SQL script or grant admin access to an untrusted account. The admin signs in through the regular login endpoint and uses the resulting access token.

Manual `POST /splits/execute` requests must include an `idempotency_key` in the JSON body or an `Idempotency-Key` HTTP header. Clients must reuse the same key when retrying the same request.

## Deployment with Docker

The repository includes a multi-stage `Dockerfile` and a Render Docker service definition. Configure all secrets as platform environment variables; do not upload `.env`. In production, set `APP_BASE_URL` to HTTPS and `CORS_ALLOWED_ORIGINS` to the exact frontend origin(s), comma-separated. Wildcard CORS is rejected in production.

## Assessment implementation boundaries

This repository is a backend implementation and does not include a frontend or Figma deliverable. The following provider-dependent/unfinished items must be completed and verified before real-money production use:

- Production DVA account eligibility/approval and operational reconciliation of provider requests that remain pending after a timeout.
- Admin-initiated salary pay-ins (`POST /admin/payins`) use Paystack test-mode initialisation and are confirmed only by the signed provider webhook. They require a verified user with an active salary account.
- Provider-backed transfer reconciliation is implemented as status verification only; automatic resubmission is intentionally not performed when the provider outcome is uncertain.
- External KYC/payment provider credentials, account eligibility, webhook registration, sandbox end-to-end tests, production security review, and operational monitoring.

No live-money credentials should be configured in this assessment build. Use provider sandbox credentials only.

## Known gaps versus the PRD

Not yet implemented: wallet category, optional target amount and description; beneficiary categories; user-facing rule status (Draft/Paused) and a priority cap of 10; separate first and last name (the API uses `full_name`); wallet-to-salary-account movement (FR-11, provider-dependent); user data export and account closure; enforcing email verification before financial actions; external error tracking. See `docs/PRODUCTION_READINESS.md`.