package email

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/smtp"
	"strings"
	"time"
)

type Sender interface {
	Send(ctx context.Context, toEmail, subject, textBody, htmlBody string) (string, error)
}

type NoopSender struct{}

func (NoopSender) Send(_ context.Context, toEmail, subject, _, _ string) (string, error) {
	// Intentionally no-op; used for local dev/tests when no provider configured.
	_ = toEmail
	_ = subject
	return "noop", nil
}

type SMTPSender struct {
	Host string
	Port int
	User string
	Pass string
	From string
}

func (s SMTPSender) Send(ctx context.Context, toEmail, subject, textBody, htmlBody string) (string, error) {
	if s.Host == "" || s.Port == 0 || s.From == "" {
		return "", fmt.Errorf("smtp not configured")
	}
	addr := fmt.Sprintf("%s:%d", s.Host, s.Port)
	body := textBody
	mime := "text/plain; charset=\"UTF-8\""
	if strings.TrimSpace(htmlBody) != "" {
		body = htmlBody
		mime = "text/html; charset=\"UTF-8\""
	}
	msg := bytes.Buffer{}
	msg.WriteString(fmt.Sprintf("From: %s\r\n", s.From))
	msg.WriteString(fmt.Sprintf("To: %s\r\n", toEmail))
	msg.WriteString(fmt.Sprintf("Subject: %s\r\n", subject))
	msg.WriteString("MIME-Version: 1.0\r\n")
	msg.WriteString(fmt.Sprintf("Content-Type: %s\r\n", mime))
	msg.WriteString("\r\n")
	msg.WriteString(body)

	var auth smtp.Auth
	if s.User != "" {
		auth = smtp.PlainAuth("", s.User, s.Pass, s.Host)
	}

	// net/smtp doesn't support context; run in goroutine.
	errCh := make(chan error, 1)
	go func() {
		errCh <- smtp.SendMail(addr, auth, extractEmailAddress(s.From), []string{toEmail}, msg.Bytes())
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case err := <-errCh:
		if err != nil {
			return "", err
		}
		return "", nil
	}
}

type ResendSender struct {
	APIKey  string
	BaseURL string
	From    string
	Client  *http.Client
}

type BrevoSender struct {
	APIKey  string
	BaseURL string
	From    string
	Client  *http.Client
}

func (s ResendSender) Send(ctx context.Context, toEmail, subject, textBody, htmlBody string) (string, error) {
	if s.APIKey == "" {
		return "", fmt.Errorf("resend api key not configured")
	}
	baseURL := strings.TrimRight(s.BaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.resend.com"
	}
	payload := map[string]any{
		"from":    s.From,
		"to":      []string{toEmail},
		"subject": subject,
	}
	if strings.TrimSpace(htmlBody) != "" {
		payload["html"] = htmlBody
	}
	if strings.TrimSpace(textBody) != "" {
		payload["text"] = textBody
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/emails", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+s.APIKey)
	req.Header.Set("Content-Type", "application/json")
	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		ID      string `json:"id"`
		Message string `json:"message"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode >= 300 {
		if out.Message != "" {
			return "", fmt.Errorf("resend: %s", out.Message)
		}
		return "", fmt.Errorf("resend: status %d", resp.StatusCode)
	}
	return out.ID, nil
}

func (s BrevoSender) Send(ctx context.Context, toEmail, subject, textBody, htmlBody string) (string, error) {
	if strings.TrimSpace(s.APIKey) == "" {
		return "", fmt.Errorf("brevo api key not configured")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	if baseURL == "" {
		baseURL = "https://api.brevo.com"
	}
	fromName, fromEmail := parseFromAddress(s.From)
	if fromEmail == "" {
		return "", fmt.Errorf("brevo sender email is required")
	}
	payload := map[string]any{
		"sender": map[string]any{
			"name":  fromName,
			"email": fromEmail,
		},
		"to": []map[string]any{
			{"email": toEmail},
		},
		"subject": subject,
	}
	if strings.TrimSpace(htmlBody) != "" {
		payload["htmlContent"] = htmlBody
	}
	if strings.TrimSpace(textBody) != "" {
		payload["textContent"] = textBody
	}
	// Brevo requires at least one content field.
	if strings.TrimSpace(htmlBody) == "" && strings.TrimSpace(textBody) == "" {
		payload["textContent"] = subject
	}

	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v3/smtp/email", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("api-key", s.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	client := s.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var out struct {
		MessageID  string   `json:"messageId"`
		MessageIDs []string `json:"messageIds"`
		Message    string   `json:"message"`
		Code       string   `json:"code"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode >= 300 {
		if out.Message != "" {
			return "", fmt.Errorf("brevo: %s", out.Message)
		}
		return "", fmt.Errorf("brevo: status %d", resp.StatusCode)
	}
	if out.MessageID != "" {
		return out.MessageID, nil
	}
	if len(out.MessageIDs) > 0 {
		return out.MessageIDs[0], nil
	}
	return "", nil
}

func parseFromAddress(s string) (name, email string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	if lt := strings.Index(s, "<"); lt >= 0 {
		if gt := strings.Index(s[lt+1:], ">"); gt >= 0 {
			name = strings.TrimSpace(s[:lt])
			email = strings.TrimSpace(s[lt+1 : lt+1+gt])
			return name, email
		}
	}
	return "", s
}

func extractEmailAddress(s string) string {
	// "Name <email@example.com>" -> email@example.com
	_, email := parseFromAddress(s)
	if email != "" {
		return email
	}
	if lt := strings.Index(s, "<"); lt >= 0 {
		if gt := strings.Index(s[lt+1:], ">"); gt >= 0 {
			return strings.TrimSpace(s[lt+1 : lt+1+gt])
		}
	}
	return strings.TrimSpace(s)
}
