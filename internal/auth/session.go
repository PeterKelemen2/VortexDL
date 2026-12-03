package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/store"
)

// Cookie names. The __Host- prefix makes the browser enforce Secure, Path=/
// and no Domain, but browsers only accept it over HTTPS.
const (
	CookieSecureName = "__Host-vdl_session"
	CookiePlainName  = "vdl_session"
)

// touchInterval limits how often a request writes last_seen_at.
const touchInterval = 5 * time.Minute

// Principal is the signed-in user of a request.
type Principal struct {
	SessionID int64
	User      store.User
}

// IsAdmin reports whether the user has the admin role.
func (p *Principal) IsAdmin() bool { return p.User.Role == store.RoleAdmin }

// Actor returns the audit actor for this user at this client.
func (p *Principal) Actor(ci ClientInfo) audit.Actor {
	return audit.Actor{Type: audit.ActorUser, UserID: p.User.ID, Username: p.User.Username, IP: ipString(ci)}
}

func ipString(ci ClientInfo) string {
	if ci.IP.IsValid() {
		return ci.IP.String()
	}
	return ""
}

// AnonymousActor is the audit actor for a request without a session.
func AnonymousActor(ci ClientInfo) audit.Actor {
	return audit.Actor{Type: audit.ActorUser, IP: ipString(ci)}
}

// Sessions creates, checks and revokes sessions and manages the cookie.
type Sessions struct {
	st *store.Store
	// IdleTimeout ends a session after this long without requests.
	IdleTimeout time.Duration
	// MaxLifetime ends a session this long after login, however active.
	MaxLifetime time.Duration
	// CookieSecure is "auto" (follow ClientInfo.Secure), "true" or "false".
	CookieSecure string
	Log          *slog.Logger
	now          func() time.Time
}

// NewSessions returns a session manager.
func NewSessions(st *store.Store, idle, max time.Duration, cookieSecure string, log *slog.Logger) *Sessions {
	return &Sessions{st: st, IdleTimeout: idle, MaxLifetime: max, CookieSecure: cookieSecure, Log: log, now: time.Now}
}

func hashToken(token string) []byte {
	d := sha256.Sum256([]byte(token))
	return d[:]
}

