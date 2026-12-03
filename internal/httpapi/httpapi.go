// Package httpapi is the HTTP layer: routing, middleware, JSON errors, and
// serving the embedded frontend.
package httpapi

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"time"
)

// Pinger checks that the database answers.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Deps are the handler's dependencies.
type Deps struct {
	DB      Pinger
	Log     *slog.Logger
	Version string
	// Static is the built frontend (web.Dist()).
	Static fs.FS
}

// apiPrefixes are the path trees owned by the API (see api/openapi.yaml).
// Unknown paths under them get a JSON 404 instead of the frontend's index.html.
var apiPrefixes = []string{"/auth/", "/jobs", "/jobs/", "/events", "/destinations", "/destinations/", "/admin/", "/media/"}

// New returns the root handler.
func New(d Deps) http.Handler {
	h := &handlers{deps: d}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", h.health)
	mux.HandleFunc("/health", methodNotAllowed("GET, HEAD"))

	for _, p := range apiPrefixes {
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) {
			writeError(w, http.StatusNotFound, "not_found", "No such endpoint.")
		})
	}
	mux.Handle("/", newSPA(d.Static))

	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusForbidden, "cross_origin_request", "Cross-origin request blocked.")
	}))

	var root http.Handler = mux
	root = cop.Handler(root)
	root = securityHeaders(root)
	root = recoverPanics(d.Log, root)
	root = logRequests(d.Log, root)
	return root
}

type handlers struct {
	deps Deps
}

func (h *handlers) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	if err := h.deps.DB.Ping(ctx); err != nil {
		h.deps.Log.Error("health check: database unavailable", "err", err)
		writeError(w, http.StatusServiceUnavailable, "database_unavailable", "The database is not reachable.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": h.deps.Version})
}

// errorBody is the error shape from api/openapi.yaml.
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func methodNotAllowed(allow string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", allow)
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed.")
	}
}
