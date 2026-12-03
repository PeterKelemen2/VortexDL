package users

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/store"
)

var (
	// ErrConfirmationMismatch means confirm_username isn't the user's
	// current username.
	ErrConfirmationMismatch = errors.New("the confirmation doesn't match the user's current username")
	// ErrCannotDeleteSelf means an admin tried to delete their own account.
	ErrCannotDeleteSelf = errors.New("you can't delete your own account")
)

// AdminUser is a user as the admin API shows it.
type AdminUser struct {
	User
	ActiveSessions int64
	LastSeenAt     *time.Time // nil when the user never signed in (or the sessions were cleaned up)
	// AvatarID is the active profile image, 0 when there is none.
	AvatarID        int64
	AvatarUpdatedAt time.Time
}

func fromAdminRow(r store.AdminUser) AdminUser {
	a := AdminUser{User: fromRow(r.User), ActiveSessions: r.ActiveSessions}
	if r.LastSeenAt.Valid {
		t := r.LastSeenAt.V.Time
		a.LastSeenAt = &t
	}
	if r.AvatarID.Valid {
		a.AvatarID = r.AvatarID.Int64
		if r.AvatarUpdatedAt.Valid {
			a.AvatarUpdatedAt = r.AvatarUpdatedAt.V.Time
		}
	}
	return a
}

// AdminList returns a page of users ordered by ID and the number of users
// that match search (a case-insensitive substring of username or email).
func (s *Service) AdminList(ctx context.Context, search string, page, pageSize int) ([]AdminUser, int, error) {
	rows, total, err := store.ListAdminUsers(ctx, s.st.R, search, store.NewTime(s.now()), pageSize, (page-1)*pageSize)
	if err != nil {
		return nil, 0, err
	}
	out := make([]AdminUser, len(rows))
	for i, r := range rows {
		out[i] = fromAdminRow(r)
	}
	return out, total, nil
}

// AdminGet returns one user.
func (s *Service) AdminGet(ctx context.Context, id int64) (AdminUser, error) {
	r, err := store.GetAdminUser(ctx, s.st.R, id, store.NewTime(s.now()))
	if errors.Is(err, store.ErrNotFound) {
		return AdminUser{}, ErrNotFound
	}
	if err != nil {
		return AdminUser{}, err
	}
	return fromAdminRow(r), nil
}

// loadConfirmed loads user id and checks the confirmation against the
// current username, inside tx.
func loadConfirmed(ctx context.Context, q store.Querier, id int64, confirm string) (store.User, error) {
	u, err := store.GetUserByID(ctx, q, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.User{}, ErrNotFound
	}
	if err != nil {
		return store.User{}, err
	}
	if confirm != u.Username {
		return store.User{}, ErrConfirmationMismatch
	}
	return u, nil
}

// checkNotLastAdmin returns ErrLastAdmin if u is an admin and no other
// admin exists. Call it inside the transaction that demotes or deletes u:
// write transactions are serialised (BEGIN IMMEDIATE), so two admins
// demoting each other can't both pass.
func checkNotLastAdmin(ctx context.Context, q store.Querier, u store.User) error {
	if u.Role != store.RoleAdmin {
		return nil
	}
	others, err := store.CountAdmins(ctx, q, u.ID)
	if err != nil {
		return err
	}
	if others == 0 {
		return ErrLastAdmin
	}
	return nil
}

// AdminUpdate is an admin's change to a user. Nil fields are left alone;
// an empty Email removes the address.
type AdminUpdate struct {
	// ConfirmUsername must equal the user's current username.
	ConfirmUsername string
	Username        *string
	Email           *string
	Role            *string
}

// AdminUpdateResult says what AdminUpdate changed.
type AdminUpdateResult struct {
	// RoleChanged is true when the role changed; every session of the user
	// was then revoked.
	RoleChanged     bool
	SessionsRevoked int64
}

