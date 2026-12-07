# PaySplit demo script (target 4 to 5 minutes)

Record with the live API URL. Use Postman (import `api/postman_collection.json`, set `baseUrl` to the live URL) or the curl examples in `docs/CURL_EXAMPLES.md`. Sandbox mode only, no real money.

**Before recording:** deploy, `GET /health` returns OK, Paystack and Bytid webhooks registered, an admin promoted with `scripts/bootstrap_admin.sql`, Brevo/Resend configured so emails arrive, and a dry run completed once. Have the Paystack dashboard (test mode) and the Bytid dashboard open in tabs.

## 0:00 to 0:30 Intro
- Say what PaySplit is and the stack: Go, Chi, PostgreSQL (pgx), Paystack test mode, Bytid KYC, Render.
- Show the repo tree and `docs/DESIGN.md` for ten seconds. Name the key ideas: integer kobo, double-entry immutable ledger, idempotency, webhook reconciliation.

## 0:30 to 1:15 Auth and KYC gate
1. `POST /auth/register`, then show the verification email arriving.
2. `POST /auth/login`, showing access and refresh tokens.
3. Try `POST /splits/execute` while unverified: show the beneficiary rule skipped for KYC (savings rule still works) and a transfer blocked.
4. `POST /kyc/sessions`, open the `verification_url`, complete the Bytid sandbox flow.
5. `GET /kyc/sessions/{id}` shows the verified tier. Mention the signed webhook and that status is fetched from Bytid, never trusted from the client.

## 1:15 to 2:00 Salary account, beneficiaries, rules
1. `GET /salary/account`, then `POST /salary/account/provision` with consent. If using the sandbox simulated account, say clearly that it is labelled as simulated.
2. `PUT /salary/expected-payday`. Say it is informational only and never triggers a split.
3. `POST /beneficiaries` twice (mother, brother). Show the bank account resolved via Paystack.
4. `POST /split-rules` four times: 10 percent, fixed 100,000, fixed 50,000, savings 200,000 with priorities 1 to 4. Show the one-rule-per-destination rejection.
5. `POST /splits/preview` for a 600,000 salary.

## 2:00 to 3:15 Pay-in and split (the core)
1. As admin, `POST /admin/payins` for 600,000 to the user (with an `Idempotency-Key`). Show it pending, not yet successful.
2. Paystack sends the signed `charge.success` webhook. Show the pay-in confirmed and one split run created.
3. `GET` the split run: 60,000 + 100,000 + 50,000 + 200,000 allocated, 190,000 remains in the salary account. Point out percentage is computed from the original salary.
4. Replay the same webhook (`scripts/simulate_payin.sh` or Paystack dashboard resend): show it is ignored and there is still exactly one run.
5. Retry `POST /splits/execute` with the same idempotency key: same run returned, nobody paid twice.

## 3:15 to 4:00 Insufficient funds, ledger, history
1. Create a rule that cannot be afforded, run again: it is recorded as skipped with requested and available amounts, later rules continue, overall status Partially Completed.
2. Show wallet balances derived from the ledger and the transactions list with filters and pagination.
3. Open a transaction receipt, download `/transactions/statement.csv` and `/transactions/statement.pdf`.
4. Show the transfer status moving from processing to successful after the Paystack transfer webhook (or the reconciliation worker).

## 4:00 to 4:40 Notifications, admin, safety
1. `GET /notifications` plus the receipt, split summary and verification emails in the inbox.
2. Admin: `GET /admin/overview`, `/admin/users`, `/admin/payins`. Show a non-admin getting 403.
3. Show `go test -race ./...` and the CI run (including the end-to-end script) passing.

## 4:40 to 5:00 Wrap-up
- Recap the hard parts: money correctness, idempotent transfers, webhook reconciliation, no double-run per pay cycle.
- State the honest gaps: Wallet categories/targets, wallet-to-salary movement, data export and account closure are not done; DVA depends on Paystack account eligibility.
