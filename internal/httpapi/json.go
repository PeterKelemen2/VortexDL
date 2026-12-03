package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"
)

// maxJSONBody bounds every JSON request body.
const maxJSONBody = 64 << 10

// readJSON decodes the request body into dst. It requires a JSON content
// type, rejects unknown fields and trailing data, and writes a 400 itself on
// failure (the caller then just returns).
func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Send the body as application/json.")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", jsonErrorMessage(err))
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_request", "The body must contain a single JSON object.")
		return false
	}
	return true
}

func jsonErrorMessage(err error) string {
	var mbe *http.MaxBytesError
	var te *json.UnmarshalTypeError
	switch {
	case errors.As(err, &mbe):
		return "The request body is too large."
	case errors.As(err, &te):
		return fmt.Sprintf("Field %q has the wrong type.", te.Field)
	case errors.Is(err, io.EOF):
		return "The request body is empty."
	}
	return "The request body is not valid JSON: " + err.Error()
}

// optString is a JSON field that may be absent, null, or a string.
type optString struct {
	Set   bool
	Null  bool
	Value string
}

func (o *optString) UnmarshalJSON(b []byte) error {
	o.Set = true
	if bytes.Equal(b, []byte("null")) {
		o.Null = true
		return nil
	}
	return json.Unmarshal(b, &o.Value)
}

// fields maps a request field to what is wrong with it.
type fields map[string]string

func writeValidation(w http.ResponseWriter, f fields) {
	writeJSON(w, http.StatusUnprocessableEntity, errorBody{Error: errorDetail{
		Code: "validation_failed", Message: "Some fields are not valid.", Fields: f,
	}})
}

func writeRateLimited(w http.ResponseWriter, wait time.Duration) {
	secs := int((wait + time.Second - 1) / time.Second)
	w.Header().Set("Retry-After", strconv.Itoa(max(secs, 1)))
	writeError(w, http.StatusTooManyRequests, "rate_limited", "Too many attempts. Try again later.")
}
