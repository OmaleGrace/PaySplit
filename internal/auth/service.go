package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/recoding/paysplit/internal/crypto"
	"github.com/recoding/paysplit/internal/httpx"
)

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrEmailAlreadyUsed   = errors.New("email already in use")
	ErrUserInactive       = errors.New("user account is inactive")
	ErrInvalidToken       = errors.New("invalid or expired token")
	ErrInvalidRefresh     = errors.New("invalid refresh token")
)

type EmailSender interface {
	Send(ctx context.Context, toEmail, subject, textBody, htmlBody string) (string, error)
}

type WalletProvisioner interface {
	EnsureDefaultWallets(ctx context.Context, userID uuid.UUID) error
}

type Service struct {
	repo       Repository
	jwt        *JWTManager
	emails     EmailSender
	wallets    WalletProvisioner
	appBaseURL string
	accessTTL  time.Duration
	resetTTL   time.Duration
	verifyTTL  time.Duration
}

type ServiceConfig struct {
	Repo       Repository
	JWT        *JWTManager
	Emails     EmailSender
	Wallets    WalletProvisioner
	AppBaseURL string
	AccessTTL  time.Duration
	ResetTTL   time.Duration
	VerifyTTL  time.Duration
}

func NewService(cfg ServiceConfig) *Service {
	return &Service{
		repo:       cfg.Repo,
		jwt:        cfg.JWT,
		emails:     cfg.Emails,
		wallets:    cfg.Wallets,
		appBaseURL: strings.TrimRight(cfg.AppBaseURL, "/"),
		accessTTL:  cfg.AccessTTL,
		resetTTL:   cfg.ResetTTL,
		verifyTTL:  cfg.VerifyTTL,
	}
}

func (s *Service) Register(ctx context.Context, req RegisterRequest, userAgent, ip string) (*AuthResponse, error) {
	email := httpx.NormalizeEmail(req.Email)
	if !httpx.ValidEmail(email) {
		return nil, fmt.Errorf("invalid email")
	}
	if !httpx.ValidName(req.FullName) {
		return nil, fmt.Errorf("full_name must be between 2 and 100 characters")
	}
	if !httpx.ValidPhone(req.Phone) {
		return nil, fmt.Errorf("invalid phone number")
	}
	if !httpx.ValidPassword(req.Password) {
		return nil, fmt.Errorf("password must be 8-128 chars and include letters and numbers")
	}

	existing, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, ErrEmailAlreadyUsed
	}

	hash, err := crypto.HashPassword(req.Password)
	if err != nil {
		return nil, err
	}

	u := &User{
		Email:        email,
		Phone:        httpx.CleanString(req.Phone, 20),
		FullName:     httpx.CleanString(req.FullName, 100),
		PasswordHash: hash,
	}
	if err := s.repo.CreateUser(ctx, u); err != nil {
		// unique violation fallback
		if strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return nil, ErrEmailAlreadyUsed
		}
		return nil, err
	}

	// Provision default wallets (main + savings). Best-effort but important for UX.
	if s.wallets != nil {
		if err := s.wallets.EnsureDefaultWallets(ctx, u.ID); err != nil {
			slog.Error("failed to provision default wallets", "user_id", u.ID, "error", err)
		}
	}

	// Send registration confirmation + verification emails (best-effort; do not fail registration).
	if err := s.sendRegistrationConfirmation(ctx, u); err != nil {
		slog.Error("failed to send registration confirmation", "user_id", u.ID, "error", err)
	}
	if err := s.issueEmailVerification(ctx, u); err != nil {
		slog.Error("failed to issue email verification", "user_id", u.ID, "error", err)
	}

	tokens, err := s.issueTokens(ctx, u, userAgent, ip)
	if err != nil {
		return nil, err
	}
	return &AuthResponse{User: sanitizeUser(*u), Tokens: *tokens}, nil
}

func (s *Service) Login(ctx context.Context, req LoginRequest, userAgent, ip string) (*AuthResponse, error) {
	email := httpx.NormalizeEmail(req.Email)
	if !httpx.ValidEmail(email) || req.Password == "" {
		return nil, ErrInvalidCredentials
	}
	u, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, ErrInvalidCredentials
	}
	if !u.IsActive {
		return nil, ErrUserInactive
	}
	if err := crypto.VerifyPassword(req.Password, u.PasswordHash); err != nil {
		return nil, ErrInvalidCredentials
	}
	tokens, err := s.issueTokens(ctx, u, userAgent, ip)
	if err != nil {
		return nil, err
	}
	return &AuthResponse{User: sanitizeUser(*u), Tokens: *tokens}, nil
}

