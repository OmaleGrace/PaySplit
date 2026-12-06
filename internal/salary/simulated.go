package salary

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
