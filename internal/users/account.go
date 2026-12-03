package users

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/store"
)

var (
	// ErrInvalidCredentials is returned for a wrong username or password,
	// without saying which.
	ErrInvalidCredentials = errors.New("wrong username or password")
	ErrWrongPassword      = errors.New("the current password is wrong")
	// ErrRegistrationClosed means users exist and self-registration is off.
	ErrRegistrationClosed = errors.New("registration is closed")
	ErrEmailRequired      = errors.New("an email address is required")
	// ErrInvalidToken covers unknown, used and expired one-time tokens.
	ErrInvalidToken = errors.New("the link is invalid or has expired")
)

// dummyHash is verified against when the username doesn't exist, so a login
// for an unknown user costs the same time as one for a known user.
var dummyHash = sync.OnceValue(func() string {
	h, err := password.Hash("not a real password, only for timing")
	if err != nil {
		panic(err)
	}
	return h
})

// Authenticate checks a username and password. A wrong password and an
// unknown username both return ErrInvalidCredentials, and the failure is
// audited. A legacy hash is replaced with argon2id after a successful login.
func (s *Service) Authenticate(ctx context.Context, actor audit.Actor, username, pw string) (User, error) {
	u, err := store.GetUserByUsername(ctx, s.st.R, username)
	if errors.Is(err, store.ErrNotFound) {
		_, _, _ = password.Verify(dummyHash(), pw)
		s.recordLoginFailure(ctx, actor, 0)
		return User{}, ErrInvalidCredentials
	}
	if err != nil {
		return User{}, err
	}
	ok, rehash, err := password.Verify(u.PasswordHash, pw)
	if err != nil {
		return User{}, err
	}
	if !ok {
		s.recordLoginFailure(ctx, actor, u.ID)
		return User{}, ErrInvalidCredentials
	}
	if rehash {
		if h, err := password.Hash(pw); err == nil {
			// Best effort: a failure here must not block the login.
			_ = store.UpdatePasswordHash(ctx, s.st.W, u.ID, h, store.NewTime(u.UpdatedAt.Time))
		}
	}
	return fromRow(u), nil
}

// recordLoginFailure audits a failed login. The attempted username is only
// recorded through the target ID when it matches an account: people
// sometimes type their password into the username field.
func (s *Service) recordLoginFailure(ctx context.Context, actor audit.Actor, userID int64) {
	ev := audit.Event{Action: audit.LoginFailed}
	if userID != 0 {
		ev.Target = audit.UserTarget(userID)
	} else {
		ev.Details = map[string]any{"reason": "unknown_user"}
	}
	_ = audit.Record(ctx, s.st.W, actor, ev, s.now())
}

// GetByID returns one user.
func (s *Service) GetByID(ctx context.Context, id int64) (User, error) {
	u, err := store.GetUserByID(ctx, s.st.R, id)
	if errors.Is(err, store.ErrNotFound) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	return fromRow(u), nil
}

// RegisterParams describes a self-registration.
type RegisterParams struct {
	Username string
	Email    string
	Password string
	// Open allows registration when users already exist (REGISTRATION_MODE=open).
	Open bool
	// EmailEnabled makes an email address required for users after the first.
	EmailEnabled bool
}