// Create starts a session for userID and returns the token for the cookie.
// If action is not empty, an audit event is written in the same transaction.
func (m *Sessions) Create(ctx context.Context, r *http.Request, user store.User, action audit.Action) (string, time.Time, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	ci := ClientInfoFrom(r.Context())
	ua := r.UserAgent()
	if len(ua) > 512 {
		ua = ua[:512]
	}
	now := m.now()
	abs := now.Add(m.MaxLifetime)
	err := m.st.WriteTx(ctx, func(tx *sql.Tx) error {
		id, err := store.InsertSession(ctx, tx, store.NewSession{
			UserID:            user.ID,
			TokenHash:         hashToken(token),
			UserAgent:         ua,
			DeviceName:        DeviceName(ua),
			DeviceOS:          DeviceOS(ua),
			IPAddress:         ipString(ci),
			Now:               store.NewTime(now),
			IdleExpiresAt:     store.NewTime(minTime(now.Add(m.IdleTimeout), abs)),
			AbsoluteExpiresAt: store.NewTime(abs),
		})
		if err != nil || action == "" {
			return err
		}
		p := Principal{SessionID: id, User: user}
		return audit.Record(ctx, tx, p.Actor(ci), audit.Event{
			Action: action, Target: audit.UserTarget(user.ID),
			Details: map[string]any{"session_id": id},
		}, now)
	})
	return token, abs, err
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// Authenticate returns the Principal for a session token. It also extends
// the idle expiry, writing at most once per touchInterval per session.
func (m *Sessions) Authenticate(ctx context.Context, token string) (*Principal, error) {
	if token == "" {
		return nil, store.ErrNotFound
	}
	now := m.now()
	s, u, err := store.GetActiveSession(ctx, m.st.R, hashToken(token), store.NewTime(now))
	if err != nil {
		return nil, err
	}
	if now.Sub(s.LastSeenAt.Time) >= touchInterval {
		idle := minTime(now.Add(m.IdleTimeout), s.AbsoluteExpiresAt.Time)
		if err := store.TouchSession(ctx, m.st.W, s.ID, store.NewTime(now), store.NewTime(idle)); err != nil && m.Log != nil {
			m.Log.Warn("could not update session activity", "session_id", s.ID, "err", err)
		}
	}
	return &Principal{SessionID: s.ID, User: u}, nil
}

// Rotate replaces a session with a fresh one (new token, new lifetime), for
// example after a password change, and returns the new token.
func (m *Sessions) Rotate(ctx context.Context, r *http.Request, p *Principal) (string, time.Time, error) {
	if err := store.RevokeSession(ctx, m.st.W, p.User.ID, p.SessionID, store.NewTime(m.now())); err != nil &&
		!errors.Is(err, store.ErrNotFound) {
		return "", time.Time{}, err
	}
	return m.Create(ctx, r, p.User, "")
}

// Revoke ends one of a user's sessions and audits it with action (Logout for
// the session's own logout, OwnSessionsRevoked otherwise). It returns
// store.ErrNotFound if the session isn't the user's or is already over.
func (m *Sessions) Revoke(ctx context.Context, actor audit.Actor, userID, sessionID int64, action audit.Action) error {
	return m.st.WriteTx(ctx, func(tx *sql.Tx) error {
		now := m.now()
		if err := store.RevokeSession(ctx, tx, userID, sessionID, store.NewTime(now)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Event{
			Action: action, Target: audit.UserTarget(userID),
			Details: map[string]any{"session_id": sessionID},
		}, now)
	})
}

// RevokeOthers ends all of a user's sessions except keepID and audits it.
func (m *Sessions) RevokeOthers(ctx context.Context, actor audit.Actor, userID, keepID int64) (int64, error) {
	var n int64
	err := m.st.WriteTx(ctx, func(tx *sql.Tx) error {
		now := m.now()
		var err error
		if n, err = store.RevokeOtherSessions(ctx, tx, userID, keepID, store.NewTime(now)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Event{
			Action: audit.OwnSessionsRevoked, Target: audit.UserTarget(userID),
			Details: map[string]any{"sessions_revoked": n},
		}, now)
	})
	return n, err
}

// List returns a user's active sessions.
func (m *Sessions) List(ctx context.Context, userID int64) ([]store.Session, error) {
	return store.ListActiveSessions(ctx, m.st.R, userID, store.NewTime(m.now()))
}

// Cleanup deletes expired sessions and ones revoked over a day ago.
func (m *Sessions) Cleanup(ctx context.Context) (int64, error) {
	now := m.now()
	return store.DeleteStaleSessions(ctx, m.st.W, store.NewTime(now), store.NewTime(now.Add(-24*time.Hour)))
}

func (m *Sessions) secure(r *http.Request) bool {
	switch m.CookieSecure {
	case "true":
		return true
	case "false":
		return false
	}
	return ClientInfoFrom(r.Context()).Secure
}

// SetCookie sends the session cookie.
func (m *Sessions) SetCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	secure := m.secure(r)
	name := CookiePlainName
	if secure {
		name = CookieSecureName
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    token,
		Path:     "/",
		Expires:  expires.UTC(),
		MaxAge:   int(time.Until(expires).Seconds()),
		Secure:   secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearCookie removes the session cookie under both names.
func (m *Sessions) ClearCookie(w http.ResponseWriter, r *http.Request) {
	for _, c := range []struct {
		name   string
		secure bool
	}{{CookiePlainName, false}, {CookieSecureName, true}} {
		if c.secure && !m.secure(r) {
			continue // a browser rejects a Secure cookie over plain HTTP
		}
		http.SetCookie(w, &http.Cookie{
			Name: c.name, Value: "", Path: "/", MaxAge: -1,
			Secure: c.secure, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		})
	}
}

// TokenFromRequest returns the session token, preferring the __Host- cookie.
func TokenFromRequest(r *http.Request) string {
	for _, name := range []string{CookieSecureName, CookiePlainName} {
		if c, err := r.Cookie(name); err == nil && c.Value != "" {
			return c.Value
		}
	}
	return ""
}

type principalKey struct{}

// PrincipalFrom returns the signed-in user, or nil.
func PrincipalFrom(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalKey{}).(*Principal)
	return p
}

// Middleware attaches the Principal to requests with a valid session
// cookie. It never rejects a request; handlers decide what needs a session.
func (m *Sessions) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := TokenFromRequest(r)
		if token == "" {
			next.ServeHTTP(w, r)
			return
		}
		p, err := m.Authenticate(r.Context(), token)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) && m.Log != nil {
				m.Log.Error("session lookup failed", "err", err)
			}
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
	})
}