func (s *Service) Refresh(ctx context.Context, refreshToken, userAgent, ip string) (*AuthResponse, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return nil, ErrInvalidRefresh
	}
	claims, err := s.jwt.Parse(refreshToken)
	if err != nil || claims.TokenType != TokenTypeRefresh {
		return nil, ErrInvalidRefresh
	}
	userID, err := uuid.Parse(claims.UserID)
	if err != nil {
		return nil, ErrInvalidRefresh
	}
	hash := crypto.HashToken(refreshToken)
	sess, err := s.repo.GetSessionByRefreshHash(ctx, hash)
	if err != nil {
		return nil, err
	}
	if sess == nil || sess.UserID != userID || sess.RevokedAt != nil || time.Now().After(sess.ExpiresAt) {
		return nil, ErrInvalidRefresh
	}
	u, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if u == nil || !u.IsActive {
		return nil, ErrInvalidRefresh
	}

	// Rotate refresh token: revoke old session and create a new one.
	if err := s.repo.RevokeSession(ctx, sess.ID); err != nil {
		return nil, err
	}
	tokens, err := s.issueTokens(ctx, u, userAgent, ip)
	if err != nil {
		return nil, err
	}
	return &AuthResponse{User: sanitizeUser(*u), Tokens: *tokens}, nil
}

func (s *Service) Logout(ctx context.Context, refreshToken string) error {
	if strings.TrimSpace(refreshToken) == "" {
		return nil
	}
	hash := crypto.HashToken(refreshToken)
	return s.repo.RevokeSessionByRefreshHash(ctx, hash)
}

func (s *Service) ForgotPassword(ctx context.Context, email string) error {
	email = httpx.NormalizeEmail(email)
	if !httpx.ValidEmail(email) {
		// Do not reveal validation details.
		return nil
	}
	u, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return err
	}
	if u == nil {
		return nil
	}
	token, err := crypto.RandomToken(32)
	if err != nil {
		return err
	}
	hash := crypto.HashToken(token)
	expiresAt := time.Now().Add(s.resetTTL)
	if err := s.repo.CreatePasswordReset(ctx, u.ID, hash, expiresAt); err != nil {
		return err
	}
	if s.emails == nil {
		slog.Info("password reset token (email provider not configured)", "user_id", u.ID)
		return nil
	}
	link := fmt.Sprintf("%s/reset-password?token=%s", s.appBaseURL, token)
	subject := "Reset your PaySplit password"
	text := fmt.Sprintf("Use this link to reset your PaySplit password: %s\nThis link expires in %d minutes.", link, int(s.resetTTL.Minutes()))
	html := fmt.Sprintf("<p>Use this link to reset your PaySplit password:</p><p><a href=\"%s\">%s</a></p><p>This link expires in %d minutes.</p>", link, link, int(s.resetTTL.Minutes()))
	if _, err := s.emails.Send(ctx, u.Email, subject, text, html); err != nil {
		slog.Error("failed to send password reset email", "user_id", u.ID, "error", err)
		// Do not fail the request to avoid account enumeration / transient email issues.
	}
	return nil
}

func (s *Service) ResetPassword(ctx context.Context, token, newPassword string) error {
	if strings.TrimSpace(token) == "" || !httpx.ValidPassword(newPassword) {
		return ErrInvalidToken
	}
	hash := crypto.HashToken(token)
	userID, err := s.repo.ConsumePasswordReset(ctx, hash)
	if err != nil {
		return err
	}
	if userID == nil {
		return ErrInvalidToken
	}
	pwHash, err := crypto.HashPassword(newPassword)
	if err != nil {
		return err
	}
	if err := s.repo.UpdatePassword(ctx, *userID, pwHash); err != nil {
		return err
	}
	// A reset must invalidate every existing refresh token (stolen-session recovery).
	return s.repo.RevokeAllSessions(ctx, *userID)
}

var ErrInvalidCredentials2 = errors.New("current password is incorrect")
var ErrWeakPassword = errors.New("new password does not meet requirements")

