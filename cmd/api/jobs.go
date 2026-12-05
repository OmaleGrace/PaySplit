package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/recoding/paysplit/internal/payments"
	"github.com/recoding/paysplit/internal/splitter"
)

func runSplitScheduler(stop <-chan struct{}, interval time.Duration, runner *splitter.Runner, pool *pgxpool.Pool, logger *slog.Logger) {
	_ = pool
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	// run once at startup
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if err := runner.RunScheduledSplits(ctx, time.Now()); err != nil {
		logger.Error("scheduled split run failed", "error", err)
	}
	cancel()

	for {
		select {
		case <-stop:
			logger.Info("split scheduler stopped")
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			if err := runner.RunScheduledSplits(ctx, time.Now()); err != nil {
				logger.Error("scheduled split run failed", "error", err)
			}
			cancel()
		}
	}
}

func runTransferRetryWorker(stop <-chan struct{}, interval time.Duration, maxAttempts int, pool *pgxpool.Pool, paystack *payments.PaystackClient, logger *slog.Logger) {
	_ = paystack
	_ = maxAttempts
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			logger.Info("transfer retry worker stopped")
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			// Mark stale processing transfers for reconciliation (no automatic retry of money-moving call without idempotency checks).
			// We only re-query status via reconcile job logic when implemented; here we log pending/failed.
			var pending int
			_ = pool.QueryRow(ctx, `SELECT COUNT(*) FROM transfers WHERE status IN ('pending','processing')`).Scan(&pending)
			if pending > 0 {
				logger.Info("transfer retry worker tick", "pending_or_processing", pending)
			}
			cancel()
		}
	}
}
