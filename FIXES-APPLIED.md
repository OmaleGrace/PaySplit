# PaySplit review fixes in this archive

## Applied

1. **Ambiguous Paystack transfer outcomes remain reserved and processing.**
   - Paystack HTTP errors retain their HTTP status in `payments.APIError`.
   - Only explicit HTTP 400, 401, 403, and 422 rejections are treated as definitive and eligible for immediate reversal.
   - Timeouts, transport errors, 408, 409, 429, 5xx, and provider responses without a definitive HTTP rejection remain `processing`.
   - The existing reconciliation worker verifies the original transfer reference and does not create a second transfer.
2. **KYC tier limits are enforced in split execution.**
   - Tier 1: ₦200,000 per transfer and ₦500,000 rolling 24-hour total.
   - Tier 2: ₦2,000,000 per transfer and ₦5,000,000 rolling 24-hour total.
   - Pending, processing, and successful transfers count toward usage.
3. **Unverified beneficiary rules no longer abort the entire split.**
   - Beneficiary rules are recorded as skipped with a reason.
   - Eligible savings-wallet rules continue to execute.
4. **Removed unused Dojah client and its tests.** Bytid remains the configured KYC provider.
5. Added focused unit tests for transfer error classification and tier-policy amount calculation.

## Verification limitation

This archive was edited in an environment without outbound network access and without the Go 1.25 toolchain/dependency cache. `gofmt` completed, but `go test ./...` could not run because the Go toolchain and modules could not be downloaded. Run the full test, race, vet, E2E, and `govulncheck` suite in the Codespace before deployment.

## Still outstanding from the review list

These were not represented as completed in this archive and need separate implementation/acceptance tests:
- Enforce email verification before financial actions.
- Add wallet category/target fields and beneficiary categories.
- Complete first/last-name profile fields where not already supported.
- Wallet-to-salary-account movement, if the provider supports it.
- User data export and full account closure workflow.
- Document wallet closure semantics and expose a DELETE alias if required by the API contract.
- Decide whether to enable and operationalize `RunScheduledSplits`; monthly salary splitting currently remains event-driven.
- Add external error tracking (for example Sentry) and alerting.
- Review preview endpoint so it reports tier-limit skips consistently with execution.