// Register creates an account through the public sign-up form. The first
// account ever becomes an admin; the check and the insert are one
// transaction, so two simultaneous sign-ups can't both become admin.
//
// Only the first account starts with a verified email (whoever sets up the
// server is trusted). Later accounts are unverified until they follow the
// emailed link; whether that blocks login is the caller's policy.
func (s *Service) Register(ctx context.Context, actor audit.Actor, p RegisterParams) (u User, first bool, err error) {
	if !p.Open {
		// Cheap early refusal, so a closed instance doesn't spend an argon2
		// hash on every anonymous request. The transaction below re-checks.
		if n, err := store.CountUsers(ctx, s.st.R); err != nil {
			return User{}, false, err
		} else if n > 0 {
			return User{}, false, ErrRegistrationClosed
		}
	}
	if err := ValidateUsername(p.Username); err != nil {
		return User{}, false, err
	}
	email, err := NormalizeEmail(p.Email)
	if err != nil {
		return User{}, false, err
	}
	hash, err := s.hashChecked(p.Password, false)
	if err != nil {
		return User{}, false, err
	}

	var created store.User
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		n, err := store.CountUsers(ctx, tx)
		if err != nil {
			return err
		}
		first = n == 0
		if !first && !p.Open {
			return ErrRegistrationClosed
		}
		if !first && p.EmailEnabled && email == "" {
			return ErrEmailRequired
		}
		if err := checkUnique(ctx, tx, p.Username, email, 0); err != nil {
			return err
		}
		role, verified := store.RoleUser, false
		if first {
			role, verified = store.RoleAdmin, true
		}
		now := s.now()
		id, err := store.InsertUser(ctx, tx, store.NewUser{
			Username:      p.Username,
			Email:         sql.NullString{String: email, Valid: email != ""},
			PasswordHash:  hash,
			Role:          role,
			EmailVerified: verified,
			Now:           store.NewTime(now),
		})
		if err != nil {
			return err
		}
		self := actor
		self.UserID, self.Username = id, p.Username
		if err := audit.Record(ctx, tx, self, audit.Event{
			Action: audit.Register, Target: audit.UserTarget(id),
			Details: map[string]any{"role": role, "first_user": first},
		}, now); err != nil {
			return err
		}
		created, err = store.GetUserByID(ctx, tx, id)
		return err
	})
	if err != nil {
		return User{}, false, err
	}
	return fromRow(created), first, nil
}

// checkUnique returns ErrUsernameTaken or ErrEmailTaken if another user
// (not selfID) has the username or email.
func checkUnique(ctx context.Context, q store.Querier, username, email string, selfID int64) error {
	if username != "" {
		if u, err := store.GetUserByUsername(ctx, q, username); err == nil && u.ID != selfID {
			return ErrUsernameTaken
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	if email != "" {
		if u, err := store.GetUserByEmail(ctx, q, email); err == nil && u.ID != selfID {
			return ErrEmailTaken
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

// ProfileUpdate is a change to one's own username and/or email. Nil fields
// are left alone; an empty Email removes the address.
type ProfileUpdate struct {
	CurrentPassword string
	Username        *string
	Email           *string
	// EmailNeedsVerification marks a changed email unverified (SMTP is
	// configured, so a verification email can follow).
	EmailNeedsVerification bool
}

// UpdateProfile changes the signed-in user's own username and email after
// checking the current password. emailChanged reports whether the address
// changed, so the caller can send a verification email.
func (s *Service) UpdateProfile(ctx context.Context, actor audit.Actor, userID int64, p ProfileUpdate) (u User, emailChanged bool, err error) {
	var email string
	if p.Email != nil {
		if email, err = NormalizeEmail(*p.Email); err != nil {
			return User{}, false, err
		}
	}
	if p.Username != nil {
		if err := ValidateUsername(*p.Username); err != nil {
			return User{}, false, err
		}
	}
	if err := s.checkPassword(ctx, userID, p.CurrentPassword); err != nil {
		return User{}, false, err
	}

	var updated store.User
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := store.GetUserByID(ctx, tx, userID)
		if err != nil {
			return err
		}
		now := s.now()
		if p.Username != nil && *p.Username != cur.Username {
			if err := checkUnique(ctx, tx, *p.Username, "", userID); err != nil {
				return err
			}
			if err := store.UpdateUsername(ctx, tx, userID, *p.Username, store.NewTime(now)); err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, actor, audit.Event{
				Action: audit.UsernameChanged, Target: audit.UserTarget(userID),
				Details: map[string]any{"from": cur.Username, "to": *p.Username},
			}, now); err != nil {
				return err
			}
		}
		if p.Email != nil && email != cur.Email.String {
			if err := checkUnique(ctx, tx, "", email, userID); err != nil {
				return err
			}
			verified := email == "" || !p.EmailNeedsVerification
			if err := store.UpdateEmail(ctx, tx, userID, sql.NullString{String: email, Valid: email != ""}, verified, store.NewTime(now)); err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, actor, audit.Event{
				Action: audit.EmailChanged, Target: audit.UserTarget(userID),
				Details: map[string]any{"removed": email == ""},
			}, now); err != nil {
				return err
			}
			emailChanged = email != ""
		}
		updated, err = store.GetUserByID(ctx, tx, userID)
		return err
	})
	if err != nil {
		return User{}, false, err
	}
	return fromRow(updated), emailChanged, nil
}

func (s *Service) checkPassword(ctx context.Context, userID int64, pw string) error {
	u, err := store.GetUserByID(ctx, s.st.R, userID)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	ok, _, err := password.Verify(u.PasswordHash, pw)
	if err != nil {
		return err
	}
	if !ok {
		return ErrWrongPassword
	}
	return nil
}

// ChangePassword changes the signed-in user's own password after checking
// the current one, and revokes all of their sessions except keepSessionID.
func (s *Service) ChangePassword(ctx context.Context, actor audit.Actor, userID int64, current, next string, keepSessionID int64) (int64, error) {
	if err := password.CheckPolicy(next); err != nil {
		return 0, err
	}
	if err := s.checkPassword(ctx, userID, current); err != nil {
		return 0, err
	}
	hash, err := password.Hash(next)
	if err != nil {
		return 0, err
	}
	var revoked int64
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		if err := setPassword(ctx, tx, userID, hash, now); err != nil {
			return err
		}
		if revoked, err = store.RevokeOtherSessions(ctx, tx, userID, keepSessionID, store.NewTime(now)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Event{
			Action: audit.PasswordChanged, Target: audit.UserTarget(userID),
			Details: map[string]any{"other_sessions_revoked": revoked},
		}, now)
	})
	return revoked, err
}

