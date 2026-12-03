package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/avatars"
	"github.com/PeterKelemen2/VortexDL/internal/jobs"
	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/users"
)

// adminUserRoutes registers GET /admin/users, GET/PATCH/DELETE
// /admin/users/{user_id}, POST /admin/users/{user_id}/password and DELETE
// /admin/users/{user_id}/sessions.
//
// Revoked sessions stop working at once: every request looks its session
// up. An open event stream re-checks its session on every heartbeat and
// ends with session_revoked, as for any other revocation.
func (h *handlers) adminUserRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/users", h.admin(h.adminListUsers))
	mux.HandleFunc("GET /admin/users/{user_id}", h.admin(h.adminGetUser))
	mux.HandleFunc("PATCH /admin/users/{user_id}", h.admin(h.adminUpdateUser))
	mux.HandleFunc("DELETE /admin/users/{user_id}", h.admin(h.adminDeleteUser))
	mux.HandleFunc("POST /admin/users/{user_id}/password", h.admin(h.adminSetUserPassword))
	mux.HandleFunc("DELETE /admin/users/{user_id}/sessions", h.admin(h.adminRevokeUserSessions))
}

// adminUserFrom builds the AdminUser schema. avatar_url is null when the
// user has no active image or avatars are off.
func (h *handlers) adminUserFrom(u users.AdminUser) adminUserJSON {
	out := adminUserJSON{
		ID: u.ID, Username: u.Username, Email: optEmail(u.Email), EmailVerified: u.EmailVerified,
		Role: u.Role, ActiveSessions: u.ActiveSessions, CreatedAt: u.CreatedAt.UTC(), UpdatedAt: u.UpdatedAt.UTC(),
	}
	if u.LastSeenAt != nil {
		t := u.LastSeenAt.UTC()
		out.LastSeenAt = &t
	}
	if u.AvatarID != 0 && h.deps.Avatars != nil {
		url := avatars.URL(u.AvatarID, "avatar", u.AvatarUpdatedAt)
		out.AvatarURL = &url
	}
	return out
}

// adminError writes the response for an error from the users package.
func (h *handlers) adminError(w http.ResponseWriter, r *http.Request, err error, passwordField string) {
	switch {
	case errors.Is(err, users.ErrConfirmationMismatch):
		writeError(w, http.StatusUnprocessableEntity, "confirmation_mismatch", "The confirmation doesn't match the user's current username.")
	case errors.Is(err, users.ErrLastAdmin):
		writeError(w, http.StatusConflict, "last_admin", "This is the last admin account; there must always be at least one admin.")
	case errors.Is(err, users.ErrCannotDeleteSelf):
		writeError(w, http.StatusConflict, "cannot_delete_self", "You can't delete your own account.")
	default:
		h.serviceError(w, r, err, passwordField)
	}
}

func userNotFound(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "not_found", "No such user.")
}

// writeAdminUser responds with the current state of user id.
func (h *handlers) writeAdminUser(w http.ResponseWriter, r *http.Request, status int, id int64) {
	u, err := h.deps.Users.AdminGet(r.Context(), id)
	if err != nil {
		h.adminError(w, r, err, "")
		return
	}
	writeJSON(w, status, h.adminUserFrom(u))
}

type adminUserPage struct {
	Items    []adminUserJSON `json:"items"`
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
}

func (h *handlers) adminListUsers(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	page, size, f := paging(r, 20, 100)
	q := r.URL.Query().Get("q")
	if utf8.RuneCountInString(q) > 255 {
		f["q"] = "must be at most 255 characters"
	}
	if len(f) > 0 {
		writeValidation(w, f)
		return
	}
	list, total, err := h.deps.Users.AdminList(r.Context(), strings.TrimSpace(q), page, size)
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	items := make([]adminUserJSON, len(list))
	for i, u := range list {
		items[i] = h.adminUserFrom(u)
	}
	writeJSON(w, http.StatusOK, adminUserPage{Items: items, Total: total, Page: page, PageSize: size})
}

func (h *handlers) adminGetUser(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	id, ok := pathID(r, "user_id")
	if !ok {
		userNotFound(w)
		return
	}
	h.writeAdminUser(w, r, http.StatusOK, id)
}

type adminUpdateRequest struct {
	ConfirmUsername string    `json:"confirm_username"`
	Username        *string   `json:"username"`
	Email           optString `json:"email"`
	Role            *string   `json:"role"`
}

