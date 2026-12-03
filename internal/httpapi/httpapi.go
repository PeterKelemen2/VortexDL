// Package httpapi is the HTTP layer: routing, middleware, JSON errors, and
// serving the embedded frontend. api/openapi.yaml is the contract.
package httpapi

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/avatars"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/events"
	"github.com/PeterKelemen2/VortexDL/internal/jobs"
	"github.com/PeterKelemen2/VortexDL/internal/mail"
	"github.com/PeterKelemen2/VortexDL/internal/users"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager"
)

// Pinger checks that the database answers.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Deps are the handler's dependencies. Users and Sessions may be nil (only
// /health and the frontend are served then), which keeps small tests small.
type Deps struct {
	DB      Pinger
	Log     *slog.Logger
	Version string
	// Static is the built frontend (web.Dist()).
	Static fs.FS

	Users    *users.Service
	Sessions *auth.Sessions
	Proxies  auth.ProxyResolver
	// Mailer is nil when SMTP isn't configured; email features are then off.
	Mailer *mail.Mailer
	Auth   AuthSettings
	Limits Limits

	// Jobs and Hub serve the download endpoints and /events; both nil
	// leaves them out.
	Jobs *jobs.Service
	Hub  *events.Hub

	// Ytdlp serves /admin/ytdlp*; nil leaves those routes out.
	Ytdlp *manager.Manager

	// Avatars serves /auth/me/avatars* and /media/avatars/*; nil leaves
	// those routes out (and profile_image is always null).
	Avatars *avatars.Service

	// Config is the effective configuration, for GET /admin/settings.
	Config config.Config
}

// AuthSettings are the account-related settings handlers need.
type AuthSettings struct {
	AppName                  string
	RegistrationMode         string
	PublicURL                string
	RequireEmailVerification bool
	EmailVerificationTTL     time.Duration
	PasswordResetTTL         time.Duration
	// CookieSecure is auto, true or false; it also decides HSTS.
	CookieSecure string
}

// Limits throttle unauthenticated endpoints and password guessing.
type Limits struct {
	Login, Register, PasswordReset, EmailVerification *auth.Limiter
	// PerAddress allows one email per address per period, so the forms
	// can't be used to flood someone's inbox.
	PerAddress *auth.Limiter
	// Accounts slows down repeated wrong passwords per account.
	Accounts *auth.Backoff
	// Download limits new jobs per user.
	Download *auth.Limiter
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

	if d.Users != nil && d.Sessions != nil {
		h.routes(mux)
	}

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

	// Outermost first: log, recover, resolve the client, headers, CSRF, session.
	var root http.Handler = mux
	if d.Sessions != nil {
		root = d.Sessions.Middleware(root)
	}
	root = cop.Handler(root)
	root = securityHeaders(d.Auth.CookieSecure, root)
	root = d.Proxies.Middleware(root)
	root = recoverPanics(d.Log, root)
	root = logRequests(d.Log, root)
	return root
}

func (h *handlers) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/setup", h.setupStatus)
	mux.HandleFunc("POST /auth/register", h.register)
	mux.HandleFunc("POST /auth/login", h.login)
	mux.HandleFunc("POST /auth/logout", h.logout)
	mux.HandleFunc("POST /auth/verify-email/request", h.requestEmailVerification)
	mux.HandleFunc("POST /auth/verify-email", h.verifyEmail)
	mux.HandleFunc("POST /auth/password-reset/request", h.requestPasswordReset)
	mux.HandleFunc("POST /auth/password-reset", h.resetPassword)

	mux.HandleFunc("GET /auth/me", h.user(h.getMe))
	mux.HandleFunc("PATCH /auth/me", h.user(h.updateMe))
	mux.HandleFunc("POST /auth/me/password", h.user(h.changePassword))
	mux.HandleFunc("GET /auth/sessions", h.user(h.listSessions))
	mux.HandleFunc("DELETE /auth/sessions", h.user(h.revokeOtherSessions))
	mux.HandleFunc("DELETE /auth/sessions/{session_id}", h.user(h.revokeSession))

	mux.HandleFunc("POST /admin/users", h.admin(h.adminCreateUser))
	h.adminUserRoutes(mux)
	h.adminAuditRoutes(mux)
	if h.deps.Avatars != nil {
		h.avatarRoutes(mux)
	}

	if h.deps.Jobs != nil && h.deps.Hub != nil {
		h.jobRoutes(mux)
	}
	if h.deps.Ytdlp != nil {
		h.ytdlpRoutes(mux)
	}
}

type handlers struct {
	deps Deps
}

// user wraps a handler that needs a signed-in user.
func (h *handlers) user(fn func(http.ResponseWriter, *http.Request, *auth.Principal)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := auth.PrincipalFrom(r.Context())
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Sign in first.")
			return
		}
		fn(w, r, p)
	}
}

// admin wraps a handler that needs a signed-in admin.
func (h *handlers) admin(fn func(http.ResponseWriter, *http.Request, *auth.Principal)) http.HandlerFunc {
	return h.user(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
		if !p.IsAdmin() {
			writeError(w, http.StatusForbidden, "forbidden", "Only admins can do this.")
			return
		}
		fn(w, r, p)
	})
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
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func methodNotAllowed(allow string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Allow", allow)
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed.")
	}
}