// newToken returns a random URL-safe token and the hash stored for it. The
// hash is hex SHA-256, as in the Python backend, so links sent before the
// switch keep working.
func newToken() (token, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token), nil
}

func hashToken(token string) string {
	d := sha256.Sum256([]byte(token))
	return hex.EncodeToString(d[:])
}

// IssueEmailVerification creates a verification token for the user's current
// email and returns it with the user. Only its hash is stored.
func (s *Service) IssueEmailVerification(ctx context.Context, userID int64, ttl time.Duration) (string, User, error) {
	return s.issueToken(ctx, store.TokenEmailVerification, func(q store.Querier) (store.User, error) {
		return store.GetUserByID(ctx, q, userID)
	}, ttl)
}

// IssueEmailVerificationFor is IssueEmailVerification looked up by email. It
// returns ErrNotFound if no account has the address or it is already verified.
func (s *Service) IssueEmailVerificationFor(ctx context.Context, email string, ttl time.Duration) (string, User, error) {
	email, err := NormalizeEmail(email)
	if err != nil || email == "" {
		return "", User{}, ErrNotFound
	}
	return s.issueToken(ctx, store.TokenEmailVerification, func(q store.Querier) (store.User, error) {
		u, err := store.GetUserByEmail(ctx, q, email)
		if err == nil && u.EmailVerified {
			return store.User{}, store.ErrNotFound
		}
		return u, err
	}, ttl)
}

// IssuePasswordReset creates a reset token for the account with this email.
// It returns ErrNotFound if there is none.
func (s *Service) IssuePasswordReset(ctx context.Context, email string, ttl time.Duration) (string, User, error) {
	email, err := NormalizeEmail(email)
	if err != nil || email == "" {
		return "", User{}, ErrNotFound
	}
	return s.issueToken(ctx, store.TokenPasswordReset, func(q store.Querier) (store.User, error) {
		return store.GetUserByEmail(ctx, q, email)
	}, ttl)
}

