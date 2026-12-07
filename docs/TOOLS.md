# Tool Choices (Compulsory)

This document explains the technology and library choices for the PaySplit backend.

## Language: Go 1.25+

**Why:** Go is well-suited for financial backends: strong typing, explicit error handling, good performance, easy concurrency control, and simple deployment as a single static binary. The standard library is robust for HTTP, crypto, and testing.

## HTTP Router: Chi (`github.com/go-chi/chi/v5`)

**Why:** Chi is lightweight, idiomatic, and compatible with `net/http`. It provides clean route grouping/middleware composition without the heavier abstraction of full frameworks. This keeps the codebase transparent and easy to audit (important for financial systems).

## Database: PostgreSQL

**Why:** PostgreSQL provides ACID transactions, row-level locking (`FOR UPDATE`), constraints, JSONB, and strong consistency guarantees required for wallet balances, ledger integrity, idempotency, and reconciliation.

## DB Driver: pgx (`github.com/jackc/pgx/v5`)

**Why:** `pgx` is the most mature, performant PostgreSQL driver for Go. It supports connection pooling (`pgxpool`), native types, context-aware queries, and safe parameterized queries.

## Migrations: SQL migrations + lightweight Go runner

**Why:** Plain SQL migrations are transparent and portable. The app includes a small idempotent migration runner (`internal/db/migrate.go`) that applies `*.sql` files in order and records them in `schema_migrations`. This works in environments without external migration CLIs (e.g., simple Render deploys).

## Authentication: JWT access + refresh tokens (`github.com/golang-jwt/jwt/v5`)

**Why:** JWT access tokens provide stateless auth for API clients. Refresh tokens are stored server-side (hashed) to support logout/revocation and rotation. This balances scalability and security.

## Password Hashing: Argon2id (`golang.org/x/crypto/argon2`)

**Why:** Argon2id is a modern, memory-hard password hashing algorithm recommended over bcrypt for new systems. It resists GPU/ASIC brute-force attacks better when configured properly.

## Payments: Paystack Test API

**Why:** Paystack is a practical Nigerian payment provider with good APIs for collections and transfers. The implementation uses real Paystack sandbox/test endpoints (no fake payment logic). Webhook signatures are verified using HMAC SHA512.

## KYC: Bytid API

**Why:** Bytid provides Nigerian NIN/BVN verification, liveness detection and face matching behind one response shape, a free sandbox, hosted verification links (no camera UI to build) and signed webhooks. PaySplit makes real Bytid calls, stores verification status/history, and never marks a user verified without a provider-confirmed result fetched from Bytid's API.

## Email: Pluggable sender (noop/SMTP/Resend/Brevo)

**Why:** Transactional notifications must not break financial flows. A small interface supports:
- `noop` for local dev/tests (no external dependency)
- `smtp` for standard SMTP providers
- `resend` for simple API-based delivery
- `brevo` for Brevo transactional email via the official API (`POST /v3/smtp/email`, `api-key` auth)

This keeps the system deployable in sandbox environments while supporting real delivery when configured. Email send failures are logged and never fail money-moving operations.

## Config: Environment variables (`github.com/joho/godotenv`)

**Why:** Secrets and environment-specific config must not be hardcoded. `godotenv` supports local `.env` loading while production uses real environment variables.

## IDs: UUID (`github.com/google/uuid`)

**Why:** UUIDs are safe to expose in APIs (no enumeration), easy to generate across services, and suitable for distributed systems.

## Logging: `log/slog` (standard library)

**Why:** Structured logs are essential for auditing and debugging. `slog` is built into the Go standard library, avoiding extra dependencies.

## Testing: Go `testing` package

**Why:** Standard, fast, and integrates with CI. Unit tests cover critical logic (money, crypto, JWT, webhook signatures, split engine). Financial and concurrency-sensitive paths are designed for integration testing with a real Postgres test DB.

## Deployment: Render + PostgreSQL

**Why:** Render provides simple Go deployment and managed Postgres. The app is configured to listen on `PORT`, expose `/health`, and run migrations on startup.

## Money representation: integer kobo (`int64`)

**Why:** Floating point causes rounding errors. All money is stored and calculated as integer minor units (kobo) to ensure exact arithmetic and reconciliation.
