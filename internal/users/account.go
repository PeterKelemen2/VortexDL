package users

import (
	"context"
	"database/sql"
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
	Password string
	// Open allows registration when users already exist (REGISTRATION_MODE=open).
	Open bool
}

// Register creates an account through the public sign-up form. The first
// account ever becomes an admin; the check and the insert are one
// transaction, so two simultaneous sign-ups can't both become admin.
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
		if err := checkUnique(ctx, tx, p.Username, 0); err != nil {
			return err
		}
		role := store.RoleUser
		if first {
			role = store.RoleAdmin
		}
		now := s.now()
		id, err := store.InsertUser(ctx, tx, store.NewUser{
			Username:     p.Username,
			PasswordHash: hash,
			Role:         role,
			Now:          store.NewTime(now),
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

// checkUnique returns ErrUsernameTaken if another user (not selfID) has the
// username.
func checkUnique(ctx context.Context, q store.Querier, username string, selfID int64) error {
	if u, err := store.GetUserByUsername(ctx, q, username); err == nil && u.ID != selfID {
		return ErrUsernameTaken
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return nil
}

// ProfileUpdate is a change to one's own username.
type ProfileUpdate struct {
	CurrentPassword string
	Username        string
}

// UpdateProfile changes the signed-in user's own username after checking
// the current password.
func (s *Service) UpdateProfile(ctx context.Context, actor audit.Actor, userID int64, p ProfileUpdate) (User, error) {
	if err := ValidateUsername(p.Username); err != nil {
		return User{}, err
	}
	if err := s.checkPassword(ctx, userID, p.CurrentPassword); err != nil {
		return User{}, err
	}

	var updated store.User
	err := s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		cur, err := store.GetUserByID(ctx, tx, userID)
		if err != nil {
			return err
		}
		now := s.now()
		if p.Username != cur.Username {
			if err := checkUnique(ctx, tx, p.Username, userID); err != nil {
				return err
			}
			if err := store.UpdateUsername(ctx, tx, userID, p.Username, store.NewTime(now)); err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, actor, audit.Event{
				Action: audit.UsernameChanged, Target: audit.UserTarget(userID),
				Details: map[string]any{"from": cur.Username, "to": p.Username},
			}, now); err != nil {
				return err
			}
		}
		updated, err = store.GetUserByID(ctx, tx, userID)
		return err
	})
	if err != nil {
		return User{}, err
	}
	return fromRow(updated), nil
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

// setPassword stores a new password hash.
func setPassword(ctx context.Context, tx *sql.Tx, userID int64, hash string, now time.Time) error {
	return store.UpdatePasswordHash(ctx, tx, userID, hash, store.NewTime(now))
}