func (s *Service) issueToken(ctx context.Context, kind string, find func(store.Querier) (store.User, error), ttl time.Duration) (string, User, error) {
	token, hash, err := newToken()
	if err != nil {
		return "", User{}, err
	}
	var u store.User
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		if u, err = find(tx); err != nil {
			return err
		}
		if !u.Email.Valid {
			return store.ErrNotFound
		}
		exp := sql.Null[store.Time]{V: store.NewTime(s.now().Add(ttl)), Valid: true}
		return store.SetToken(ctx, tx, kind, u.ID, hash, exp)
	})
	if errors.Is(err, store.ErrNotFound) {
		return "", User{}, ErrNotFound
	}
	if err != nil {
		return "", User{}, err
	}
	return token, fromRow(u), nil
}

// consumeToken finds the user holding a valid token of this kind and clears
// the token, inside tx.
func (s *Service) consumeToken(ctx context.Context, tx *sql.Tx, kind, token string) (store.User, error) {
	if token == "" {
		return store.User{}, ErrInvalidToken
	}
	u, exp, err := store.GetUserByToken(ctx, tx, kind, hashToken(token))
	if errors.Is(err, store.ErrNotFound) {
		return store.User{}, ErrInvalidToken
	}
	if err != nil {
		return store.User{}, err
	}
	if !exp.Valid || !exp.V.After(s.now()) {
		return store.User{}, ErrInvalidToken
	}
	if err := store.SetToken(ctx, tx, kind, u.ID, "", sql.Null[store.Time]{}); err != nil {
		return store.User{}, err
	}
	return u, nil
}

// VerifyEmail marks the email of the token's owner as verified.
func (s *Service) VerifyEmail(ctx context.Context, actor audit.Actor, token string) error {
	return s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		u, err := s.consumeToken(ctx, tx, store.TokenEmailVerification, token)
		if err != nil {
			return err
		}
		now := s.now()
		if err := store.MarkEmailVerified(ctx, tx, u.ID, store.NewTime(now)); err != nil {
			return err
		}
		self := actor
		self.UserID, self.Username = u.ID, u.Username
		return audit.Record(ctx, tx, self, audit.Event{Action: audit.EmailVerified, Target: audit.UserTarget(u.ID)}, now)
	})
}

// ResetPassword sets a new password with a reset token and revokes every
// session of the user. Following the link also proves the email address, so
// it is marked verified.
func (s *Service) ResetPassword(ctx context.Context, actor audit.Actor, token, next string) error {
	if err := password.CheckPolicy(next); err != nil {
		return err
	}
	hash, err := password.Hash(next)
	if err != nil {
		return err
	}
	return s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		u, err := s.consumeToken(ctx, tx, store.TokenPasswordReset, token)
		if err != nil {
			return err
		}
		now := s.now()
		if err := store.UpdatePasswordHash(ctx, tx, u.ID, hash, store.NewTime(now)); err != nil {
			return err
		}
		if !u.EmailVerified {
			if err := store.MarkEmailVerified(ctx, tx, u.ID, store.NewTime(now)); err != nil {
				return err
			}
		}
		revoked, err := store.RevokeUserSessions(ctx, tx, u.ID, store.NewTime(now))
		if err != nil {
			return err
		}
		self := actor
		self.UserID, self.Username = u.ID, u.Username
		return audit.Record(ctx, tx, self, audit.Event{
			Action: audit.PasswordReset, Target: audit.UserTarget(u.ID),
			Details: map[string]any{"sessions_revoked": revoked},
		}, now)
	})
}

// setPassword stores a new password hash and cancels any pending
// password-reset link: whoever holds an old link (someone with access to
// the mailbox, say) must not be able to undo a password change.
func setPassword(ctx context.Context, tx *sql.Tx, userID int64, hash string, now time.Time) error {
	if err := store.UpdatePasswordHash(ctx, tx, userID, hash, store.NewTime(now)); err != nil {
		return err
	}
	return store.SetToken(ctx, tx, store.TokenPasswordReset, userID, "", sql.Null[store.Time]{})
}
