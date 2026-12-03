package httpapi

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/audit"
	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/config"
	"github.com/PeterKelemen2/VortexDL/internal/store"
)

// adminAuditRoutes registers GET /admin/audit-logs and GET /admin/settings.
func (h *handlers) adminAuditRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/audit-logs", h.admin(h.listAuditEvents))
	mux.HandleFunc("GET /admin/settings", h.admin(h.getSettings))
}

// auditActions holds the valid values of the action query parameter.
var auditActions = func() map[string]bool {
	m := make(map[string]bool, len(audit.Actions))
	for _, a := range audit.Actions {
		m[string(a)] = true
	}
	return m
}()

// auditEventJSON is the AuditEvent schema.
//
// Rows the Python version wrote have only the legacy columns. Its action
// names that have an equivalent here (user.login, user.logout,
// user.register, user.password_changed, user.password_reset,
// user.email_verified, admin.user_updated, admin.user_deleted) are spelled
// the same, so they need no renaming. The rest (user.2fa_enabled,
// user.2fa_disabled, user.api_key_created, user.api_key_revoked) belong to
// removed features and are returned unchanged.
type auditEventJSON struct {
	ID            int64          `json:"id"`
	Action        string         `json:"action"`
	ActorType     string         `json:"actor_type"`
	ActorID       *int64         `json:"actor_id"`
	ActorUsername *string        `json:"actor_username"`
	TargetType    *string        `json:"target_type"`
	TargetID      *string        `json:"target_id"`
	Details       map[string]any `json:"details"`
	IPAddress     *string        `json:"ip_address"`
	CreatedAt     time.Time      `json:"created_at"`
}

type auditPage struct {
	Items    []auditEventJSON `json:"items"`
	Total    int              `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"page_size"`
}

func nullString(v sql.NullString) *string {
	if v.Valid {
		return &v.String
	}
	return nil
}

func auditEventFromEntry(e store.AuditEntry) auditEventJSON {
	ev := auditEventJSON{
		ID: e.ID, Action: e.Action, ActorType: e.ActorType,
		ActorUsername: nullString(e.ActorUsername), TargetType: nullString(e.TargetType), TargetID: nullString(e.TargetID),
		IPAddress: nullString(e.IPAddress), CreatedAt: e.CreatedAt.UTC(),
	}
	if e.ActorID.Valid {
		id := e.ActorID.Int64
		ev.ActorID = &id
	}
	if e.Details.Valid {
		// A value that isn't a JSON object can only come from outside the
		// app; it is dropped rather than failing the whole page.
		_ = json.Unmarshal([]byte(e.Details.String), &ev.Details)
	} else if e.LegacyDetail.Valid && e.LegacyDetail.String != "" {
		// The Python version's free-form text (for example an API key's
		// name and public prefix).
		ev.Details = map[string]any{"legacy_detail": e.LegacyDetail.String}
	}
	if ev.Details == nil {
		ev.Details = map[string]any{}
	}
	return ev
}

func (h *handlers) listAuditEvents(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	page, size, f := paging(r, 50, 200)
	q := r.URL.Query()
	filter := store.AuditFilter{Action: q.Get("action")}
	if filter.Action != "" && !auditActions[filter.Action] {
		f["action"] = "unknown action"
	}
	if v := q.Get("user_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id < 1 {
			f["user_id"] = "must be a whole number of at least 1"
		}
		filter.UserID = id
	}
	if len(f) > 0 {
		writeValidation(w, f)
		return
	}
	entries, total, err := store.ListAudit(r.Context(), h.deps.Users.Store().R, filter, size, (page-1)*size)
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	items := make([]auditEventJSON, len(entries))
	for i, e := range entries {
		items[i] = auditEventFromEntry(e)
	}
	writeJSON(w, http.StatusOK, auditPage{Items: items, Total: total, Page: page, PageSize: size})
}

// effectiveSettingsJSON is the EffectiveSettings schema. Every field is
// copied explicitly: the configuration also holds secrets (the SMTP
// password, GITHUB_TOKEN, the initial admin's password), and none of them
// may reach this response.
type effectiveSettingsJSON struct {
	Version                        string   `json:"version"`
	RegistrationMode               string   `json:"registration_mode"`
	EmailEnabled                   bool     `json:"email_enabled"`
	CookieSecure                   string   `json:"cookie_secure"`
	TrustedProxies                 []string `json:"trusted_proxies"`
	Destinations                   []string `json:"destinations"`
	AllowCreateFolders             bool     `json:"allow_create_folders"`
	DeviceDownloadRetentionSeconds int64    `json:"device_download_retention_seconds"`
	DeviceDownloadQuotaBytes       int64    `json:"device_download_quota_bytes"`
	MinFreeBytes                   int64    `json:"min_free_bytes"`
	AllowPrivateDownloadTargets    bool     `json:"allow_private_download_targets"`
	JobWorkerConcurrency           int      `json:"job_worker_concurrency"`
	PlaylistMaxItems               int      `json:"playlist_max_items"`
	YtdlpManaged                   bool     `json:"ytdlp_managed"`
}

// effectiveSettings builds the EffectiveSettings response. destinations are
// the names of the host folders in use (none when the default folder is
// missing or downloads are off).
func effectiveSettings(cfg config.Config, version string, emailEnabled, ytdlpManaged bool, destinations []string) effectiveSettingsJSON {
	proxies := make([]string, len(cfg.TrustedProxies))
	for i, p := range cfg.TrustedProxies {
		proxies[i] = p.String()
	}
	if destinations == nil {
		destinations = []string{}
	}
	d := cfg.Downloads
	return effectiveSettingsJSON{
		Version:                        version,
		RegistrationMode:               cfg.RegistrationMode,
		EmailEnabled:                   emailEnabled,
		CookieSecure:                   cfg.CookieSecure,
		TrustedProxies:                 proxies,
		Destinations:                   destinations,
		AllowCreateFolders:             d.AllowCreateFolders,
		DeviceDownloadRetentionSeconds: int64(d.Retention / time.Second),
		DeviceDownloadQuotaBytes:       d.Quota,
		MinFreeBytes:                   d.MinFreeBytes,
		AllowPrivateDownloadTargets:    d.AllowPrivateTargets,
		JobWorkerConcurrency:           d.Workers,
		PlaylistMaxItems:               d.PlaylistMaxItems,
		YtdlpManaged:                   ytdlpManaged,
	}
}

func (h *handlers) getSettings(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	var dests []string
	if h.deps.Jobs != nil {
		// The destinations actually in use: the default one is skipped
		// at startup when its folder doesn't exist.
		for _, d := range h.deps.Jobs.Destinations() {
			dests = append(dests, d.Name)
		}
	}
	managed := h.deps.Ytdlp != nil && h.deps.Ytdlp.Managed()
	writeJSON(w, http.StatusOK, effectiveSettings(h.deps.Config, h.deps.Version, h.emailEnabled(), managed, dests))
}
