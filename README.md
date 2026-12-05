# PaySplit

PaySplit is a Go backend for automated salary splitting. When a user receives income (via Paystack test payments), PaySplit records the deposit in a double-entry ledger, evaluates the user's split rules, allocates funds to savings wallets or beneficiaries, and initiates Paystack transfers (test mode) for beneficiary disbursements.

This repository implements the PaySplit Talent Nation Backend Engineer assessment as a working, testable API.

## What’s implemented

- **Auth**: register/login, Argon2id password hashing, JWT access + refresh tokens, refresh rotation, logout (session revocation), forgot/reset password, email verification.
- **KYC (Dojah sandbox)**: NIN/BVN verification via real Dojah API calls, verification status/history, tiered transaction limits, disbursement blocking when not verified.
- **Wallets**: main + savings wallets, balances derived from ledger, wallet transaction history/statements.
- **Beneficiaries**: CRUD, bank account resolution via Paystack, transfer recipient creation (Paystack).
- **Split rules**: percentage/fixed/savings rules, priority, active toggle, pay-cycle frequency, preview endpoint, validation (no over-allocation).
- **Split execution**: manual execution endpoint, automatic execution on confirmed Paystack deposit webhook, scheduled pay-cycle runner (daily/weekly/monthly), idempotent runs.
- **Financial ledger**: double-entry ledger entries, immutable ledger entries, balanced postings, unique references, pending/success/failed statuses, reversal on failed transfers.
- **Paystack (test mode)**: transaction initialize/verify, webhook signature verification, transfer recipient creation, transfers, transfer status updates via webhooks.
- **Notifications**: in-app + transactional email notifications (Brevo/SMTP/Resend/noop). Best-effort delivery: email failures never interrupt financial transactions.
- **Security**: input validation, auth middleware, rate limiting, CORS, request IDs, safe errors, webhook signature verification, SQL parameterization (pgx).
- **Docs**: OpenAPI spec, Postman collection, design/tool-choice docs, curl examples.

## Tech stack

- **Go 1.22+**
- **PostgreSQL** (persistent store)
- **pgx/pgxpool** (DB driver/pool)
- **Chi** (HTTP router)
- **JWT** (golang-jwt/jwt/v5)
- **Argon2id** (password hashing)
- **Paystack test API** (payments/transfers)
- **Dojah sandbox API** (KYC)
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
  email/                 # email sender (noop/smtp/resend)
  httpx/                 # router, middleware, responses, validation
  kyc/                   # Dojah client + KYC service/handlers
  ledger/                # double-entry ledger service
  money/                 # kobo money helpers
  notify/                # notification persistence + sending
  payments/              # Paystack client, webhooks, payment handlers
  splitter/              # split rule engine, runner, scheduler, handlers
  transactions/          # transaction history/receipt/statement handlers
  wallet/                # wallet service/handlers
api/                     # OpenAPI + Postman
docs/                    # design, tools, curl examples
scripts/                 # migration helper
```

## Setup

### Prerequisites

- Go 1.22+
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
- `DOJAH_APP_ID` and `DOJAH_SECRET_KEY` (Dojah sandbox credentials)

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
3. **Complete KYC** (Dojah sandbox) → required before beneficiary disbursements.
4. **Add beneficiaries** (bank account resolved via Paystack when configured).
5. **Create split rules** (percentage/fixed/savings).
6. **Preview split** for an amount.
7. **Fund wallet** via Paystack initialize + Paystack webhook (or simulate in test by calling webhook with a valid signature).
8. **Automatic split** runs on confirmed deposit webhook; or trigger manually via `/splits/execute`.
9. **View transactions/receipts/statements**.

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
- Transfers require Paystack test transfers to be enabled/funded on your account. If a transfer fails, the transfer is marked failed and reserved funds are reversed in-ledger (no silent money loss).
- DVA is account-dependent; this implementation uses Paystack initialize + verified webhook confirmation as the reliable sandbox funding path (no fake collection).

### Dojah (sandbox, required for real KYC verification)

The Dojah integration is implemented as a real API integration (no simulation). If you don't have credentials yet, keep the config empty and KYC will remain unverified.

**How to obtain Dojah sandbox credentials:**
1. Create an account at https://dojah.io/
2. Complete onboarding and open the Dojah dashboard.
3. Locate your sandbox API credentials (App ID and Secret/Private Key) in the dashboard developer/API credentials section.
4. Copy the sandbox values into `.env`:
   - `DOJAH_APP_ID=...`
   - `DOJAH_SECRET_KEY=...`
   - `DOJAH_BASE_URL=https://api.dojah.io` (default)
5. Use Dojah sandbox test identity numbers from the Dojah docs/dashboard for verification requests.

**Important KYC behavior (no simulation):**
- The API makes real Dojah sandbox calls for NIN/BVN verification.
- If Dojah credentials are missing, verification fails with a clear configuration error and the user remains **unverified**.
- Users are marked verified **only** when the provider confirms identity (match).
- Disbursements/split executions that send money to beneficiaries are blocked unless the user is verified (tiered limits apply).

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

Run unit tests:

```bash
go test ./...
```

Run vet:

```bash
go vet ./...
```

Format:

```bash
gofmt -w .
```

The included tests cover money parsing/rounding, crypto password hashing/token hashing, JWT generation/validation, webhook signature verification, and split allocation engine correctness (including rounding, priority, and no-over-allocation invariants).

## Deployment (Render)

A `render.yaml` is provided.

### Render setup

1. Create a new **Web Service** from this repo.
2. Set environment:
   - `DATABASE_URL` (Render PostgreSQL connection string)
   - `JWT_SECRET`
   - `PAYSTACK_SECRET_KEY` (test)
   - `PAYSTACK_WEBHOOK_SECRET` (optional)
   - `DOJAH_APP_ID`, `DOJAH_SECRET_KEY`
   - `APP_BASE_URL` (your Render URL)
3. Build command: `go build -o bin/paysplit ./cmd/api`
4. Start command: `./bin/paysplit`

The app listens on the `PORT` env var provided by Render and exposes `GET /health`.

**Note:** I cannot deploy to your Render account or verify a live URL without your credentials/access. The configuration is ready; deploy and then test `/health` and the auth flow.

## Security notes

- Passwords hashed with Argon2id.
- JWT access tokens are short-lived; refresh tokens are stored hashed server-side and rotated.
- Webhook signatures verified (Paystack HMAC SHA512).
- No secrets hardcoded; all credentials via env vars.
- SQL uses parameterized queries.
- Ledger entries are immutable (DB triggers) and all money is stored as integer kobo.

## License

Assessment project.
