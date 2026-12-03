package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/mail"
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

func (h *handlers) emailEnabled() bool { return h.deps.Mailer != nil }

func (h *handlers) setupStatus(w http.ResponseWriter, r *http.Request) {
	n, err := store.CountUsers(r.Context(), h.deps.Users.Store().R)
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	needsSetup := n == 0
	mode := h.deps.Auth.RegistrationMode
	writeJSON(w, http.StatusOK, map[string]bool{
		"needs_setup":       needsSetup,
		"registration_open": (needsSetup && mode != config.RegistrationDisabled) || mode == config.RegistrationOpen,
		"email_enabled":     h.emailEnabled(),
	})
}

type registerRequest struct {
	Username string  `json:"username"`
	Password string  `json:"password"`
	Email    *string `json:"email"`
}

func (h *handlers) register(w http.ResponseWriter, r *http.Request) {
	if !allow(w, r, h.deps.Limits.Register) {
		return
	}
	var req registerRequest
	if !readJSON(w, r, &req) {
		return
	}
	if h.deps.Auth.RegistrationMode == config.RegistrationDisabled {
		// Even the first account: with disabled, accounts only come from the
		// CLI or INITIAL_ADMIN_*, so there is no setup window to race for.
		writeError(w, http.StatusForbidden, "registration_closed", "Registration is closed. Ask an admin for an account.")
		return
	}
	email := ""
	if req.Email != nil {
		email = *req.Email
	}
	ci := auth.ClientInfoFrom(r.Context())
	u, _, err := h.deps.Users.Register(r.Context(), auth.AnonymousActor(ci), users.RegisterParams{
		Username:     strings.TrimSpace(req.Username),
		Email:        email,
		Password:     req.Password,
		Open:         h.deps.Auth.RegistrationMode == config.RegistrationOpen,
		EmailEnabled: h.emailEnabled(),
	})
	if errors.Is(err, users.ErrRegistrationClosed) {
		writeError(w, http.StatusForbidden, "registration_closed", "Registration is closed. Ask an admin for an account.")
		return
	}
	if err != nil {
		h.serviceError(w, r, err, "password")
		return
	}

	if !u.EmailVerified && u.Email != "" && h.emailEnabled() {
		h.sendVerification(r.Context(), u.ID)
	}
	verificationRequired := h.verificationRequired(u.Email, u.EmailVerified)
	loggedIn := false
	if !verificationRequired {
		row, err := store.GetUserByID(r.Context(), h.deps.Users.Store().R, u.ID)
		if err == nil {
			err = h.startSession(w, r, row, audit.Login)
		}
		if err != nil {
			h.internalError(w, r, err)
			return
		}
		loggedIn = true
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"user":                  meFromUser(u),
		"logged_in":             loggedIn,
		"verification_required": verificationRequired,
	})
}

