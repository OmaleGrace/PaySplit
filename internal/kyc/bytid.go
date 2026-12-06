package kyc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// BytidClient is a minimal client for the Bytid REST API (https://www.bytid.com/docs).
//
// Documented behaviour this client relies on:
//   - Base URL https://api.bytid.com/v1, JSON in/out, "Authorization: Bearer <key>".
//   - Sandbox keys start "uvk_test_", live keys "uvk_live_"; the key picks the environment.
//   - Every response is {"success": bool, "data": ..., "error": {...}, "request_id": "..."}.
//   - A check that ran returns HTTP 200: decide on data.status, not the HTTP code.
//   - Pass your own "reference" for idempotency; reuse returns 409 duplicate_reference.
type BytidClient struct {
	APIKey  string
	BaseURL string
	HTTP    *http.Client
}

func NewBytidClient(apiKey, baseURL string) *BytidClient {
	return &BytidClient{
		APIKey:  strings.TrimSpace(apiKey),
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		HTTP:    &http.Client{Timeout: 25 * time.Second},
	}
}

func (c *BytidClient) Configured() bool {
	return c != nil && c.APIKey != "" && c.BaseURL != ""
}

// IsSandbox reports whether the configured key is a sandbox key.
func (c *BytidClient) IsSandbox() bool { return strings.HasPrefix(c.APIKey, "uvk_test_") }

// ErrNotConfigured is returned when BYTID_API_KEY is missing.
var ErrNotConfigured = errors.New("bytid is not configured: set BYTID_API_KEY")

// BytidError is a failed call. HTTPStatus is 0 for network errors and timeouts.
type BytidError struct {
	HTTPStatus int
	Code       string // e.g. invalid_api_key, validation_error, insufficient_balance, rate_limited
	Message    string
	RequestID  string
}

func (e *BytidError) Error() string {
	return fmt.Sprintf("bytid error (http %d, %s): %s", e.HTTPStatus, e.Code, e.Message)
}

// Temporary reports errors worth retrying later: network problems, 429 and 5xx.
func (e *BytidError) Temporary() bool {
	return e.HTTPStatus == 0 || e.HTTPStatus == http.StatusTooManyRequests || e.HTTPStatus >= 500
}

// IsCredentialProblem is true for a bad key, a key without the needed scope or IP allowlist,
// no live access, a suspended account or an empty wallet: all fixed by the operator, not the user.
func (e *BytidError) IsCredentialProblem() bool {
	switch e.Code {
	case "invalid_api_key", "insufficient_scope", "ip_not_allowed", "live_not_enabled",
		"business_suspended", "insufficient_balance":
		return true
	}
	return e.HTTPStatus == http.StatusUnauthorized || e.HTTPStatus == http.StatusPaymentRequired
}

func (c *BytidClient) do(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	if !c.Configured() {
		return ErrNotConfigured
	}
	u := c.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		// Never include the request (and so the key) in the message.
		return &BytidError{HTTPStatus: 0, Code: "network_error", Message: "request to Bytid failed or timed out"}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))

	var env struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		RequestID string `json:"request_id"`
	}
	_ = json.Unmarshal(raw, &env)

	if resp.StatusCode >= 300 || !env.Success {
		e := &BytidError{HTTPStatus: resp.StatusCode, RequestID: env.RequestID}
		if env.Error != nil {
			e.Code, e.Message = env.Error.Code, env.Error.Message
		}
		if e.Code == "" {
			e.Code = fmt.Sprintf("http_%d", resp.StatusCode)
		}
		if e.Message == "" {
			e.Message = "unexpected response from Bytid"
		}
		return e
	}
	if out != nil {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return &BytidError{HTTPStatus: resp.StatusCode, Code: "bad_response", Message: "unreadable response from Bytid", RequestID: env.RequestID}
		}
	}
	return nil
}

// ---- response types (only the fields PaySplit uses) ----

type FieldMatches struct {
	FirstName   *bool `json:"first_name"`
	LastName    *bool `json:"last_name"`
	DateOfBirth *bool `json:"date_of_birth"`
}

type FaceMatch struct {
	Status   string  `json:"status"` // matched | not_matched | unavailable
	Score    float64 `json:"score"`
	Liveness string  `json:"liveness"` // passed | not_checked ...
	Reason   string  `json:"reason"`
}

type RecordData struct {
	FirstName  string `json:"first_name"`
	MiddleName string `json:"middle_name"`
	LastName   string `json:"last_name"`
	FullName   string `json:"full_name"`
}