// AdminUpdate renames a user, changes or removes their email, or changes
// their role. Only fields that differ from the current values count: a
// request that changes nothing succeeds and audits nothing.
//
// An email an admin sets counts as verified, like on accounts admins
// create. A role change revokes all of the user's sessions, and demoting
// the last admin returns ErrLastAdmin.
func (s *Service) AdminUpdate(ctx context.Context, actor audit.Actor, id int64, p AdminUpdate) (AdminUpdateResult, error) {
	var res AdminUpdateResult
	if p.Username != nil {
		if err := ValidateUsername(*p.Username); err != nil {
			return res, err
		}
	}
	var email string
	if p.Email != nil {
		var err error
		if email, err = NormalizeEmail(*p.Email); err != nil {
			return res, err
		}
	}
	if p.Role != nil {
		if err := validateRole(*p.Role); err != nil {
			return res, err
		}
	}

	err := s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		res = AdminUpdateResult{}
		u, err := loadConfirmed(ctx, tx, id, p.ConfirmUsername)
		if err != nil {
			return err
		}
		now := s.now()
		var changed []string
		details := map[string]any{}
		if p.Username != nil && *p.Username != u.Username {
			if err := checkUnique(ctx, tx, *p.Username, "", id); err != nil {
				return err
			}
			if err := store.UpdateUsername(ctx, tx, id, *p.Username, store.NewTime(now)); err != nil {
				return err
			}
			changed = append(changed, "username")
			details["old_username"], details["new_username"] = u.Username, *p.Username
		}
		if p.Email != nil && email != u.Email.String {
			if err := checkUnique(ctx, tx, "", email, id); err != nil {
				return err
			}
			if err := store.UpdateEmail(ctx, tx, id, sql.NullString{String: email, Valid: email != ""}, true, store.NewTime(now)); err != nil {
				return err
			}
			// A reset link sent to the old address must not keep working.
			if err := store.SetToken(ctx, tx, store.TokenPasswordReset, id, "", sql.Null[store.Time]{}); err != nil {
				return err
			}
			changed = append(changed, "email")
			details["email_removed"] = email == ""
		}
		if len(changed) > 0 {
			details["fields"] = changed
			if err := audit.Record(ctx, tx, actor, audit.Event{
				Action: audit.UserUpdated, Target: audit.UserTarget(id), Details: details,
			}, now); err != nil {
				return err
			}
		}
		if p.Role != nil && *p.Role != u.Role {
			if err := checkNotLastAdmin(ctx, tx, u); err != nil {
				return err
			}
			if err := store.UpdateRole(ctx, tx, id, *p.Role, store.NewTime(now)); err != nil {
				return err
			}
			// The new role applies at once: the user signs in again.
			revoked, err := store.RevokeUserSessions(ctx, tx, id, store.NewTime(now))
			if err != nil {
				return err
			}
			res.RoleChanged, res.SessionsRevoked = true, revoked
			if err := audit.Record(ctx, tx, actor, audit.Event{
				Action: audit.UserRoleChanged, Target: audit.UserTarget(id),
				Details: map[string]any{"from": u.Role, "to": *p.Role, "sessions_revoked": revoked},
			}, now); err != nil {
				return err
			}
		}
		return nil
	})
	return res, err
}

// AdminSetPassword replaces a user's password and revokes all of their
// sessions. generated only goes into the audit row (never the password).
// It returns the number of revoked sessions.
func (s *Service) AdminSetPassword(ctx context.Context, actor audit.Actor, id int64, confirm, pw string, generated bool) (int64, error) {
	hash, err := s.hashChecked(pw, false)
	if err != nil {
		return 0, err
	}
	var revoked int64
	err = s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := loadConfirmed(ctx, tx, id, confirm); err != nil {
			return err
		}
		now := s.now()
		if err := setPassword(ctx, tx, id, hash, now); err != nil {
			return err
		}
		if revoked, err = store.RevokeUserSessions(ctx, tx, id, store.NewTime(now)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Event{
			Action: audit.UserPasswordSet, Target: audit.UserTarget(id),
			Details: map[string]any{"generated": generated, "sessions_revoked": revoked},
		}, now)
	})
	return revoked, err
}

// AdminRevokeSessions signs user id out everywhere and returns how many
// sessions were revoked. The audit row is written even when there were none.
func (s *Service) AdminRevokeSessions(ctx context.Context, actor audit.Actor, id int64) (int64, error) {
	var revoked int64
	err := s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := store.GetUserByID(ctx, tx, id); errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		now := s.now()
		var err error
		if revoked, err = store.RevokeUserSessions(ctx, tx, id, store.NewTime(now)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, audit.Event{
			Action: audit.UserSessionsRevoked, Target: audit.UserTarget(id),
			Details: map[string]any{"sessions_revoked": revoked},
		}, now)
	})
	return revoked, err
}

// checkDelete applies the delete rules to user id.
func checkDelete(ctx context.Context, q store.Querier, actor audit.Actor, id int64, confirm string) (store.User, error) {
	u, err := loadConfirmed(ctx, q, id, confirm)
	if err != nil {
		return store.User{}, err
	}
	if actor.UserID == id {
		return store.User{}, ErrCannotDeleteSelf
	}
	if err := checkNotLastAdmin(ctx, q, u); err != nil {
		return store.User{}, err
	}
	return u, nil
}

// AdminDelete deletes user id and every row that belongs to them, in one
// transaction with its audit row. Audit rows stay.
//
// The rules (confirmation, not oneself, not the last admin) are checked
// first; then prepare runs (the caller stops the user's jobs there); then
// the transaction checks the rules again and deletes. Files are the
// caller's job once AdminDelete returns: the rows that pointed at them are
// gone by then.
func (s *Service) AdminDelete(ctx context.Context, actor audit.Actor, id int64, confirm string, prepare func(context.Context) error) (User, error) {
	if _, err := checkDelete(ctx, s.st.R, actor, id, confirm); err != nil {
		return User{}, err
	}
	if prepare != nil {
		if err := prepare(ctx); err != nil {
			return User{}, err
		}
	}
	var deleted store.User
	err := s.st.WriteTx(ctx, func(tx *sql.Tx) error {
		u, err := checkDelete(ctx, tx, actor, id, confirm)
		if err != nil {
			return err
		}
		if err := store.DeleteUserData(ctx, tx, id); err != nil {
			return err
		}
		deleted = u
		return audit.Record(ctx, tx, actor, audit.Event{
			Action: audit.UserDeleted, Target: audit.UserTarget(id),
			Details: map[string]any{"username": u.Username},
		}, s.now())
	})
	if err != nil {
		return User{}, err
	}
	return fromRow(deleted), nil
}
