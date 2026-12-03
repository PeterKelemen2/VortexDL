package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/store"
	"github.com/PeterKelemen2/VortexDL/internal/users"
)

// meJSON is the Me schema.
type meJSON struct {
	ID            int64     `json:"id"`
	Username      string    `json:"username"`
	Email         *string   `json:"email"`
	EmailVerified bool      `json:"email_verified"`
	Role          string    `json:"role"`
	ProfileImage  any       `json:"profile_image"` // avatars arrive in phase 5
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

func optEmail(e string) *string {
	if e == "" {
		return nil
	}
	return &e
}

func meFromUser(u users.User) meJSON {
	return meJSON{
		ID: u.ID, Username: u.Username, Email: optEmail(u.Email), EmailVerified: u.EmailVerified,
		Role: u.Role, CreatedAt: u.CreatedAt.UTC(), UpdatedAt: u.UpdatedAt.UTC(),
	}
}

func meFromRow(u store.User) meJSON {
	return meJSON{
		ID: u.ID, Username: u.Username, Email: optEmail(u.Email.String), EmailVerified: u.EmailVerified,
		Role: u.Role, CreatedAt: u.CreatedAt.UTC(), UpdatedAt: u.UpdatedAt.UTC(),
	}
}

// sessionJSON is the Session schema.
type sessionJSON struct {
	ID         int64     `json:"id"`
	DeviceName *string   `json:"device_name"`
	DeviceOS   string    `json:"device_os"`
	UserAgent  *string   `json:"user_agent"`
	IPAddress  *string   `json:"ip_address"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Current    bool      `json:"current"`
}

func sessionFromRow(s store.Session, currentID int64) sessionJSON {
	os := s.DeviceOS.String
	if os == "" {
		os = "other"
	}
	exp := s.IdleExpiresAt.Time
	if s.AbsoluteExpiresAt.Before(exp) {
		exp = s.AbsoluteExpiresAt.Time
	}
	str := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	return sessionJSON{
		ID: s.ID, DeviceName: str(s.DeviceName.String), DeviceOS: os, UserAgent: str(s.UserAgent.String),
		IPAddress: str(s.IPAddress.String), CreatedAt: s.CreatedAt.UTC(), LastSeenAt: s.LastSeenAt.UTC(),
		ExpiresAt: exp.UTC(), Current: s.ID == currentID,
	}
}

// adminUserJSON is the AdminUser schema.
type adminUserJSON struct {
	ID             int64      `json:"id"`
	Username       string     `json:"username"`
	Email          *string    `json:"email"`
	EmailVerified  bool       `json:"email_verified"`
	Role           string     `json:"role"`
	AvatarURL      *string    `json:"avatar_url"`
	ActiveSessions int64      `json:"active_sessions"`
	LastSeenAt     *time.Time `json:"last_seen_at"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// serviceError turns an error from the users package into a response.
// passwordField names the request field a password policy error belongs to.
func (h *handlers) serviceError(w http.ResponseWriter, r *http.Request, err error, passwordField string) {
	var pe *password.PolicyError
	switch {
	case errors.As(err, &pe):
		writeValidation(w, fields{passwordField: pe.Message})
	case errors.Is(err, users.ErrInvalidUsername):
		writeValidation(w, fields{"username": err.Error()})
	case errors.Is(err, users.ErrInvalidEmail), errors.Is(err, users.ErrEmailRequired):
		writeValidation(w, fields{"email": err.Error()})
	case errors.Is(err, users.ErrInvalidRole):
		writeValidation(w, fields{"role": err.Error()})
	case errors.Is(err, users.ErrUsernameTaken):
		writeError(w, http.StatusConflict, "username_taken", "This username is taken.")
	case errors.Is(err, users.ErrEmailTaken):
		writeError(w, http.StatusConflict, "email_taken", "This email address is used by another account.")
	case errors.Is(err, users.ErrNotFound), errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Not found.")
	default:
		h.internalError(w, r, err)
	}
}

func (h *handlers) internalError(w http.ResponseWriter, r *http.Request, err error) {
	h.deps.Log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "internal", "Internal server error.")
}
