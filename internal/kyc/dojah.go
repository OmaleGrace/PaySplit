package kyc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type DojahClient struct {
	AppID   string
	Secret  string
	BaseURL string
	HTTP    *http.Client
}

func NewDojahClient(appID, secret, baseURL string) *DojahClient {
	return &DojahClient{
		AppID:   strings.TrimSpace(appID),
		Secret:  strings.TrimSpace(secret),
		BaseURL: strings.TrimRight(baseURL, "/"),
		HTTP:    &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *DojahClient) configured() bool {
	return c.AppID != "" && c.Secret != ""
}

func (c *DojahClient) do(ctx context.Context, method, path string, query url.Values, body any, out any) (json.RawMessage, error) {
	if !c.configured() {
		return nil, fmt.Errorf("dojah credentials not configured")
	}
	u := c.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("AppId", c.AppID)
	req.Header.Set("Authorization", c.Secret)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		// Try to extract message
		var m map[string]any
		_ = json.Unmarshal(respBody, &m)
		if msg, ok := m["error"].(string); ok && msg != "" {
			return respBody, fmt.Errorf("dojah: %s", msg)
		}
		if msg, ok := m["message"].(string); ok && msg != "" {
			return respBody, fmt.Errorf("dojah: %s", msg)
		}
		return respBody, fmt.Errorf("dojah: status %d", resp.StatusCode)
	}
	if out != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return respBody, fmt.Errorf("decode dojah response: %w", err)
		}
	}
	return respBody, nil
}

type NINLookupResponse struct {
	Entity struct {
		FirstName   string `json:"first_name"`
		LastName    string `json:"last_name"`
		MiddleName  string `json:"middle_name"`
		DateOfBirth string `json:"date_of_birth"`
		PhoneNumber string `json:"phone_number"`
		Gender      string `json:"gender"`
	} `json:"entity"`
}

type BVNLookupResponse struct {
	Entity struct {
		FirstName    string `json:"first_name"`
		LastName     string `json:"last_name"`
		MiddleName   string `json:"middle_name"`
		DateOfBirth  string `json:"date_of_birth"`
		PhoneNumber1 string `json:"phone_number1"`
		Gender       string `json:"gender"`
	} `json:"entity"`
}

// LookupNIN verifies a NIN. Dojah sandbox supports lookup endpoints; exact response fields can vary.
func (c *DojahClient) LookupNIN(ctx context.Context, nin string) (*NINLookupResponse, json.RawMessage, error) {
	q := url.Values{}
	q.Set("nin", nin)
	var out NINLookupResponse
	raw, err := c.do(ctx, http.MethodGet, "/api/v1/kyc/nin", q, nil, &out)
	if err != nil {
		return nil, raw, err
	}
	return &out, raw, nil
}

// LookupBVN verifies a BVN.
func (c *DojahClient) LookupBVN(ctx context.Context, bvn string) (*BVNLookupResponse, json.RawMessage, error) {
	q := url.Values{}
	q.Set("bvn", bvn)
	var out BVNLookupResponse
	raw, err := c.do(ctx, http.MethodGet, "/api/v1/kyc/bvn/full", q, nil, &out)
	if err != nil {
		// fallback to basic endpoint
		raw2, err2 := c.do(ctx, http.MethodGet, "/api/v1/kyc/bvn", q, nil, &out)
		if err2 != nil {
			return nil, raw2, err
		}
		return &out, raw2, nil
	}
	return &out, raw, nil
}

// VerifyNINAdvanced performs a more detailed NIN verification when available.
func (c *DojahClient) VerifyNINAdvanced(ctx context.Context, nin string) (json.RawMessage, error) {
	q := url.Values{}
	q.Set("nin", nin)
	raw, err := c.do(ctx, http.MethodGet, "/api/v1/kyc/nin/advance", q, nil, &map[string]any{})
	return raw, err
}

// LivenessCheck is a placeholder-style wrapper for Dojah liveness verification.
// In production this would use a liveness session/image from the client SDK flow.
// We expose it so the API supports liveness status checks when Dojah credentials and flow are configured.
func (c *DojahClient) LivenessCheck(ctx context.Context, imageBase64 string) (json.RawMessage, error) {
	body := map[string]any{"image": imageBase64}
	raw, err := c.do(ctx, http.MethodPost, "/api/v1/ml/liveness", nil, body, &map[string]any{})
	return raw, err
}
