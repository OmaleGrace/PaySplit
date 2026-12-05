package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	AppEnv      string
	Port        string
	AppBaseURL  string
	DatabaseURL string

	JWTSecret        string
	JWTAccessTTL     time.Duration
	JWTRefreshTTL    time.Duration
	PasswordResetTTL time.Duration
	EmailVerifyTTL   time.Duration

	PaystackSecretKey     string
	PaystackBaseURL       string
	PaystackWebhookSecret string

	DojahAppID     string
	DojahSecretKey string
	DojahBaseURL   string

	EmailProvider string
	EmailFrom     string
	SMTPHost      string
	SMTPPort      int
	SMTPUsername  string
	SMTPPassword  string
	ResendAPIKey  string
	ResendBaseURL string
	BrevoAPIKey   string
	BrevoBaseURL  string

	CORSAllowedOrigins []string
	RateLimitPerMinute int

	SplitSchedulerInterval time.Duration
	TransferRetryInterval  time.Duration
	TransferMaxAttempts    int
}

func Load() (Config, error) {
	// Load .env if present; ignore if missing (prod uses real env vars).
	_ = godotenv.Load()

	cfg := Config{
		AppEnv:      getEnv("APP_ENV", "development"),
		Port:        getEnv("PORT", "8080"),
		AppBaseURL:  getEnv("APP_BASE_URL", "http://localhost:8080"),
		DatabaseURL: os.Getenv("DATABASE_URL"),

		JWTSecret:        os.Getenv("JWT_SECRET"),
		JWTAccessTTL:     getDurationMinutes("JWT_ACCESS_TTL_MIN", 15),
		JWTRefreshTTL:    getDurationHours("JWT_REFRESH_TTL_HOURS", 24*7),
		PasswordResetTTL: getDurationMinutes("PASSWORD_RESET_TTL_MIN", 30),
		EmailVerifyTTL:   getDurationHours("EMAIL_VERIFY_TTL_HOURS", 24),

		PaystackSecretKey:     os.Getenv("PAYSTACK_SECRET_KEY"),
		PaystackBaseURL:       getEnv("PAYSTACK_BASE_URL", "https://api.paystack.co"),
		PaystackWebhookSecret: os.Getenv("PAYSTACK_WEBHOOK_SECRET"),

		DojahAppID:     os.Getenv("DOJAH_APP_ID"),
		DojahSecretKey: os.Getenv("DOJAH_SECRET_KEY"),
		DojahBaseURL:   getEnv("DOJAH_BASE_URL", "https://api.dojah.io"),

		EmailProvider: strings.ToLower(getEnv("EMAIL_PROVIDER", "noop")), // noop | smtp | resend | brevo
		EmailFrom:     getEnv("EMAIL_FROM", "PaySplit <no-reply@paysplit.local>"),
		SMTPHost:      os.Getenv("SMTP_HOST"),
		SMTPPort:      getInt("SMTP_PORT", 587),
		SMTPUsername:  os.Getenv("SMTP_USERNAME"),
		SMTPPassword:  os.Getenv("SMTP_PASSWORD"),
		ResendAPIKey:  os.Getenv("RESEND_API_KEY"),
		ResendBaseURL: getEnv("RESEND_BASE_URL", "https://api.resend.com"),
		BrevoAPIKey:   os.Getenv("BREVO_API_KEY"),
		BrevoBaseURL:  getEnv("BREVO_BASE_URL", "https://api.brevo.com"),

		CORSAllowedOrigins: splitCSV(getEnv("CORS_ALLOWED_ORIGINS", "http://localhost:3000,http://localhost:5173")),
		RateLimitPerMinute: getInt("RATE_LIMIT_PER_MINUTE", 120),

		SplitSchedulerInterval: getDurationSeconds("SPLIT_SCHEDULER_INTERVAL_SEC", 60),
		TransferRetryInterval:  getDurationSeconds("TRANSFER_RETRY_INTERVAL_SEC", 60),
		TransferMaxAttempts:    getInt("TRANSFER_MAX_ATTEMPTS", 5),
	}

	if cfg.DatabaseURL == "" {
		return cfg, fmt.Errorf("DATABASE_URL is required")
	}
	if cfg.JWTSecret == "" {
		return cfg, fmt.Errorf("JWT_SECRET is required")
	}
	if len(cfg.JWTSecret) < 32 {
		return cfg, fmt.Errorf("JWT_SECRET must be at least 32 characters")
	}
	// Safety guard: never allow live Paystack keys in this assessment/sandbox project.
	if strings.HasPrefix(strings.TrimSpace(cfg.PaystackSecretKey), "sk_live_") || strings.HasPrefix(strings.TrimSpace(cfg.PaystackWebhookSecret), "sk_live_") {
		return cfg, fmt.Errorf("live Paystack keys are not allowed; use test keys (sk_test_...) only")
	}
	return cfg, nil
}

func (c Config) IsProduction() bool {
	return strings.ToLower(c.AppEnv) == "production"
}

func getEnv(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func getInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func getDurationMinutes(key string, def int) time.Duration {
	return time.Duration(getInt(key, def)) * time.Minute
}

func getDurationHours(key string, def int) time.Duration {
	return time.Duration(getInt(key, def)) * time.Hour
}

func getDurationSeconds(key string, def int) time.Duration {
	return time.Duration(getInt(key, def)) * time.Second
}

func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
