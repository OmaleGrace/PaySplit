package kyc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testKey = "uvk_test_abcdef123456"

func okEnvelope(data string) string {
	return `{"success":true,"data":` + data + `,"request_id":"req_test"}`
}

func errEnvelope(code, msg string) string {
	return `{"success":false,"error":{"code":"` + code + `","message":"` + msg + `"},"request_id":"req_test"}`
}

func newTestClient(t *testing.T, h http.HandlerFunc) (*BytidClient, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewBytidClient(testKey, srv.URL), srv
}

func TestCreateKYCRequestSuccess(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/kyc/requests" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+testKey {
			t.Errorf("Authorization = %q", got)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["reference"] != "ref-1" || body["customer_name"] != "Ada Okafor" {
			t.Errorf("unexpected body: %v", body)
		}
		ids, _ := body["id_types"].([]any)
		if len(ids) != 2 {
			t.Errorf("id_types = %v", body["id_types"])
		}
		_, _ = w.Write([]byte(okEnvelope(`{"id":"kr_1","reference":"ref-1","status":"pending","outcome":null,"url":"https://verify.example/kyc/kr_1#tok","expires_at":"2030-01-01T00:00:00.000Z"}`)))
	})
	kr, err := c.CreateKYCRequest(context.Background(), CreateKYCRequestInput{
		Reference: "ref-1", IDTypes: []string{"nin", "bvn"}, CustomerName: "Ada Okafor",
	})
	if err != nil {
		t.Fatal(err)
	}
	if kr.ID != "kr_1" || kr.URL == "" || kr.Status != "pending" {
		t.Fatalf("unexpected result: %+v", kr)
	}
}

func TestInvalidAPIKey(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(errEnvelope("invalid_api_key", "Missing, wrong or revoked key.")))
	})
	_, err := c.GetKYCRequest(context.Background(), "kr_1")
	var be *BytidError
	if !errors.As(err, &be) {
		t.Fatalf("want BytidError, got %v", err)
	}
	if be.Code != "invalid_api_key" || !be.IsCredentialProblem() || be.Temporary() {
		t.Fatalf("unexpected classification: %+v", be)
	}
	if be.RequestID != "req_test" {
		t.Fatalf("request id not captured: %q", be.RequestID)
	}
}

func TestProviderServerErrorsAreTemporary(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusInternalServerError, http.StatusTooManyRequests} {
		status := status
		c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(errEnvelope("check_unavailable", "paused")))
		})
		_, err := c.LookupID(context.Background(), "nin", LookupInput{IDNumber: "12345678901", Reference: "r"})
		var be *BytidError
		if !errors.As(err, &be) || !be.Temporary() {
			t.Errorf("status %d: want temporary BytidError, got %v", status, err)
		}
	}
}

func TestTimeoutIsTemporaryAndDoesNotLeakKey(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(okEnvelope(`{}`)))
	})
	c.HTTP.Timeout = 50 * time.Millisecond
	_, err := c.GetKYCRequest(context.Background(), "kr_1")
	var be *BytidError
	if !errors.As(err, &be) {
		t.Fatalf("want BytidError, got %v", err)
	}
	if be.HTTPStatus != 0 || !be.Temporary() {
		t.Fatalf("timeout should be temporary with status 0: %+v", be)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatal("error message leaks the API key")
	}
}

func TestNotConfigured(t *testing.T) {
	c := NewBytidClient("", "https://api.bytid.com/v1")
	if c.Configured() {
		t.Fatal("empty key must not count as configured")
	}
	if _, err := c.GetKYCRequest(context.Background(), "x"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("got %v", err)
	}
	var nilClient *BytidClient
	if nilClient.Configured() {
		t.Fatal("nil client must not count as configured")
	}
}

func TestLookupNINRequestAndResponse(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/identity/nin" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["id_number"] != "12345678901" || body["first_name"] != "Adaeze" || body["dob"] != "1990-01-15" {
			t.Errorf("unexpected body %v", body)
		}
		_, _ = w.Write([]byte(okEnvelope(`{"id":"v_1","reference":"r","type":"nin","service":"nin","status":"verified","id_number":"123*****901",
			"field_matches":{"first_name":true,"last_name":true,"date_of_birth":null},"face_match":null,
			"data":{"first_name":"ADAEZE","last_name":"OKAFOR"}}`)))
	})
	v, err := c.LookupID(context.Background(), "nin", LookupInput{IDNumber: "12345678901", FirstName: "Adaeze", LastName: "Okafor", DOB: "1990-01-15", Reference: "r"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != "verified" || v.FieldMatches == nil || v.FieldMatches.FirstName == nil || !*v.FieldMatches.FirstName {
		t.Fatalf("unexpected: %+v", v)
	}
	if v.FieldMatches.DateOfBirth != nil {
		t.Fatal("null date_of_birth should decode to nil")
	}
	if _, err := c.LookupID(context.Background(), "passport", LookupInput{}); err == nil {
		t.Fatal("unsupported id type must error")
	}
}

func TestFindVerificationByReference(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("reference") != "ref-9" {
			t.Errorf("reference query = %q", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(okEnvelope(`{"items":[],"pagination":{"page":1,"per_page":20,"total":0,"total_pages":0}}`)))
	})
	v, err := c.FindVerificationByReference(context.Background(), "ref-9")
	if err != nil || v != nil {
		t.Fatalf("want nil,nil got %v,%v", v, err)
	}
}

func TestIsSandbox(t *testing.T) {
	if !NewBytidClient("uvk_test_x", "u").IsSandbox() || NewBytidClient("uvk_live_x", "u").IsSandbox() {
		t.Fatal("sandbox detection is wrong")
	}
}
