package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type PaystackClient struct {
	SecretKey string
	BaseURL   string
	HTTP      *http.Client
}

func NewPaystackClient(secretKey, baseURL string) *PaystackClient {
	return &PaystackClient{
		SecretKey: strings.TrimSpace(secretKey),
		BaseURL:   strings.TrimRight(baseURL, "/"),
		HTTP:      &http.Client{Timeout: 30 * time.Second},
	}
}

// APIError preserves the provider HTTP status so callers can distinguish
// definitive request rejections from ambiguous network/server failures.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("paystack: %s (HTTP %d)", e.Message, e.StatusCode)
}

type paystackEnvelope struct {
	Status  bool            `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (c *PaystackClient) do(ctx context.Context, method, path string, body any, out any) error {
	if c.SecretKey == "" {
		return fmt.Errorf("paystack secret key not configured")
	}
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.SecretKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	var env paystackEnvelope
	if err := json.Unmarshal(respBody, &env); err != nil {
		if resp.StatusCode >= 300 {
			return fmt.Errorf("paystack error: status %d", resp.StatusCode)
		}
		return fmt.Errorf("decode paystack response: %w", err)
	}
	if resp.StatusCode >= 300 || !env.Status {
		msg := env.Message
		if msg == "" {
			msg = fmt.Sprintf("status %d", resp.StatusCode)
		}
		return &APIError{StatusCode: resp.StatusCode, Message: msg}
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("decode paystack data: %w", err)
		}
	}
	return nil
}

type InitializeTransactionRequest struct {
	Email       string         `json:"email"`
	Amount      int64          `json:"amount"` // kobo
	Currency    string         `json:"currency,omitempty"`
	Reference   string         `json:"reference,omitempty"`
	CallbackURL string         `json:"callback_url,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

type InitializeTransactionResponse struct {
	AuthorizationURL string `json:"authorization_url"`
	AccessCode       string `json:"access_code"`
	Reference        string `json:"reference"`
}

func (c *PaystackClient) InitializeTransaction(ctx context.Context, req InitializeTransactionRequest) (*InitializeTransactionResponse, error) {
	var out InitializeTransactionResponse
	if err := c.do(ctx, http.MethodPost, "/transaction/initialize", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type VerifyTransactionResponse struct {
	Status    string `json:"status"` // success, failed, abandoned
	Reference string `json:"reference"`
	Amount    int64  `json:"amount"` // kobo
	Currency  string `json:"currency"`
	PaidAt    string `json:"paid_at"`
	Channel   string `json:"channel"`
	Customer  struct {
		Email string `json:"email"`
	} `json:"customer"`
	Metadata map[string]any `json:"metadata"`
}

func (c *PaystackClient) VerifyTransaction(ctx context.Context, reference string) (*VerifyTransactionResponse, error) {
	var out VerifyTransactionResponse
	path := "/transaction/verify/" + url.PathEscape(reference)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type Bank struct {
	Name     string `json:"name"`
	Slug     string `json:"slug"`
	Code     string `json:"code"`
	Currency string `json:"currency"`
	Type     string `json:"type"`
	Active   bool   `json:"active"`
}

func (c *PaystackClient) ListBanks(ctx context.Context) ([]Bank, error) {
	var out []Bank
	if err := c.do(ctx, http.MethodGet, "/bank?currency=NGN", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

type ResolveAccountResponse struct {
	AccountNumber string `json:"account_number"`
	AccountName   string `json:"account_name"`
	BankID        int    `json:"bank_id"`
}

func (c *PaystackClient) ResolveAccount(ctx context.Context, accountNumber, bankCode string) (*ResolveAccountResponse, error) {
	var out ResolveAccountResponse
	path := fmt.Sprintf("/bank/resolve?account_number=%s&bank_code=%s", url.QueryEscape(accountNumber), url.QueryEscape(bankCode))
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type CreateTransferRecipientRequest struct {
	Type          string `json:"type"` // nuban
	Name          string `json:"name"`
	AccountNumber string `json:"account_number"`
	BankCode      string `json:"bank_code"`
	Currency      string `json:"currency"`
}

type TransferRecipient struct {
	RecipientCode string `json:"recipient_code"`
	Name          string `json:"name"`
	Details       struct {
		AccountNumber string `json:"account_number"`
		BankCode      string `json:"bank_code"`
		BankName      string `json:"bank_name"`
	} `json:"details"`
}

func (c *PaystackClient) CreateTransferRecipient(ctx context.Context, req CreateTransferRecipientRequest) (*TransferRecipient, error) {
	if req.Type == "" {
		req.Type = "nuban"
	}
	if req.Currency == "" {
		req.Currency = "NGN"
	}
	var out TransferRecipient
	if err := c.do(ctx, http.MethodPost, "/transferrecipient", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type InitiateTransferRequest struct {
	Source    string `json:"source"` // balance
	Amount    int64  `json:"amount"` // kobo
	Recipient string `json:"recipient"`
	Reason    string `json:"reason,omitempty"`
	Reference string `json:"reference,omitempty"`
}

type TransferResponse struct {
	TransferCode string `json:"transfer_code"`
	Reference    string `json:"reference"`
	Status       string `json:"status"`
	Amount       int64  `json:"amount"`
	Currency     string `json:"currency"`
	Recipient    struct {
		RecipientCode string `json:"recipient_code"`
	} `json:"recipient"`
}

func (c *PaystackClient) InitiateTransfer(ctx context.Context, req InitiateTransferRequest) (*TransferResponse, error) {
	if req.Source == "" {
		req.Source = "balance"
	}
	var out TransferResponse
	if err := c.do(ctx, http.MethodPost, "/transfer", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *PaystackClient) VerifyTransfer(ctx context.Context, reference string) (*TransferResponse, error) {
	var out TransferResponse
	path := "/transfer/verify/" + url.PathEscape(reference)
	if err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func VerifyWebhookSignature(body []byte, signature string, secret string) bool {
	secret = strings.TrimSpace(secret)
	if secret == "" || signature == "" {
		return false
	}
	mac := hmac.New(sha512.New, []byte(secret))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	// constant-time compare
	if len(expected) != len(signature) {
		return false
	}
	var v byte
	for i := 0; i < len(expected); i++ {
		v |= expected[i] ^ signature[i]
	}
	return v == 0
}

// PaystackCustomer is the customer record required before assigning a DVA.
type PaystackCustomer struct {
	CustomerCode string `json:"customer_code"`
}

type CreateCustomerRequest struct {
	Email     string `json:"email"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Phone     string `json:"phone"`
}

func (c *PaystackClient) CreateCustomer(ctx context.Context, req CreateCustomerRequest) (*PaystackCustomer, error) {
	var out PaystackCustomer
	if err := c.do(ctx, http.MethodPost, "/customer", req, &out); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.CustomerCode) == "" {
		return nil, fmt.Errorf("paystack customer response did not include customer_code")
	}
	return &out, nil
}

type DedicatedAccountRequest struct {
	Customer      string `json:"customer"`
	PreferredBank string `json:"preferred_bank,omitempty"`
}
type DedicatedAccountResponse struct {
	ID            int64  `json:"id"`
	AccountName   string `json:"account_name"`
	AccountNumber string `json:"account_number"`
	Assigned      bool   `json:"assigned"`
	Active        bool   `json:"active"`
	Currency      string `json:"currency"`
	Bank          struct {
		Name string `json:"name"`
		Slug string `json:"slug"`
	} `json:"bank"`
	Customer struct {
		CustomerCode string `json:"customer_code"`
	} `json:"customer"`
}

func (c *PaystackClient) CreateDedicatedAccount(ctx context.Context, req DedicatedAccountRequest) (*DedicatedAccountResponse, error) {
	var out DedicatedAccountResponse
	if err := c.do(ctx, http.MethodPost, "/dedicated_account", req, &out); err != nil {
		return nil, err
	}
	if !out.Assigned || !out.Active || strings.TrimSpace(out.AccountNumber) == "" {
		return nil, fmt.Errorf("paystack did not confirm an active dedicated account")
	}
	return &out, nil
}
