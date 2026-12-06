# Build verification record

Verified in a sandbox with Go 1.22.2 and PostgreSQL 16:

- `gofmt -l`, `go vet ./...`, `go build ./...`, `go test ./...`: clean.
- All 10 migrations apply to an empty PostgreSQL 16 database.
- `python3 scripts/e2e_local.py` (also `make e2e`): all checks pass. It drives the compiled API against a real PostgreSQL and a fake Paystack: register, KYC-verified user with salary account, four split rules (10% / 100,000 / 50,000 / 200,000 of a 600,000 salary), admin pay-in, signed webhook (bad signature rejected, duplicate delivery ignored), exactly one split run, each beneficiary paid exactly once, every ledger transaction balanced, the remainder left in the salary account, plus authorization, isolation, statements and admin read endpoints.

Defects found and fixed by this verification (they only appear against a real PostgreSQL):

1. `split_runs` status updates used one parameter as both an enum and text, so every split transaction rolled back.
2. Every audit-log insert failed (text written into a UUID column), so the audit trail was empty.
3. Admin queries could not scan enum columns and emitted UUIDs as byte arrays.

Not verified here: real Paystack/Bytid sandbox calls (no credentials), Docker image build, the Render deployment, load tests. Dependencies were fetched via GitHub mirrors in the sandbox; run `go mod verify` and `go test ./...` once in your own environment.