// verificationRequired reports whether an account must confirm its email
// before logging in.
func (h *handlers) verificationRequired(email string, verified bool) bool {
	return h.deps.Auth.RequireEmailVerification && h.emailEnabled() && email != "" && !verified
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
	if h.verificationRequired(u.Email, u.EmailVerified) {
		writeError(w, http.StatusForbidden, "email_not_verified", "Confirm your email address first: use the link we sent you.")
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

// link builds an absolute link to a frontend page from PUBLIC_URL. The
// request's Host header is never used, so a forged Host can't redirect a
// reset link to another site.
func (h *handlers) link(page, token string) string {
	return h.deps.Auth.PublicURL + page + "?token=" + url.QueryEscape(token)
}

// sendVerification issues a token and emails it. Errors are logged only: the
// request that triggered it has already succeeded.
func (h *handlers) sendVerification(ctx context.Context, userID int64) {
	token, u, err := h.deps.Users.IssueEmailVerification(ctx, userID, h.deps.Auth.EmailVerificationTTL)
	if err != nil {
		if !errors.Is(err, users.ErrNotFound) {
			h.deps.Log.Error("could not issue verification token", "user_id", userID, "err", err)
		}
		return
	}
	h.mailVerification(u, token)
}

func (h *handlers) mailVerification(u users.User, token string) {
	msg, err := mail.VerificationEmail(h.deps.Auth.AppName, u.Email, u.Username, h.link("/verify-email", token), h.deps.Auth.EmailVerificationTTL)
	if err != nil {
		h.deps.Log.Error("could not render verification email", "err", err)
		return
	}
	h.deps.Mailer.SendAsync(msg)
}

type emailRequest struct {
	Email string `json:"email"`
}

// emailFlowStart is shared by the two "send me a link" endpoints. The
// response never says whether the address has an account.
func (h *handlers) emailFlowStart(w http.ResponseWriter, r *http.Request, limiter *auth.Limiter,
	issue func(ctx context.Context, email string) (string, users.User, error),
	render func(u users.User, token string) (mail.Message, error)) {
	if !h.emailEnabled() {
		writeError(w, http.StatusConflict, "email_disabled", "Email is not set up on this server. Ask an admin.")
		return
	}
	if !allow(w, r, limiter) {
		return
	}
	var req emailRequest
	if !readJSON(w, r, &req) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if ok, _ := h.deps.Limits.PerAddress.Allow(email); ok && email != "" {
		token, u, err := issue(r.Context(), email)
		switch {
		case err == nil:
			if msg, err := render(u, token); err == nil {
				h.deps.Mailer.SendAsync(msg)
			} else {
				h.deps.Log.Error("could not render email", "err", err)
			}
		case !errors.Is(err, users.ErrNotFound):
			h.deps.Log.Error("could not issue email token", "err", err)
		}
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *handlers) requestEmailVerification(w http.ResponseWriter, r *http.Request) {
	ttl := h.deps.Auth.EmailVerificationTTL
	h.emailFlowStart(w, r, h.deps.Limits.EmailVerification,
		func(ctx context.Context, email string) (string, users.User, error) {
			return h.deps.Users.IssueEmailVerificationFor(ctx, email, ttl)
		},
		func(u users.User, token string) (mail.Message, error) {
			return mail.VerificationEmail(h.deps.Auth.AppName, u.Email, u.Username, h.link("/verify-email", token), ttl)
		})
}

func (h *handlers) requestPasswordReset(w http.ResponseWriter, r *http.Request) {
	ttl := h.deps.Auth.PasswordResetTTL
	h.emailFlowStart(w, r, h.deps.Limits.PasswordReset,
		func(ctx context.Context, email string) (string, users.User, error) {
			return h.deps.Users.IssuePasswordReset(ctx, email, ttl)
		},
		func(u users.User, token string) (mail.Message, error) {
			return mail.PasswordResetEmail(h.deps.Auth.AppName, u.Email, u.Username, h.link("/reset-password", token), ttl)
		})
}

type tokenRequest struct {
	Token string `json:"token"`
}

func (h *handlers) verifyEmail(w http.ResponseWriter, r *http.Request) {
	if !allow(w, r, h.deps.Limits.EmailVerification) {
		return
	}
	var req tokenRequest
	if !readJSON(w, r, &req) {
		return
	}
	err := h.deps.Users.VerifyEmail(r.Context(), auth.AnonymousActor(auth.ClientInfoFrom(r.Context())), req.Token)
	if errors.Is(err, users.ErrInvalidToken) {
		writeError(w, http.StatusBadRequest, "invalid_token", "This link is invalid or has expired.")
		return
	}
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type resetPasswordRequest struct {
	Token       string `json:"token"`
	NewPassword string `json:"new_password"`
}

func (h *handlers) resetPassword(w http.ResponseWriter, r *http.Request) {
	if !allow(w, r, h.deps.Limits.PasswordReset) {
		return
	}
	var req resetPasswordRequest
	if !readJSON(w, r, &req) {
		return
	}
	err := h.deps.Users.ResetPassword(r.Context(), auth.AnonymousActor(auth.ClientInfoFrom(r.Context())), req.Token, req.NewPassword)
	if errors.Is(err, users.ErrInvalidToken) {
		writeError(w, http.StatusBadRequest, "invalid_token", "This link is invalid or has expired.")
		return
	}
	if err != nil {
		h.serviceError(w, r, err, "new_password")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
