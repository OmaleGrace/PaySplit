package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/recoding/paysplit/internal/admin"
	"github.com/recoding/paysplit/internal/audit"
	"github.com/recoding/paysplit/internal/auth"
	"github.com/recoding/paysplit/internal/beneficiary"
	"github.com/recoding/paysplit/internal/config"
	"github.com/recoding/paysplit/internal/db"
	"github.com/recoding/paysplit/internal/email"
	"github.com/recoding/paysplit/internal/httpx"
	"github.com/recoding/paysplit/internal/kyc"
	"github.com/recoding/paysplit/internal/ledger"
	"github.com/recoding/paysplit/internal/notifications"
	"github.com/recoding/paysplit/internal/notify"
	"github.com/recoding/paysplit/internal/payments"
	"github.com/recoding/paysplit/internal/salary"
	"github.com/recoding/paysplit/internal/splitter"
	"github.com/recoding/paysplit/internal/transactions"
	"github.com/recoding/paysplit/internal/wallet"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		slog.Error("config load failed", "error", err)
		os.Exit(1)
	}

	ctx := context.Background()
	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		slog.Error("db connect failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	// Run migrations on startup (safe idempotent).
	if err := db.RunMigrations(ctx, pool, "internal/db/migrations"); err != nil {
		slog.Error("migrations failed", "error", err)
		os.Exit(1)
	}
	slog.Info("migrations applied")

	// Services
	emailSender := buildEmailSender(cfg)
	notifier := notify.NewService(pool, emailSender)
	auditLogger := audit.New(pool)

	jwtm := auth.NewJWTManager(cfg.JWTSecret, cfg.JWTAccessTTL, cfg.JWTRefreshTTL, "paysplit")
	authRepo := auth.NewPgRepository(pool)

	ledgerSvc := ledger.NewService(pool)

	walletRepo := wallet.NewRepository(pool)
	walletSvc := wallet.NewService(walletRepo, ledgerSvc)
	walletHandler := wallet.NewHandler(walletSvc, walletRepo)

	authSvc := auth.NewService(auth.ServiceConfig{
		Repo:       authRepo,
		JWT:        jwtm,
		Emails:     emailSender,
		Wallets:    walletSvc,
		AppBaseURL: cfg.AppBaseURL,
		AccessTTL:  cfg.JWTAccessTTL,
		ResetTTL:   cfg.PasswordResetTTL,
		VerifyTTL:  cfg.EmailVerifyTTL,
	})
	authHandler := auth.NewHandler(authSvc, auditLogger)

	paystackClient := payments.NewPaystackClient(cfg.PaystackSecretKey, cfg.PaystackBaseURL)
	benefRepo := beneficiary.NewRepository(pool)
	benefSvc := beneficiary.NewService(benefRepo, paystackClient)
	benefHandler := beneficiary.NewHandler(benefSvc)

	bytidClient := kyc.NewBytidClient(cfg.BytidAPIKey, cfg.BytidBaseURL)
	kycRepo := kyc.NewRepository(pool)
	kycSvc := kyc.NewService(kycRepo, bytidClient, notifier, kyc.Options{
		RedirectURL:      cfg.BytidRedirectURL,
		RequireNameMatch: cfg.BytidRequireNameMatch,
	})
	kycHandler := kyc.NewHandler(kycSvc)
	kycWebhook := kyc.NewWebhookHandler(kycSvc, cfg.BytidWebhookSecret)
	if cfg.BytidAPIKey == "" {
		slog.Warn("BYTID_API_KEY is not set: KYC verification is disabled and users stay unverified")
	}
	if cfg.BytidWebhookSecret == "" {
		slog.Warn("BYTID_WEBHOOK_SECRET is not set: Bytid webhooks will be rejected")
	}

	splitRepo := splitter.NewRepository(pool)
	splitEngine := splitter.NewEngine()
	splitSvc := splitter.NewService(splitRepo, splitEngine)
	splitRunner := splitter.NewRunner(pool, splitRepo, splitEngine, ledgerSvc, paystackClient, notifier)
	splitHandler := splitter.NewHandler(splitSvc, splitRunner, kycSvc)

	paymentsHandler := payments.NewHandler(paystackClient)
	webhookHandler := payments.NewWebhookHandler(pool, paystackClient, ledgerSvc, splitRunner, notifier, cfg.PaystackWebhookSecret)

	txHandler := transactions.NewHandler(pool)
	adminHandler := admin.NewHandler(pool, paystackClient, auditLogger, cfg.AppBaseURL)
	notificationHandler := notifications.NewHandler(pool)
	salaryHandler := salary.NewHandler(pool, paystackClient, cfg.PaystackDVAPreferredBank).WithSimulatedFallback(cfg.SandboxSimulatedSalaryAccount && strings.HasPrefix(cfg.PaystackSecretKey, "sk_test_"))

	// Router
	r := httpx.NewRouter(httpx.RouterConfig{
		AllowedOrigins:     cfg.CORSAllowedOrigins,
		RateLimitPerMinute: cfg.RateLimitPerMinute,
	})

	// Health
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		dbErr := pool.Ping(r.Context())
		status := "ok"
		httpStatus := http.StatusOK
		if dbErr != nil {
			status = "degraded"
			httpStatus = http.StatusServiceUnavailable
		}
		httpx.JSON(w, httpStatus, map[string]any{
			"status": status,
			"time":   time.Now().UTC().Format(time.RFC3339),
			"db":     dbErr == nil,
		})
	})

	r.Route("/api/v1", func(api chi.Router) {
		// Auth
		api.Route("/auth", func(ar chi.Router) {
			// Shared (PostgreSQL-backed) limit on credential endpoints, enforced across all instances.
			ar.Use(httpx.NewDBRateLimiter(pool, "auth", 20, time.Minute).Middleware)
			ar.Post("/register", authHandler.Register)
			ar.Post("/login", authHandler.Login)
			ar.Post("/refresh", authHandler.Refresh)
			ar.Post("/logout", authHandler.Logout)
			ar.Post("/forgot-password", authHandler.ForgotPassword)
			ar.Post("/reset-password", authHandler.ResetPassword)
			ar.Post("/verify-email", authHandler.VerifyEmail)

			ar.Group(func(pr chi.Router) {
				pr.Use(auth.Middleware(jwtm))
				pr.Get("/me", authHandler.Me)
				pr.Post("/resend-verification", authHandler.ResendVerification)
				pr.Post("/change-password", authHandler.ChangePassword)
			})
		})

		// Protected routes
		api.Group(func(pr chi.Router) {
			pr.Use(auth.Middleware(jwtm))

			// Salary profile and expected payday. Payday never triggers a split by itself.
			pr.Route("/salary", func(sr chi.Router) {
				sr.Get("/account", salaryHandler.Get)
				sr.Post("/account/provision", salaryHandler.Provision)
				sr.Put("/expected-payday", salaryHandler.UpdatePayday)
			})

			// In-app notifications
			pr.Route("/notifications", func(nr chi.Router) {
				nr.Get("/", notificationHandler.List)
				nr.Post("/read-all", notificationHandler.MarkAllRead)
				nr.Post("/{id}/read", notificationHandler.MarkRead)
			})

			// KYC
			pr.Route("/kyc", func(kr chi.Router) {
				kr.Post("/verify", kycHandler.Verify)
				kr.Post("/sessions", kycHandler.StartSession)
				kr.Get("/sessions/{id}", kycHandler.GetSession)
				kr.Get("/status", kycHandler.Status)
				kr.Get("/history", kycHandler.History)
			})

			// Wallets
			pr.Route("/wallets", func(wr chi.Router) {
				wr.Get("/", walletHandler.List)
				wr.Post("/", walletHandler.Create)
				wr.Get("/{id}", walletHandler.Get)
				wr.Patch("/{id}", walletHandler.Update)
				wr.Get("/{id}/transactions", walletHandler.Transactions)
			})

			// Beneficiaries
			pr.Route("/beneficiaries", func(br chi.Router) {
				br.Get("/", benefHandler.List)
				br.Post("/", benefHandler.Create)
				br.Get("/{id}", benefHandler.Get)
				br.Put("/{id}", benefHandler.Update)
				br.Delete("/{id}", benefHandler.Delete)
			})
			// Bank utilities
			pr.Get("/banks", benefHandler.ListBanks)
			pr.Post("/banks/resolve", benefHandler.ResolveAccount)

			// Split rules
			pr.Route("/split-rules", func(sr chi.Router) {
				sr.Get("/", splitHandler.ListRules)
				sr.Post("/", splitHandler.CreateRule)
				sr.Put("/{id}", splitHandler.UpdateRule)
				sr.Delete("/{id}", splitHandler.DeleteRule)
				sr.Post("/preview", splitHandler.Preview)
			})

			// Splits
			pr.Route("/splits", func(sr chi.Router) {
				sr.Post("/execute", splitHandler.Execute)
				sr.Get("/", splitHandler.ListRuns)
				sr.Get("/{id}", splitHandler.GetRun)
			})

			// Transactions
			pr.Route("/transactions", func(tr chi.Router) {
				tr.Get("/", txHandler.List)
				tr.Get("/statement.csv", txHandler.StatementCSV)
				tr.Get("/statement.pdf", txHandler.StatementPDF)
				tr.Get("/{id}", txHandler.Get)
				tr.Get("/{id}/receipt", txHandler.Receipt)
			})

			// Payments (initialize deposit)
			pr.Route("/payments", func(pp chi.Router) {
				pp.Post("/initialize", paymentsHandler.Initialize)
				pp.Get("/verify", paymentsHandler.Verify)
			})
		})

		// Admin APIs: regular access tokens are accepted only for DB-authorised admins.
		api.Group(func(ar chi.Router) {
			ar.Use(auth.Middleware(jwtm))
			ar.Use(admin.RequireAdmin(pool))
			ar.Route("/admin", func(ad chi.Router) {
				ad.Get("/overview", adminHandler.Overview)
				ad.Get("/users", adminHandler.Users)
				ad.Get("/users/{id}", adminHandler.UserDetail)
				ad.Get("/salary-payins", adminHandler.SalaryHistory)
				ad.Get("/me", adminHandler.Me)
				ad.Patch("/me", adminHandler.UpdateMe)
				ad.Post("/payins", adminHandler.CreatePayin)
				ad.Get("/payins", adminHandler.ListPayins)
				ad.Get("/payins/{id}", adminHandler.GetPayin)
			})
		})

		// Webhooks (public but signature-verified)
		api.Post("/webhooks/paystack", webhookHandler.HandlePaystack)
		api.Post("/webhooks/bytid", kycWebhook.HandleBytid)
	})

	// Background jobs
	stopJobs := make(chan struct{})
	go runTransferReconciliationWorker(stopJobs, cfg.TransferReconcileInterval, pool, splitRunner, logger)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		slog.Info("server starting", "port", cfg.Port, "env", cfg.AppEnv)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	slog.Info("shutdown signal received")
	close(stopJobs)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Error("graceful shutdown failed", "error", err)
	}
	slog.Info("server stopped")
}

func buildEmailSender(cfg config.Config) email.Sender {
	switch strings.ToLower(strings.TrimSpace(cfg.EmailProvider)) {
	case "brevo":
		if strings.TrimSpace(cfg.BrevoAPIKey) == "" {
			return email.NoopSender{}
		}
		return email.BrevoSender{APIKey: cfg.BrevoAPIKey, BaseURL: cfg.BrevoBaseURL, From: cfg.EmailFrom}
	case "resend":
		if cfg.ResendAPIKey == "" {
			return email.NoopSender{}
		}
		return email.ResendSender{APIKey: cfg.ResendAPIKey, BaseURL: cfg.ResendBaseURL, From: cfg.EmailFrom}
	case "smtp":
		if cfg.SMTPHost == "" {
			return email.NoopSender{}
		}
		return email.SMTPSender{Host: cfg.SMTPHost, Port: cfg.SMTPPort, User: cfg.SMTPUsername, Pass: cfg.SMTPPassword, From: cfg.EmailFrom}
	default:
		return email.NoopSender{}
	}
}
