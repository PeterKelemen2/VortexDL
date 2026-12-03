// Package audit records security-relevant actions. Record runs inside the
// caller's transaction, so an action and its audit row commit together or
// not at all.
package audit

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/store"
)

// Action names one kind of audited change. The set must equal AuditAction
// in api/openapi.yaml (TestActionsMatchSpec checks).
type Action string

// Actions.
const (
	UserCreated         Action = "admin.user_created"
	UserUpdated         Action = "admin.user_updated"
	UserRoleChanged     Action = "admin.user_role_changed"
	UserPasswordSet     Action = "admin.user_password_set"
	UserSessionsRevoked Action = "admin.user_sessions_revoked"
	UserDeleted         Action = "admin.user_deleted"

	Login              Action = "user.login"
	LoginFailed        Action = "user.login_failed"
	Logout             Action = "user.logout"
	Register           Action = "user.register"
	PasswordChanged    Action = "user.password_changed"
	PasswordReset      Action = "user.password_reset"
	UsernameChanged    Action = "user.username_changed"
	EmailChanged       Action = "user.email_changed"
	EmailVerified      Action = "user.email_verified"
	OwnSessionsRevoked Action = "user.sessions_revoked"
	AvatarChanged      Action = "user.avatar_changed"

	DestinationFolderCreated  Action = "destination.folder_created"
	JobCompletedToDestination Action = "job.completed_to_destination"

	YtdlpChecked         Action = "ytdlp.checked"
	YtdlpInstalled       Action = "ytdlp.installed"
	YtdlpInstallFailed   Action = "ytdlp.install_failed"
	YtdlpActivated       Action = "ytdlp.activated"
	YtdlpSettingsChanged Action = "ytdlp.settings_changed"
)

// Actions lists every Action.
var Actions = []Action{
	UserCreated, UserUpdated, UserRoleChanged, UserPasswordSet, UserSessionsRevoked, UserDeleted,
	Login, LoginFailed, Logout, Register, PasswordChanged, PasswordReset, UsernameChanged,
	EmailChanged, EmailVerified, OwnSessionsRevoked, AvatarChanged,
	DestinationFolderCreated, JobCompletedToDestination,
	YtdlpChecked, YtdlpInstalled, YtdlpInstallFailed, YtdlpActivated, YtdlpSettingsChanged,
}

// Target is what an action changed: target_type and target_id in the log.
type Target struct {
	Type string // "user", "job", "destination" or "ytdlp"
	ID   string
}

// UserTarget, JobTarget, DestinationTarget and VersionTarget build the
// Target of each kind.
func UserTarget(id int64) Target           { return Target{"user", strconv.FormatInt(id, 10)} }
func JobTarget(id int64) Target            { return Target{"job", strconv.FormatInt(id, 10)} }
func DestinationTarget(name string) Target { return Target{"destination", name} }
func VersionTarget(version string) Target  { return Target{"ytdlp", version} }

// Actor types.
const (
	ActorUser      = "user"
	ActorCLI       = "cli"
	ActorSystem    = "system"
	ActorScheduler = "scheduler"
)

// Actor is who performed an action.
type Actor struct {
	Type     string
	UserID   int64 // 0 when not a signed-in user
	Username string
	IP       string
}

// CLI is the actor for `vortexdl` commands run on the server.
var CLI = Actor{Type: ActorCLI}

// System is the actor for actions the server takes by itself, such as
// creating the initial admin from environment variables.
var System = Actor{Type: ActorSystem}

// Scheduler is the actor for timed background work (nightly yt-dlp checks).
var Scheduler = Actor{Type: ActorScheduler}

// Event is one action to record.
type Event struct {
	Action Action
	Target Target // zero when the action has no target
	// Details are action-specific fields. Never put secrets in them.
	Details map[string]any
}

// Record writes ev, performed by actor, using q (normally the transaction
// that made the change).
func Record(ctx context.Context, q store.Querier, actor Actor, ev Event, now time.Time) error {
	row := store.AuditRow{
		Action:    string(ev.Action),
		ActorType: actor.Type,
		Details:   ev.Details,
		CreatedAt: store.NewTime(now),
	}
	if actor.UserID != 0 {
		row.ActorID = sql.NullInt64{Int64: actor.UserID, Valid: true}
	}
	if actor.Username != "" {
		row.ActorUsername = sql.NullString{String: actor.Username, Valid: true}
	}
	if actor.IP != "" {
		row.IPAddress = sql.NullString{String: actor.IP, Valid: true}
	}
	if ev.Target.Type != "" {
		row.TargetType = sql.NullString{String: ev.Target.Type, Valid: true}
		row.TargetID = sql.NullString{String: ev.Target.ID, Valid: true}
	}
	return store.InsertAudit(ctx, q, row)
}
