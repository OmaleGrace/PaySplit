package main

import (
	"context"
	"github.com/google/uuid"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/recoding/paysplit/internal/httpx"
	"github.com/recoding/paysplit/internal/splitter"
)

// workerLockID is an arbitrary application-wide advisory lock key for the background worker.
const workerLockID int64 = 727_001

func runTransferReconciliationWorker(stop <-chan struct{}, interval time.Duration, pool *pgxpool.Pool, runner *splitter.Runner, logger *slog.Logger) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			logger.Info("transfer reconciliation worker stopped")
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			// Cluster-wide single-flight: only one instance runs the worker per tick (PostgreSQL advisory lock),
			// so scaling the API horizontally cannot double-reconcile or double-retry.
			conn, lockErr := pool.Acquire(ctx)
			if lockErr != nil {
				logger.Error("worker: acquire connection failed", "error", lockErr)
				cancel()
				continue
			}
			var gotLock bool
			if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, workerLockID).Scan(&gotLock); err != nil || !gotLock {
				conn.Release()
				cancel()
				continue
			}
			httpx.PurgeRateLimitCounters(ctx, pool)
			// Retry confirmed salary pay-ins whose first split attempt failed before a run was created.
			salaryRows, salaryErr := pool.Query(ctx, `SELECT user_id,amount_kobo,currency,provider_reference FROM salary_payins WHERE status='confirmed' AND split_run_id IS NULL ORDER BY created_at ASC LIMIT 50`)
			if salaryErr != nil {
				logger.Error("load unprocessed salary pay-ins failed", "error", salaryErr)
			} else {
				type salaryPayin struct {
					userID              uuid.UUID
					amount              int64
					currency, reference string
				}
				var payins []salaryPayin
				for salaryRows.Next() {
					var p salaryPayin
					if scanErr := salaryRows.Scan(&p.userID, &p.amount, &p.currency, &p.reference); scanErr != nil {
						logger.Error("scan salary pay-in failed", "error", scanErr)
						break
					}
					payins = append(payins, p)
				}
				salaryRows.Close()
				for _, p := range payins {
					if _, splitErr := runner.ExecuteForDeposit(ctx, p.userID, p.amount, p.currency, p.reference); splitErr != nil {
						logger.Warn("salary split retry deferred", "reference", p.reference, "error", splitErr)
						continue
					}
					var runID uuid.UUID
					if scanErr := pool.QueryRow(ctx, `SELECT id FROM split_runs WHERE idempotency_key=$1`, "deposit:"+p.reference).Scan(&runID); scanErr == nil {
						_, _ = pool.Exec(ctx, `UPDATE salary_payins SET split_run_id=$2 WHERE provider='paystack' AND provider_reference=$1 AND split_run_id IS NULL`, p.reference, runID)
						_, _ = pool.Exec(ctx, `UPDATE admin_payin_runs SET split_run_id=$2 WHERE provider_reference=$1 AND split_run_id IS NULL`, p.reference, runID)
					}
				}
			}
			rows, err := pool.Query(ctx, `SELECT t.id FROM transfers t
				WHERE (t.status IN ('pending','processing') AND t.created_at < NOW() - INTERVAL '30 seconds')
				   OR (t.status IN ('failed','reversed') AND EXISTS (SELECT 1 FROM split_run_items i JOIN ledger_transactions lt ON lt.id=i.ledger_transaction_id WHERE i.id=t.split_run_item_id AND lt.status='pending'))
				ORDER BY t.created_at ASC LIMIT 50`)
			if err != nil {
				logger.Error("load transfers for reconciliation failed", "error", err)
				cancel()
				continue
			}
			var ids []uuid.UUID
			for rows.Next() {
				var id uuid.UUID
				if scanErr := rows.Scan(&id); scanErr != nil {
					logger.Error("scan transfer id failed", "error", scanErr)
					break
				}
				ids = append(ids, id)
			}
			rows.Close()
			for _, id := range ids {
				if err := runner.ReconcileTransfer(ctx, id); err != nil {
					logger.Warn("transfer reconciliation deferred", "transfer_id", id, "error", err)
				}
			}
			_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, workerLockID)
			conn.Release()
			cancel()
		}
	}
}
