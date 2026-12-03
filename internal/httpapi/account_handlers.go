package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/users"
)

func (h *handlers) getMe(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	me := meFromRow(p.User)
	if !h.withProfileImage(w, r, &me) {
		return
	}
	writeJSON(w, http.StatusOK, me)
}

// passwordBackoffKey is the backoff key for current-password checks, so a
// stolen session can't be used to guess the password quickly.
func (h *handlers) passwordBackoffKey(p *auth.Principal) string {
	return "current-password:" + strconv.FormatInt(p.User.ID, 10)
}

// wrongPassword records a failed current-password check and writes the response.
func (h *handlers) wrongPassword(w http.ResponseWriter, key string) {
	h.deps.Limits.Accounts.Fail(key)
	writeError(w, http.StatusForbidden, "wrong_password", "The current password is wrong.")
}

type updateMeRequest struct {
	CurrentPassword string    `json:"current_password"`
	Username        *string   `json:"username"`
	Email           optString `json:"email"`
}

func (h *handlers) updateMe(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var req updateMeRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Username == nil && !req.Email.Set {
		writeValidation(w, fields{"username": "Give a new username or email."})
		return
	}
	key := h.passwordBackoffKey(p)
	if wait := h.deps.Limits.Accounts.Wait(key); wait > 0 {
		writeRateLimited(w, wait)
		return
	}
	upd := users.ProfileUpdate{CurrentPassword: req.CurrentPassword, EmailNeedsVerification: h.emailEnabled()}
	if req.Username != nil {
		name := strings.TrimSpace(*req.Username)
		upd.Username = &name
	}
	if req.Email.Set {
		email := ""
		if !req.Email.Null {
			email = req.Email.Value
		}
		upd.Email = &email
	}
	ci := auth.ClientInfoFrom(r.Context())
	u, emailChanged, err := h.deps.Users.UpdateProfile(r.Context(), p.Actor(ci), p.User.ID, upd)
	if errors.Is(err, users.ErrWrongPassword) {
		h.wrongPassword(w, key)
		return
	}
	if err != nil {
		h.serviceError(w, r, err, "current_password")
		return
	}
	h.deps.Limits.Accounts.Reset(key)
	if emailChanged && h.emailEnabled() {
		h.sendVerification(r.Context(), u.ID)
	}
	me := meFromUser(u)
	if !h.withProfileImage(w, r, &me) {
		return
	}
	writeJSON(w, http.StatusOK, me)
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (h *handlers) changePassword(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var req changePasswordRequest
	if !readJSON(w, r, &req) {
		return
	}
	key := h.passwordBackoffKey(p)
	if wait := h.deps.Limits.Accounts.Wait(key); wait > 0 {
		writeRateLimited(w, wait)
		return
	}
	ci := auth.ClientInfoFrom(r.Context())
	_, err := h.deps.Users.ChangePassword(r.Context(), p.Actor(ci), p.User.ID, req.CurrentPassword, req.NewPassword, p.SessionID)
	var pe *password.PolicyError
	switch {
	case errors.Is(err, users.ErrWrongPassword):
		h.wrongPassword(w, key)
		return
	case errors.As(err, &pe):
		writeValidation(w, fields{"new_password": pe.Message})
		return
	case err != nil:
		h.internalError(w, r, err)
		return
	}
	h.deps.Limits.Accounts.Reset(key)
	// A new token for the current session: whoever might hold the old cookie
	// loses access along with the old password.
	token, expires, err := h.deps.Sessions.Rotate(r.Context(), r, p)
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	h.deps.Sessions.SetCookie(w, r, token, expires)
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) listSessions(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	list, err := h.deps.Sessions.List(r.Context(), p.User.ID)
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	out := make([]sessionJSON, 0, len(list))
	for _, s := range list {
		out = append(out, sessionFromRow(s, p.SessionID))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handlers) revokeOtherSessions(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	ci := auth.ClientInfoFrom(r.Context())
	if _, err := h.deps.Sessions.RevokeOthers(r.Context(), p.Actor(ci), p.User.ID, p.SessionID); err != nil {
		h.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) revokeSession(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, err := strconv.ParseInt(r.PathValue("session_id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "not_found", "No such session.")
		return
	}
	ci := auth.ClientInfoFrom(r.Context())
	action := audit.OwnSessionsRevoked
	if id == p.SessionID {
		action = audit.Logout
	}
	err = h.deps.Sessions.Revoke(r.Context(), p.Actor(ci), p.User.ID, id, action)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "No such session.")
		return
	}
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	if id == p.SessionID {
		h.deps.Sessions.ClearCookie(w, r)
	}
	w.WriteHeader(http.StatusNoContent)
}
