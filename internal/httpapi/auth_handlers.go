package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/users"
)

func clientKey(r *http.Request) string {
	if ip := auth.ClientInfoFrom(r.Context()).IP; ip.IsValid() {
		return ip.String()
	}
	return "unknown"
}

// allow applies a per-IP limiter and writes the 429 itself when it refuses.
func allow(w http.ResponseWriter, r *http.Request, l *auth.Limiter) bool {
	if ok, wait := l.Allow(clientKey(r)); !ok {
		writeRateLimited(w, wait)
		return false
	}
	return true
}

func (h *handlers) setupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := store.CountUsers(r.Context(), h.deps.Users.Store().R)
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"needs_setup": n == 0})
}

type registerRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *handlers) register(w http.ResponseWriter, r *http.Request) {
	if !allow(w, r, h.deps.Limits.Register) {
		return
	}
	var req registerRequest
	if !readJSON(w, r, &req) {
		return
	}
	// Only the first account registers itself (it becomes the admin), like
	// a first-run setup wizard. After that, admins add users.
	ci := auth.ClientInfoFrom(r.Context())
	u, err := h.deps.Users.Register(r.Context(), auth.AnonymousActor(ci), users.RegisterParams{
		Username: strings.TrimSpace(req.Username),
		Password: req.Password,
	})
	if errors.Is(err, users.ErrRegistrationClosed) {
		writeError(w, http.StatusForbidden, "registration_closed", "Setup is done. Ask an admin for an account.")
		return
	}
	if err != nil {
		h.serviceError(w, r, err, "password")
		return
	}

	row, err := store.GetUserByID(r.Context(), h.deps.Users.Store().R, u.ID)
	if err == nil {
		err = h.startSession(w, r, row, audit.Login)
	}
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"user": meFromUser(u)})
}

func (h *handlers) startSession(w http.ResponseWriter, r *http.Request, u store.User, action audit.Action) error {
	token, expires, err := h.deps.Sessions.Create(r.Context(), r, u, action)
	if err != nil {
		return err
	}
	h.deps.Sessions.SetCookie(w, r, token, expires)
	return nil
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *handlers) login(w http.ResponseWriter, r *http.Request) {
	if !allow(w, r, h.deps.Limits.Login) {
		return
	}
	var req loginRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Username == "" || req.Password == "" || len(req.Username) > 255 || len(req.Password) > 1024 {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Wrong username or password.")
		return
	}
	key := "login:" + strings.ToLower(req.Username)
	if wait := h.deps.Limits.Accounts.Wait(key); wait > 0 {
		writeRateLimited(w, wait)
		return
	}
	ci := auth.ClientInfoFrom(r.Context())
	u, err := h.deps.Users.Authenticate(r.Context(), auth.AnonymousActor(ci), req.Username, req.Password)
	if errors.Is(err, users.ErrInvalidCredentials) {
		h.deps.Limits.Accounts.Fail(key)
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "Wrong username or password.")
		return
	}
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	h.deps.Limits.Accounts.Reset(key)
	row, err := store.GetUserByID(r.Context(), h.deps.Users.Store().R, u.ID)
	if err == nil {
		err = h.startSession(w, r, row, audit.Login)
	}
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	me := meFromRow(row)
	if !h.withProfileImage(w, r, &me) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": me})
}

func (h *handlers) logout(w http.ResponseWriter, r *http.Request) {
	if p := auth.PrincipalFrom(r.Context()); p != nil {
		ci := auth.ClientInfoFrom(r.Context())
		err := h.deps.Sessions.Revoke(r.Context(), p.Actor(ci), p.User.ID, p.SessionID, audit.Logout)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			h.internalError(w, r, err)
			return
		}
	}
	h.deps.Sessions.ClearCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}
