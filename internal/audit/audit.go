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

// Actions. The full list is AuditAction in api/openapi.yaml.
const (
	UserCreated         = "admin.user_created"
	UserRoleChanged     = "admin.user_role_changed"
	UserPasswordSet     = "admin.user_password_set"
	UserSessionsRevoked = "admin.user_sessions_revoked"

	Login              = "user.login"
	LoginFailed        = "user.login_failed"
	Logout             = "user.logout"
	Register           = "user.register"
	PasswordChanged    = "user.password_changed"
	PasswordReset      = "user.password_reset"
	UsernameChanged    = "user.username_changed"
	EmailChanged       = "user.email_changed"
	EmailVerified      = "user.email_verified"
	OwnSessionsRevoked = "user.sessions_revoked"

	DestinationFolderCreated  = "destination.folder_created"
	JobCompletedToDestination = "job.completed_to_destination"

	YtdlpChecked         = "ytdlp.checked"
	YtdlpInstalled       = "ytdlp.installed"
	YtdlpInstallFailed   = "ytdlp.install_failed"
	YtdlpActivated       = "ytdlp.activated"
	YtdlpSettingsChanged = "ytdlp.settings_changed"
)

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
	Action     string
	TargetType string
	TargetID   int64
	Details    map[string]any
}

// Record writes ev, performed by actor, using q (normally the transaction
// that made the change).
func Record(ctx context.Context, q store.Querier, actor Actor, ev Event, now time.Time) error {
	row := store.AuditRow{
		Action:    ev.Action,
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
	if ev.TargetType != "" {
		row.TargetType = sql.NullString{String: ev.TargetType, Valid: true}
		row.TargetID = sql.NullString{String: strconv.FormatInt(ev.TargetID, 10), Valid: true}
	}
	return store.InsertAudit(ctx, q, row)
}