func (h *handlers) adminUpdateUser(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "user_id")
	if !ok {
		userNotFound(w)
		return
	}
	var req adminUpdateRequest
	if !readJSON(w, r, &req) {
		return
	}
	f := fields{}
	if req.ConfirmUsername == "" {
		f["confirm_username"] = "Type the user's current username to confirm."
	}
	if req.Username == nil && !req.Email.Set && req.Role == nil {
		f["username"] = "Give a new username, email or role."
	}
	if len(f) > 0 {
		writeValidation(w, f)
		return
	}
	upd := users.AdminUpdate{ConfirmUsername: req.ConfirmUsername, Role: req.Role}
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
	if _, err := h.deps.Users.AdminUpdate(r.Context(), p.Actor(ci), id, upd); err != nil {
		h.adminError(w, r, err, "")
		return
	}
	h.recheckStreams(id)
	h.writeAdminUser(w, r, http.StatusOK, id)
}

// recheckStreams makes the user's open event streams re-check their
// session now: a role change, a password set, a sign-out or a deletion
// takes effect on them at once, not at the next heartbeat.
func (h *handlers) recheckStreams(userID int64) {
	if h.deps.Hub != nil {
		h.deps.Hub.Recheck(userID)
	}
}

func (h *handlers) adminDeleteUser(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "user_id")
	if !ok {
		userNotFound(w)
		return
	}
	confirm := r.URL.Query().Get("confirm_username")
	if confirm == "" {
		writeValidation(w, fields{"confirm_username": "Type the user's username to confirm."})
		return
	}
	// Once the checks pass, the deletion runs to the end even if the
	// client goes away.
	ctx := context.WithoutCancel(r.Context())
	ci := auth.ClientInfoFrom(r.Context())
	stopJobs := func(ctx context.Context) error {
		if h.deps.Jobs == nil {
			return nil
		}
		err := h.deps.Jobs.StopUserJobs(ctx, id)
		if errors.Is(err, jobs.ErrJobsStillRunning) {
			// Safe to go on: such a job can no longer record anything.
			h.deps.Log.Warn("delete user: a job was still stopping", "user_id", id)
			return nil
		}
		return err
	}
	if _, err := h.deps.Users.AdminDelete(ctx, p.Actor(ci), id, confirm, stopJobs); err != nil {
		h.adminError(w, r, err, "")
		return
	}
	h.recheckStreams(id)
	// The rows are gone; a failure from here on only leaves files behind
	// (the jobs janitor removes device folders without a user later).
	if h.deps.Jobs != nil {
		if err := h.deps.Jobs.RemoveUserFiles(id); err != nil {
			h.deps.Log.Error("delete user: remove device downloads", "user_id", id, "err", err)
		}
	}
	if h.deps.Avatars != nil {
		if err := h.deps.Avatars.RemoveUserFiles(id); err != nil {
			h.deps.Log.Error("delete user: remove profile images", "user_id", id, "err", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

type adminSetPasswordRequest struct {
	ConfirmUsername string  `json:"confirm_username"`
	NewPassword     *string `json:"new_password"`
	Generate        bool    `json:"generate"`
}

type adminSetPasswordResponse struct {
	GeneratedPassword string `json:"generated_password,omitempty"`
}

func (h *handlers) adminSetUserPassword(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "user_id")
	if !ok {
		userNotFound(w)
		return
	}
	var req adminSetPasswordRequest
	if !readJSON(w, r, &req) {
		return
	}
	f := fields{}
	if req.ConfirmUsername == "" {
		f["confirm_username"] = "Type the user's current username to confirm."
	}
	if (req.NewPassword != nil) == req.Generate {
		f["new_password"] = "Give either new_password or generate: true."
	}
	if len(f) > 0 {
		writeValidation(w, f)
		return
	}
	var pw string
	if req.Generate {
		var err error
		if pw, err = password.Generate(); err != nil {
			h.internalError(w, r, err)
			return
		}
	} else {
		pw = *req.NewPassword
	}
	ci := auth.ClientInfoFrom(r.Context())
	if _, err := h.deps.Users.AdminSetPassword(r.Context(), p.Actor(ci), id, req.ConfirmUsername, pw, req.Generate); err != nil {
		h.adminError(w, r, err, "new_password")
		return
	}
	h.recheckStreams(id)
	var resp adminSetPasswordResponse
	if req.Generate {
		resp.GeneratedPassword = pw
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *handlers) adminRevokeUserSessions(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "user_id")
	if !ok {
		userNotFound(w)
		return
	}
	ci := auth.ClientInfoFrom(r.Context())
	if _, err := h.deps.Users.AdminRevokeSessions(r.Context(), p.Actor(ci), id); err != nil {
		h.adminError(w, r, err, "")
		return
	}
	h.recheckStreams(id)
	w.WriteHeader(http.StatusNoContent)
}
