package httpx

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

type ErrorBody struct {
	Error struct {
		Code    string      `json:"code"`
		Message string      `json:"message"`
		Details interface{} `json:"details,omitempty"`
	} `json:"error"`
	RequestID string `json:"request_id,omitempty"`
}

func JSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(v)
}

func Error(w http.ResponseWriter, r *http.Request, status int, code, message string, details interface{}) {
	var body ErrorBody
	body.Error.Code = code
	body.Error.Message = message
	body.Error.Details = details
	body.RequestID = RequestIDFromContext(r.Context())
	JSON(w, status, body)
}

func InternalError(w http.ResponseWriter, r *http.Request, err error) {
	// Log internal details; do not expose to client.
	slog.Error("internal error", "request_id", RequestIDFromContext(r.Context()), "error", err)
	Error(w, r, http.StatusInternalServerError, "internal_error", "An internal error occurred", nil)
}

func DecodeJSON(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1MB
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		Error(w, r, http.StatusBadRequest, "invalid_json", "Invalid JSON request body", err.Error())
		return false
	}
	return true
}
