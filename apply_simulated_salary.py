#!/usr/bin/env python3
"""Adds the labelled sandbox salary-account fallback. Run from the PaySplit repo root. Idempotent."""
import os, re, sys

def edit(path, pairs):
    s = open(path).read()
    for old, new in pairs:
        if new in s:  # already applied
            continue
        if old not in s:
            sys.exit(f"cannot find expected text in {path}:\n{old[:120]}")
        s = s.replace(old, new, 1)
    open(path, "w").write(s)

if os.path.exists("internal/salary/simulated.go"):
    print("already applied"); sys.exit(0)

edit("internal/config/config.go", [
 ("\tCORSAllowedOrigins []string\n",
  "\tCORSAllowedOrigins []string\n\t// When Paystack refuses a dedicated virtual account because the feature is not enabled on a TEST\n\t// integration, create a clearly-labelled simulated collection account instead.\n\tSandboxSimulatedSalaryAccount bool\n"),
 ("\t\tCORSAllowedOrigins: splitCSV(",
  "\t\tSandboxSimulatedSalaryAccount: getBool(\"SANDBOX_SIMULATED_SALARY_ACCOUNT\", false),\n\t\tCORSAllowedOrigins: splitCSV("),
])
m = open("cmd/api/main.go").read()
m = m.replace("salary.NewHandler(pool, paystackClient, cfg.PaystackDVAPreferredBank)",
  "salary.NewHandler(pool, paystackClient, cfg.PaystackDVAPreferredBank).WithSimulatedFallback(cfg.SandboxSimulatedSalaryAccount && strings.HasPrefix(cfg.PaystackSecretKey, \"sk_test_\"))")
if '"strings"' not in m:
    m = m.replace("import (", "import (\n\t\"strings\"", 1)
open("cmd/api/main.go", "w").write(m)

edit("internal/salary/handler.go", [
 ("\tpreferredBank string\n}",
  "\tpreferredBank string\n\tsimulate      bool\n}\n\n// WithSimulatedFallback enables the labelled sandbox fallback (only ever wired with an sk_test_ key).\nfunc (h *Handler) WithSimulatedFallback(on bool) *Handler { h.simulate = on; return h }"),
 ('account = map[string]any{"id": id, "provider": provider, "account_name": accountName, "account_number_masked": masked, "bank_name": bankName, "currency": currency, "status": status}',
  'account = map[string]any{"id": id, "provider": provider, "account_name": accountName, "account_number_masked": masked, "bank_name": bankName, "currency": currency, "status": status}\n\t\tif provider == SimulatedProvider {\n\t\t\taccount["simulated"] = true\n\t\t\taccount["notice"] = SimulatedNotice\n\t\t}'),
 ('''	if state == "failed" {
		_ = tx.Rollback(r.Context())
		httpx.Error(''',
  '''	if state == "failed" {
		_ = tx.Rollback(r.Context())
		var reason string
		_ = h.pool.QueryRow(r.Context(), `SELECT COALESCE(failure_reason,'') FROM salary_account_provisioning WHERE user_id=$1`, uid).Scan(&reason)
		if h.simulate && DVANotAvailable(reason) {
			if err := h.createSimulated(r.Context(), uid, fullName, reason); err != nil {
				httpx.InternalError(w, r, err)
				return
			}
			h.Get(w, r)
			return
		}
		httpx.Error('''),
 ('''		if providerErr != nil {
			_, _ = h.pool.Exec(r.Context(), `UPDATE salary_account_provisioning SET status='failed',step='failed',failure_reason=$2 WHERE user_id=$1`, uid, providerErr.Error())
			httpx.Error(w, r, http.StatusBadGateway, "provider_error", "The provider did not confirm''',
  '''		if providerErr != nil && h.simulate && DVANotAvailable(providerErr.Error()) {
			if err := h.createSimulated(r.Context(), uid, fullName, providerErr.Error()); err != nil {
				httpx.InternalError(w, r, err)
				return
			}
			h.Get(w, r)
			return
		}
		if providerErr != nil {
			_, _ = h.pool.Exec(r.Context(), `UPDATE salary_account_provisioning SET status='failed',step='failed',failure_reason=$2 WHERE user_id=$1`, uid, providerErr.Error())
			httpx.Error(w, r, http.StatusBadGateway, "provider_error", "The provider did not confirm'''),
])

open("internal/salary/simulated.go", "w").write('''package salary

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// SimulatedProvider marks salary accounts created by the sandbox fallback. It is stored in
// salary_accounts.provider so the database, the API and the admin views always show the truth.
const SimulatedProvider = "sandbox_simulated"

const SimulatedNotice = "Simulated sandbox account: Paystack Dedicated Virtual Accounts are not enabled for this test integration. Funds arrive only through the admin sandbox pay-in."

// DVANotAvailable reports whether Paystack refused because DVA is not enabled for the integration
// (as opposed to a transient or input error, which must never trigger the fallback).
func DVANotAvailable(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "dedicated nuban is not available")
}

// SimulatedAccountNumber derives a stable, recognisable 10-digit number ("99" + 8 digits) from the user id.
func SimulatedAccountNumber(userID uuid.UUID) string {
	sum := sha256.Sum256([]byte("paysplit-sim:" + userID.String()))
	return fmt.Sprintf("99%08d", binary.BigEndian.Uint64(sum[:8])%100_000_000)
}

func (h *Handler) createSimulated(ctx context.Context, uid uuid.UUID, fullName, reason string) error {
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	meta := fmt.Sprintf(`{"simulated":true,"reason":%q}`, truncate(reason, 200))
	if _, err = tx.Exec(ctx, `INSERT INTO salary_accounts(user_id,provider,provider_account_id,account_name,account_number,bank_name,currency,status,provider_metadata,provisioned_at)
		VALUES($1,$2,$3,$4,$5,'PaySplit Sandbox Bank (simulated)','NGN','active',$6::jsonb,NOW()) ON CONFLICT(user_id) DO NOTHING`,
		uid, SimulatedProvider, "sim_"+uid.String(), "PaySplit / "+strings.TrimSpace(fullName), SimulatedAccountNumber(uid), meta); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE salary_account_provisioning SET status='active',step='active',failure_reason=NULL WHERE user_id=$1`, uid); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
''')
open("internal/salary/simulated_test.go", "w").write('''package salary

import (
	"regexp"
	"testing"

	"github.com/google/uuid"
)

func TestDVANotAvailableOnlyMatchesTheFeatureRefusal(t *testing.T) {
	if !DVANotAvailable("paystack: Dedicated NUBAN is not available for your business") {
		t.Fatal("must match the provider's feature refusal")
	}
	for _, other := range []string{"paystack: Customer not found", "timeout", "paystack: Invalid key", ""} {
		if DVANotAvailable(other) {
			t.Fatalf("%q must NOT trigger the fallback", other)
		}
	}
}

func TestSimulatedAccountNumberShapeAndStability(t *testing.T) {
	id := uuid.New()
	a, b := SimulatedAccountNumber(id), SimulatedAccountNumber(id)
	if a != b {
		t.Fatal("must be deterministic per user")
	}
	if !regexp.MustCompile(`^99\\d{8}$`).MatchString(a) {
		t.Fatalf("bad shape %q", a)
	}
	if SimulatedAccountNumber(uuid.New()) == a {
		t.Fatal("different users should (almost surely) differ")
	}
}
''')
os.system("gofmt -w internal cmd")
print("applied")
