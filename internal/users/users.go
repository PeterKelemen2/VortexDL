// Package users holds the account rules shared by the CLI and the HTTP API:
// creating users, setting passwords and roles, revoking sessions, and the
// last-admin rule.
package users

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/store"
)

var (
	ErrNotFound        = errors.New("user not found")
	ErrUsernameTaken   = errors.New("username is already taken")
	ErrEmailTaken      = errors.New("email is already used by another account")
	ErrInvalidUsername = errors.New("username must be 3-64 characters: letters, digits, '_' or '-'")
	ErrInvalidEmail    = errors.New("email address is not valid")
	ErrInvalidRole     = errors.New("role must be 'admin' or 'user'")
	// ErrLastAdmin means the change would leave no admin account.
	ErrLastAdmin = errors.New("this is the last admin account; there must always be at least one admin")
)

var usernameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{3,64}$`)

// User is the public view of an account.
type User struct {
	ID            int64
	Username      string
	Email         string // empty when not set
	Role          string
	EmailVerified bool
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func fromRow(u store.User) User {
	return User{
		ID:            u.ID,
		Username:      u.Username,
		Email:         u.Email.String,
		Role:          u.Role,
		EmailVerified: u.EmailVerified,
		CreatedAt:     u.CreatedAt.Time,
		UpdatedAt:     u.UpdatedAt.Time,
	}
}

// Service implements account operations on a store.
type Service struct {
	st  *store.Store
	now func() time.Time
}

// Store returns the underlying store, for read-only lookups by handlers.
func (s *Service) Store() *store.Store { return s.st }

// NewService returns a Service backed by st.
func NewService(st *store.Store) *Service {
	return &Service{st: st, now: time.Now}
}

// ValidateUsername checks the username format.
func ValidateUsername(username string) error {
	if !usernameRE.MatchString(username) {
		return ErrInvalidUsername
	}
	return nil
}

// NormalizeEmail trims and lowercases an email and checks that it is a plain
// address. An empty input returns "" and no error.
func NormalizeEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return "", nil
	}
	a, err := mail.ParseAddress(email)
	if err != nil || a.Address != email || a.Name != "" || len(email) > 255 {
		return "", ErrInvalidEmail
	}
	return email, nil
}

func validateRole(role string) error {
	if role != store.RoleAdmin && role != store.RoleUser {
		return ErrInvalidRole
	}
	return nil
}

func (s *Service) hashChecked(pw string, skipPolicy bool) (string, error) {
	if !skipPolicy {
		if err := password.CheckPolicy(pw); err != nil {
			return "", err
		}
	}
	return password.Hash(pw)
}

// CreateParams describes a new account.
type CreateParams struct {
	Username      string
	Email         string
	Role          string
	Password      string
	EmailVerified bool
	// SkipPolicy creates the account even if the password breaks the policy.
	// Only the CLI's --force sets it, and the audit row records it.
	SkipPolicy bool
}

// Create adds an account.
func (s *Service) Create(ctx context.Context, actor audit.Actor, p CreateParams) (User, error) {
	if err := ValidateUsername(p.Username); err != nil {
		return User{}, err
	}
	email, err := NormalizeEmail(p.Email)
	if err != nil {
		return User{}, err
	}
	if err := validateRole(p.Role); err != nil {
		return User{}, err
	}
	// Hash before the transaction: hashing takes ~100 ms and the write lock
	// is held for the whole transaction.
	hash, err := s.hashChecked(p.Password, p.SkipPolicy)
	if err != nil {
		return User{}, err
	}

	var created store.User
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := store.GetUserByUsername(ctx, tx, p.Username); err == nil {
			return ErrUsernameTaken
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if email != "" {
			if _, err := store.GetUserByEmail(ctx, tx, email); err == nil {
				return ErrEmailTaken
			} else if !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
		now := s.now()
		id, err := store.InsertUser(ctx, tx, store.NewUser{
			Username:      p.Username,
			Email:         sql.NullString{String: email, Valid: email != ""},
			PasswordHash:  hash,
			Role:          p.Role,
			EmailVerified: p.EmailVerified,
			Now:           store.NewTime(now),
		})
		if err != nil {
			return err
		}
		details := map[string]any{"username": p.Username, "role": p.Role}
		if p.SkipPolicy {
			details["password_policy_bypassed"] = true
		}
		if err := audit.Record(ctx, tx, actor, audit.Event{
			Action: audit.UserCreated, TargetType: "user", TargetID: id, Details: details,
		}, now); err != nil {
			return err
		}
		created, err = store.GetUserByID(ctx, tx, id)
		return err
	})
	if err != nil {
		return User{}, err
	}
	return fromRow(created), nil
}

// SetPasswordParams describes a password change made by an admin or the CLI.
type SetPasswordParams struct {
	Username     string
	Password     string
	KeepSessions bool
	SkipPolicy   bool
}

// SetPassword replaces a user's password. Unless KeepSessions is set, every
// session of the user is revoked. It returns the number of revoked sessions.
func (s *Service) SetPassword(ctx context.Context, actor audit.Actor, p SetPasswordParams) (int64, error) {
	hash, err := s.hashChecked(p.Password, p.SkipPolicy)
	if err != nil {
		return 0, err
	}
	var revoked int64
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		u, err := s.lookup(ctx, tx, p.Username)
		if err != nil {
			return err
		}
		now := s.now()
		if err := store.UpdatePasswordHash(ctx, tx, u.ID, hash, store.NewTime(now)); err != nil {
			return err
		}
		if !p.KeepSessions {
			if revoked, err = store.RevokeUserSessions(ctx, tx, u.ID, store.NewTime(now)); err != nil {
				return err
			}
		}
		details := map[string]any{"sessions_revoked": revoked}
		if p.SkipPolicy {
			details["password_policy_bypassed"] = true
		}
		return audit.Record(ctx, tx, actor, audit.Event{
			Action: audit.UserPasswordSet, TargetType: "user", TargetID: u.ID, Details: details,
		}, now)
	})
	return revoked, err
}

// SetRole changes a user's role and revokes their sessions, so the new role
// applies at once. Demoting the last admin returns ErrLastAdmin unless force
// is set. changed is false when the user already had the role.
func (s *Service) SetRole(ctx context.Context, actor audit.Actor, username, role string, force bool) (changed bool, err error) {
	if err := validateRole(role); err != nil {
		return false, err
	}
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		u, err := s.lookup(ctx, tx, username)
		if err != nil {
			return err
		}
		if u.Role == role {
			return nil
		}
		if u.Role == store.RoleAdmin && !force {
			others, err := store.CountAdmins(ctx, tx, u.ID)
			if err != nil {
				return err
			}
			if others == 0 {
				return ErrLastAdmin
			}
		}
		now := s.now()
		if err := store.UpdateRole(ctx, tx, u.ID, role, store.NewTime(now)); err != nil {
			return err
		}
		revoked, err := store.RevokeUserSessions(ctx, tx, u.ID, store.NewTime(now))
		if err != nil {
			return err
		}
		changed = true
		details := map[string]any{"from": u.Role, "to": role, "sessions_revoked": revoked}
		if force {
			details["last_admin_rule_bypassed"] = true
		}
		return audit.Record(ctx, tx, actor, audit.Event{
			Action: audit.UserRoleChanged, TargetType: "user", TargetID: u.ID, Details: details,
		}, now)
	})
	return changed, err
}

// RevokeSessions signs a user out everywhere and returns how many sessions
// were revoked.
func (s *Service) RevokeSessions(ctx context.Context, actor audit.Actor, username string) (int64, error) {
	var revoked int64
	err := s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		u, err := s.lookup(ctx, tx, username)
		if err != nil {
			return err
		}
		now := s.now()
		if revoked, err = store.RevokeUserSessions(ctx, tx, u.ID, store.NewTime(now)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Event{
			Action: audit.UserSessionsRevoked, TargetType: "user", TargetID: u.ID,
			Details: map[string]any{"sessions_revoked": revoked},
		}, now)
	})
	return revoked, err
}

// List returns all users ordered by ID.
func (s *Service) List(ctx context.Context) ([]User, error) {
	rows, err := store.ListUsers(ctx, s.st.R)
	if err != nil {
		return nil, err
	}
	out := make([]User, 0, len(rows))
	for _, r := range rows {
		out = append(out, fromRow(r))
	}
	return out, nil
}

// Get returns one user by username.
func (s *Service) Get(ctx context.Context, username string) (User, error) {
	u, err := s.lookup(ctx, s.st.R, username)
	if err != nil {
		return User{}, err
	}
	return fromRow(u), nil
}

func (s *Service) lookup(ctx context.Context, q store.Querier, username string) (store.User, error) {
	u, err := store.GetUserByUsername(ctx, q, username)
	if errors.Is(err, store.ErrNotFound) {
		return store.User{}, fmt.Errorf("%w: %q", ErrNotFound, username)
	}
	return u, err
}

// BootstrapResult says what BootstrapAdmin did.
type BootstrapResult int

const (
	BootstrapCreated BootstrapResult = iota
	BootstrapSkippedAdminExists
	BootstrapSkippedUsernameTaken
)

// BootstrapAdmin creates the initial admin from environment variables, unless
// an admin already exists. If the username exists as a regular user, it is
// left alone: promoting it is `vortexdl user set-role`.
func (s *Service) BootstrapAdmin(ctx context.Context, username, email, pw string) (BootstrapResult, error) {
	admins, err := store.CountAdmins(ctx, s.st.R, 0)
	if err != nil {
		return 0, err
	}
	if admins > 0 {
		return BootstrapSkippedAdminExists, nil
	}
	_, err = s.Create(ctx, audit.System, CreateParams{
		Username:      username,
		Email:         email,
		Role:          store.RoleAdmin,
		Password:      pw,
		EmailVerified: true,
	})
	if errors.Is(err, ErrUsernameTaken) {
		return BootstrapSkippedUsernameTaken, nil
	}
	if err != nil {
		return 0, err
	}
	return BootstrapCreated, nil
}