// ChangePassword verifies the current password, stores the new hash and revokes all sessions.
func (s *Service) ChangePassword(ctx context.Context, userID uuid.UUID, current, next string) error {
	if !httpx.ValidPassword(next) {
		return ErrWeakPassword
	}
	u, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return err
	}
	if u == nil || !u.IsActive {
		return ErrInvalidCredentials2
	}
	if err := crypto.VerifyPassword(current, u.PasswordHash); err != nil {
		return ErrInvalidCredentials2
	}
	pwHash, err := crypto.HashPassword(next)
	if err != nil {
		return err
	}
	if err := s.repo.UpdatePassword(ctx, userID, pwHash); err != nil {
		return err
	}
	return s.repo.RevokeAllSessions(ctx, userID)
}

func (s *Service) VerifyEmail(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return ErrInvalidToken
	}
	hash := crypto.HashToken(token)
	userID, err := s.repo.ConsumeEmailVerification(ctx, hash)
	if err != nil {
		return err
	}
	if userID == nil {
		return ErrInvalidToken
	}
	return s.repo.SetEmailVerified(ctx, *userID)
}

func (s *Service) ResendVerification(ctx context.Context, userID uuid.UUID) error {
	u, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return err
	}
	if u == nil {
		return fmt.Errorf("user not found")
	}
	if u.EmailVerifiedAt != nil {
		return nil
	}
	return s.issueEmailVerification(ctx, u)
}

func (s *Service) sendRegistrationConfirmation(ctx context.Context, u *User) error {
	if s.emails == nil {
		return nil
	}
	subject := "Welcome to PaySplit"
	text := fmt.Sprintf("Hi %s,\n\nYour PaySplit account has been created successfully. Please verify your email to secure your account and enable full access.\n\nIf you did not create this account, you can ignore this message.", u.FullName)
	html := fmt.Sprintf("<p>Hi %s,</p><p>Your PaySplit account has been created successfully.</p><p>Please verify your email to secure your account and enable full access.</p><p>If you did not create this account, you can ignore this message.</p>", u.FullName)
	_, err := s.emails.Send(ctx, u.Email, subject, text, html)
	return err
}

func (s *Service) issueEmailVerification(ctx context.Context, u *User) error {
	token, err := crypto.RandomToken(32)
	if err != nil {
		return err
	}
	hash := crypto.HashToken(token)
	expiresAt := time.Now().Add(s.verifyTTL)
	if err := s.repo.CreateEmailVerification(ctx, u.ID, hash, expiresAt); err != nil {
		return err
	}
	if s.emails == nil {
		slog.Info("email verification token (email provider not configured)", "user_id", u.ID)
		return nil
	}
	link := fmt.Sprintf("%s/verify-email?token=%s", s.appBaseURL, token)
	subject := "Verify your PaySplit email"
	text := fmt.Sprintf("Verify your PaySplit email using this link: %s\nThis link expires in %d hours.", link, int(s.verifyTTL.Hours()))
	html := fmt.Sprintf("<p>Verify your PaySplit email using this link:</p><p><a href=\"%s\">%s</a></p><p>This link expires in %d hours.</p>", link, link, int(s.verifyTTL.Hours()))
	if _, err := s.emails.Send(ctx, u.Email, subject, text, html); err != nil {
		slog.Error("failed to send verification email", "user_id", u.ID, "error", err)
	}
	return nil
}

func (s *Service) issueTokens(ctx context.Context, u *User, userAgent, ip string) (*AuthTokens, error) {
	access, _, err := s.jwt.GenerateAccessToken(u.ID, u.Email)
	if err != nil {
		return nil, err
	}
	refresh, refreshExp, _, err := s.jwt.GenerateRefreshToken(u.ID, u.Email)
	if err != nil {
		return nil, err
	}
	sess := &Session{
		UserID:           u.ID,
		RefreshTokenHash: crypto.HashToken(refresh),
		UserAgent:        httpx.CleanString(userAgent, 512),
		IPAddress:        httpx.CleanString(ip, 100),
		ExpiresAt:        refreshExp,
	}
	if err := s.repo.CreateSession(ctx, sess); err != nil {
		return nil, err
	}
	return &AuthTokens{
		AccessToken:      access,
		RefreshToken:     refresh,
		TokenType:        "Bearer",
		ExpiresIn:        int64(s.accessTTL.Seconds()),
		RefreshExpiresAt: refreshExp,
	}, nil
}

func sanitizeUser(u User) User {
	u.PasswordHash = ""
	return u
}