// Verification is Bytid's "verification object" (docs: The verification object).
type Verification struct {
	ID           string        `json:"id"`
	Reference    string        `json:"reference"`
	Type         string        `json:"type"`
	Service      string        `json:"service"`
	Status       string        `json:"status"` // verified | not_found | failed
	Message      string        `json:"message"`
	IDNumber     string        `json:"id_number"` // masked by Bytid
	FieldMatches *FieldMatches `json:"field_matches"`
	FaceMatch    *FaceMatch    `json:"face_match"`
	Data         *RecordData   `json:"data"`
	CreatedAt    string        `json:"created_at"`
}

type KYCVerification struct {
	ID        string     `json:"id"`
	Status    string     `json:"status"`
	FaceMatch *FaceMatch `json:"face_match"`
}

type KYCLiveness struct {
	ID       string  `json:"id"`
	Status   string  `json:"status"` // pending | passed | failed | expired
	Score    float64 `json:"score"`
	Attempts int     `json:"attempts"`
}

// KYCRequest is a hosted verification link (POST/GET /kyc/requests).
type KYCRequest struct {
	ID              string           `json:"id"`
	Reference       string           `json:"reference"`
	Environment     string           `json:"environment"`
	Status          string           `json:"status"`  // pending | completed
	Outcome         string           `json:"outcome"` // verified | face_mismatch | face_unavailable | not_found | liveness_failed | error | ...
	IDTypes         []string         `json:"id_types"`
	IDType          string           `json:"id_type"`
	IDNumber        string           `json:"id_number"` // masked by Bytid
	Attempts        int              `json:"attempts"`
	Verification    *KYCVerification `json:"verification"`
	Liveness        *KYCLiveness     `json:"liveness"`
	RequireDocument bool             `json:"require_document"`
	ExpiresAt       string           `json:"expires_at"`
	CompletedAt     string           `json:"completed_at"`
	URL             string           `json:"url"` // only present on creation
}

// ---- endpoints ----

type CreateKYCRequestInput struct {
	Reference       string   `json:"reference"`
	IDTypes         []string `json:"id_types,omitempty"`
	CustomerName    string   `json:"customer_name,omitempty"`
	RedirectURL     string   `json:"redirect_url,omitempty"`
	RequireDocument bool     `json:"require_document,omitempty"`
}

// CreateKYCRequest creates a hosted verification link: POST /kyc/requests.
func (c *BytidClient) CreateKYCRequest(ctx context.Context, in CreateKYCRequestInput) (*KYCRequest, error) {
	var out KYCRequest
	if err := c.do(ctx, http.MethodPost, "/kyc/requests", nil, in, &out); err != nil {
		return nil, err
	}
	if out.ID == "" {
		return nil, &BytidError{Code: "bad_response", Message: "Bytid returned no verification link id"}
	}
	return &out, nil
}

// GetKYCRequest retrieves a hosted verification: GET /kyc/requests/{id}.
func (c *BytidClient) GetKYCRequest(ctx context.Context, id string) (*KYCRequest, error) {
	var out KYCRequest
	if err := c.do(ctx, http.MethodGet, "/kyc/requests/"+url.PathEscape(id), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type LookupInput struct {
	IDNumber  string `json:"id_number"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	DOB       string `json:"dob,omitempty"` // YYYY-MM-DD
	Reference string `json:"reference"`
}

// LookupID verifies a NIN or BVN: POST /identity/nin or POST /identity/bvn.
func (c *BytidClient) LookupID(ctx context.Context, idType string, in LookupInput) (*Verification, error) {
	var path string
	switch idType {
	case "nin":
		path = "/identity/nin"
	case "bvn":
		path = "/identity/bvn"
	default:
		return nil, fmt.Errorf("unsupported id type %q", idType)
	}
	var out Verification
	if err := c.do(ctx, http.MethodPost, path, nil, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetVerification retrieves one check including the record data: GET /verifications/{id}.
func (c *BytidClient) GetVerification(ctx context.Context, id string) (*Verification, error) {
	var out Verification
	if err := c.do(ctx, http.MethodGet, "/verifications/"+url.PathEscape(id), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FindVerificationByReference answers "did my timed-out check go through?":
// GET /verifications?reference=... Returns nil when there is none.
func (c *BytidClient) FindVerificationByReference(ctx context.Context, reference string) (*Verification, error) {
	var out struct {
		Items []Verification `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/verifications", url.Values{"reference": {reference}}, nil, &out); err != nil {
		return nil, err
	}
	if len(out.Items) == 0 {
		return nil, nil
	}
	return &out.Items[0], nil
}
