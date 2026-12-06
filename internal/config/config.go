package config

import (
	"fmt"
	"net/mail"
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

	PaystackSecretKey        string
	PaystackBaseURL          string
	PaystackWebhookSecret    string
	PaystackDVAPreferredBank string

	BytidAPIKey           string
	BytidBaseURL          string
	BytidWebhookSecret    string
	BytidRedirectURL      string
	BytidRequireNameMatch bool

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
	// When Paystack refuses a dedicated virtual account because the feature is not enabled on a TEST
	// integration, create a clearly-labelled simulated collection account instead.
	SandboxSimulatedSalaryAccount bool
	RateLimitPerMinute            int

	TransferReconcileInterval time.Duration
}

func Load() (Config, error) {
	// Load .env if present; ignore if missing (prod uses real env vars).
	_ = godotenv.Load()

	cfg := Config{
		AppEnv:      getEnv("APP_ENV", "development"),
		Port:        getEnv("PORT", "8080"),
		AppBaseURL:  getEnv("APP_BASE_URL", "http://localhost:8080"),
		DatabaseURL: cleanEnv("DATABASE_URL"),

		JWTSecret:        cleanEnv("JWT_SECRET"),
		JWTAccessTTL:     getDurationMinutes("JWT_ACCESS_TTL_MIN", 15),
		JWTRefreshTTL:    getDurationHours("JWT_REFRESH_TTL_HOURS", 24*7),
		PasswordResetTTL: getDurationMinutes("PASSWORD_RESET_TTL_MIN", 30),
		EmailVerifyTTL:   getDurationHours("EMAIL_VERIFY_TTL_HOURS", 24),

		PaystackSecretKey:        cleanEnv("PAYSTACK_SECRET_KEY"),
		PaystackBaseURL:          getEnv("PAYSTACK_BASE_URL", "https://api.paystack.co"),
		PaystackWebhookSecret:    cleanEnv("PAYSTACK_WEBHOOK_SECRET"),
		PaystackDVAPreferredBank: getEnv("PAYSTACK_DVA_PREFERRED_BANK", "test-bank"),

		BytidAPIKey:        strings.TrimSpace(cleanEnv("BYTID_API_KEY")),
		BytidBaseURL:       getEnv("BYTID_BASE_URL", "https://api.bytid.com/v1"),
		BytidWebhookSecret: strings.TrimSpace(cleanEnv("BYTID_WEBHOOK_SECRET")),
		BytidRedirectURL:   strings.TrimSpace(cleanEnv("BYTID_REDIRECT_URL")),

		EmailProvider: strings.ToLower(getEnv("EMAIL_PROVIDER", "noop")), // noop | smtp | resend | brevo
		EmailFrom:     getEnv("EMAIL_FROM", "PaySplit <no-reply@paysplit.local>"),
		SMTPHost:      cleanEnv("SMTP_HOST"),
		SMTPPort:      getInt("SMTP_PORT", 587),
		SMTPUsername:  cleanEnv("SMTP_USERNAME"),
		SMTPPassword:  cleanEnv("SMTP_PASSWORD"),
		ResendAPIKey:  cleanEnv("RESEND_API_KEY"),
		ResendBaseURL: getEnv("RESEND_BASE_URL", "https://api.resend.com"),
		BrevoAPIKey:   cleanEnv("BREVO_API_KEY"),
		BrevoBaseURL:  getEnv("BREVO_BASE_URL", "https://api.brevo.com"),

		SandboxSimulatedSalaryAccount: getBool("SANDBOX_SIMULATED_SALARY_ACCOUNT", false),
		CORSAllowedOrigins:            splitCSV(getEnv("CORS_ALLOWED_ORIGINS", "http://localhost:3000,http://localhost:5173")),
		RateLimitPerMinute:            getInt("RATE_LIMIT_PER_MINUTE", 120),

		TransferReconcileInterval: getDurationSeconds("TRANSFER_RECONCILE_INTERVAL_SEC", 60),
	}

	// Name matching against the account name defaults to ON for live Bytid keys and OFF for sandbox
	// keys (every sandbox identity has the same test name). BYTID_REQUIRE_NAME_MATCH overrides.
	cfg.BytidRequireNameMatch = getBool("BYTID_REQUIRE_NAME_MATCH", strings.HasPrefix(cfg.BytidAPIKey, "uvk_live_"))
	if cfg.BytidRedirectURL != "" && !strings.HasPrefix(cfg.BytidRedirectURL, "https://") {
		return cfg, fmt.Errorf("BYTID_REDIRECT_URL must be an https URL")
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
	if strings.TrimSpace(cfg.PaystackSecretKey) != "" && !strings.HasPrefix(strings.TrimSpace(cfg.PaystackSecretKey), "sk_test_") {
		return cfg, fmt.Errorf("PAYSTACK_SECRET_KEY must be a Paystack test key (sk_test_...) in this assessment build")
	}
	if strings.TrimSpace(cfg.BytidAPIKey) != "" && !strings.HasPrefix(strings.TrimSpace(cfg.BytidAPIKey), "uvk_test_") {
		return cfg, fmt.Errorf("BYTID_API_KEY must be a Bytid sandbox key (uvk_test_...) in this assessment build")
	}
	if cfg.IsProduction() {
		if strings.Contains(strings.ToLower(cfg.DatabaseURL), "sslmode=disable") {
			return cfg, fmt.Errorf("DATABASE_URL must use TLS in production")
		}
		if _, err := mail.ParseAddress(cfg.EmailFrom); err != nil {
			return cfg, fmt.Errorf("EMAIL_FROM must be a valid sender address in production")
		}
		if !strings.HasPrefix(cfg.AppBaseURL, "https://") {
			return cfg, fmt.Errorf("APP_BASE_URL must use https in production")
		}
		if len(cfg.CORSAllowedOrigins) == 0 {
			return cfg, fmt.Errorf("CORS_ALLOWED_ORIGINS must contain the frontend origin in production")
		}
		for _, origin := range cfg.CORSAllowedOrigins {
			if origin == "*" {
				return cfg, fmt.Errorf("wildcard CORS is not allowed in production; set exact frontend origins")
			}
		}
		if cfg.PaystackSecretKey == "" {
			return cfg, fmt.Errorf("PAYSTACK_SECRET_KEY is required in production")
		}
		if cfg.BytidAPIKey == "" || cfg.BytidWebhookSecret == "" {
			return cfg, fmt.Errorf("BYTID_API_KEY and BYTID_WEBHOOK_SECRET are required in production")
		}
		switch cfg.EmailProvider {
		case "smtp":
			if cfg.SMTPHost == "" {
				return cfg, fmt.Errorf("SMTP_HOST is required when EMAIL_PROVIDER=smtp")
			}
		case "resend":
			if cfg.ResendAPIKey == "" {
				return cfg, fmt.Errorf("RESEND_API_KEY is required when EMAIL_PROVIDER=resend")
			}
		case "brevo":
			if cfg.BrevoAPIKey == "" {
				return cfg, fmt.Errorf("BREVO_API_KEY is required when EMAIL_PROVIDER=brevo")
			}
		default:
			return cfg, fmt.Errorf("EMAIL_PROVIDER must be smtp, resend, or brevo in production")
		}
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

func getBool(key string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "1", "true", "yes":
		return true
	case "0", "false", "no":
		return false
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
	n := getInt(key, def)
	if n <= 0 {
		n = def
	}
	return time.Duration(n) * time.Minute
}

func getDurationHours(key string, def int) time.Duration {
	n := getInt(key, def)
	if n <= 0 {
		n = def
	}
	return time.Duration(n) * time.Hour
}

func getDurationSeconds(key string, def int) time.Duration {
	n := getInt(key, def)
	if n <= 0 {
		n = def
	}
	return time.Duration(n) * time.Second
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

// cleanEnv reads an environment variable and strips characters that commonly sneak in when
// secrets are pasted into a dashboard: surrounding whitespace/newlines, wrapping quotes,
// and invisible characters such as zero-width spaces or non-breaking spaces.
func cleanEnv(key string) string {
	v := os.Getenv(key)
	v = strings.Map(func(r rune) rune {
		switch {
		case r == '\u200b', r == '\u200c', r == '\u200d', r == '\ufeff', r == '\u00a0':
			return -1
		case r < 32 || r == 127:
			return -1
		}
		return r
	}, v)
	v = strings.TrimSpace(v)
	v = strings.Trim(v, "\"'")
	return strings.TrimSpace(v)
}
