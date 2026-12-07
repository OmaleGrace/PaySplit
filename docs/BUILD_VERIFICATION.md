# Build verification

## Current archive review status

The automated Go checks have **not been re-run successfully against this packaged archive** in the review environment.

This repository's `go.mod` declares Go 1.25.0 and toolchain Go 1.27.4. The review environment only has Go 1.23.2, and automatic toolchain download was blocked by unavailable network access. Therefore, no new `go test`, race-test, vet, build, or end-to-end pass is claimed for this archive.

Run the following from the repository root in GitHub Codespaces or CI with the Go toolchain declared in `go.mod`:

```bash
gofmt -l .
go vet ./...
go test -race ./...
go build ./cmd/api
make e2e
```

The end-to-end test additionally requires Python 3, `psql`, and a reachable PostgreSQL server. It uses a fake Paystack server and does not make real provider calls.

## Previously recorded verification

An earlier verification record reported that the API passed unit tests, vet, build, migration application, and the local end-to-end flow against PostgreSQL 16 and a fake Paystack server. That earlier result is historical and has **not** been independently reproduced against this archive during the current review.

The end-to-end scenario is intended to cover registration, KYC-backed salary account setup, split rules, an admin sandbox pay-in, signed and duplicate webhooks, a single split run, transfer idempotency, balanced ledger entries, authorization, tenant isolation, statements, and admin read endpoints.

## Known limits of verification

- Real Paystack and Bytid sandbox calls require credentials and were not performed as part of this archive review.
- Docker image build and Render deployment were not re-run as part of this archive review.
- Load testing and a production security review remain separate tasks.
