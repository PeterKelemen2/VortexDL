package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/ytdlp/manager"
)

// ytdlpCheckTimeout bounds POST /admin/ytdlp/check.
const ytdlpCheckTimeout = 15 * time.Second

// ytdlpRoutes registers /admin/ytdlp* (admins only).
func (h *handlers) ytdlpRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /admin/ytdlp", h.admin(h.ytdlpStatus))
	mux.HandleFunc("GET /admin/ytdlp/releases", h.admin(h.managed(h.ytdlpReleases)))
	mux.HandleFunc("POST /admin/ytdlp/install", h.admin(h.managed(h.ytdlpInstall)))
	mux.HandleFunc("POST /admin/ytdlp/activate", h.admin(h.managed(h.ytdlpActivate)))
	mux.HandleFunc("POST /admin/ytdlp/check", h.admin(h.managed(h.ytdlpCheck)))
	mux.HandleFunc("PUT /admin/ytdlp/settings", h.admin(h.managed(h.ytdlpSettings)))
	mux.HandleFunc("POST /admin/ytdlp/dismiss", h.admin(h.managed(h.ytdlpDismiss)))
}

// managed answers 409 ytdlp_unmanaged before the body is read when
// YTDLP_PATH turns the version manager off.
func (h *handlers) managed(fn func(http.ResponseWriter, *http.Request, *auth.Principal)) func(http.ResponseWriter, *http.Request, *auth.Principal) {
	return func(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
		if !h.deps.Ytdlp.Managed() {
			writeYtdlpUnmanaged(w)
			return
		}
		fn(w, r, p)
	}
}

func writeYtdlpUnmanaged(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "ytdlp_unmanaged", "YTDLP_PATH is set, so the yt-dlp version manager is off.")
}

// ytdlpError writes the response for a manager error.
func (h *handlers) ytdlpError(w http.ResponseWriter, r *http.Request, err error) {
	var me *manager.Error
	switch {
	case errors.Is(err, manager.ErrUnmanaged):
		writeYtdlpUnmanaged(w)
	case errors.Is(err, manager.ErrInstallInProgress):
		writeError(w, http.StatusConflict, "install_in_progress", "A yt-dlp install is already running.")
	case errors.Is(err, manager.ErrVersionNotFound):
		writeError(w, http.StatusNotFound, "version_not_found", "No such yt-dlp release for this CPU.")
	case errors.Is(err, manager.ErrNotInstalled):
		writeError(w, http.StatusNotFound, "version_not_installed", "That yt-dlp version isn't installed.")
	case errors.Is(err, manager.ErrInvalid):
		// The manager wraps ErrInvalid as "invalid value: <field>".
		field := strings.TrimPrefix(err.Error(), manager.ErrInvalid.Error()+": ")
		writeValidation(w, fields{field: "Not a valid value."})
	case errors.As(err, &me):
		switch me.Code {
		case "upstream_unavailable":
			writeError(w, http.StatusBadGateway, me.Code, me.Message)
		case "no_asset_for_arch", "install_in_progress":
			writeError(w, http.StatusConflict, me.Code, me.Message)
		default:
			h.internalError(w, r, err)
		}
	default:
		h.internalError(w, r, err)
	}
}

// validChannel reports whether c is a release channel.
func validChannel(c string) bool {
	return c == manager.ChannelStable || c == manager.ChannelNightly
}

const (
	msgChannel = "Must be stable or nightly."
	msgVersion = "Must be a yt-dlp version such as 2026.11.20."
)

// writeYtdlpStatus answers with the status as the calling admin sees it.
func (h *handlers) writeYtdlpStatus(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	st, err := h.deps.Ytdlp.Status(r.Context(), p.User.ID)
	if err != nil {
		h.ytdlpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *handlers) ytdlpStatus(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	h.writeYtdlpStatus(w, r, p)
}

func (h *handlers) ytdlpReleases(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	channel := r.URL.Query().Get("channel")
	if channel != "" && !validChannel(channel) {
		writeValidation(w, fields{"channel": msgChannel})
		return
	}
	list, err := h.deps.Ytdlp.Releases(r.Context(), channel)
	if err != nil {
		h.ytdlpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type ytdlpInstallRequest struct {
	Version  string  `json:"version"`
	Channel  *string `json:"channel"`
	Activate *bool   `json:"activate"`
}

func (h *handlers) ytdlpInstall(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var req ytdlpInstallRequest
	if !readJSON(w, r, &req) {
		return
	}
	f := fields{}
	if req.Version != "latest" && !manager.ValidVersion(req.Version) {
		f["version"] = msgVersion + ` Or "latest".`
	}
	channel := ""
	if req.Channel != nil {
		channel = *req.Channel
		if !validChannel(channel) {
			f["channel"] = msgChannel
		}
	}
	if len(f) > 0 {
		writeValidation(w, f)
		return
	}
	activate := req.Activate == nil || *req.Activate
	// The install runs on the manager's own context: it outlives this request.
	prog, _, err := h.deps.Ytdlp.Install(r.Context(), manager.InstallRequest{
		Version: req.Version, Channel: channel, Activate: activate,
	}, p.Actor(auth.ClientInfoFrom(r.Context())))
	if err != nil {
		h.ytdlpError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, prog)
}

type ytdlpVersionRequest struct {
	Version string `json:"version"`
}

// readVersion reads a YtdlpVersionRequest and writes a 400 or 422 itself.
func readVersion(w http.ResponseWriter, r *http.Request) (string, bool) {
	var req ytdlpVersionRequest
	if !readJSON(w, r, &req) {
		return "", false
	}
	if !manager.ValidVersion(req.Version) {
		writeValidation(w, fields{"version": msgVersion})
		return "", false
	}
	return req.Version, true
}

func (h *handlers) ytdlpActivate(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	version, ok := readVersion(w, r)
	if !ok {
		return
	}
	if err := h.deps.Ytdlp.Activate(r.Context(), version, p.Actor(auth.ClientInfoFrom(r.Context()))); err != nil {
		h.ytdlpError(w, r, err)
		return
	}
	h.writeYtdlpStatus(w, r, p)
}

func (h *handlers) ytdlpCheck(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	ctx, cancel := context.WithTimeout(r.Context(), ytdlpCheckTimeout)
	defer cancel()
	// An automatic install the check starts runs in the background; its
	// progress shows in the status and as events.
	if _, err := h.deps.Ytdlp.Check(ctx, p.Actor(auth.ClientInfoFrom(r.Context()))); err != nil {
		h.ytdlpError(w, r, err)
		return
	}
	h.writeYtdlpStatus(w, r, p)
}

type ytdlpSettingsRequest struct {
	AutoUpdate string `json:"auto_update"`
	Channel    string `json:"channel"`
}

func (h *handlers) ytdlpSettings(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var req ytdlpSettingsRequest
	if !readJSON(w, r, &req) {
		return
	}
	f := fields{}
	switch req.AutoUpdate {
	case manager.ModeNotify, manager.ModeInstall, manager.ModeOff:
	default:
		f["auto_update"] = "Must be notify, install or off."
	}
	if !validChannel(req.Channel) {
		f["channel"] = msgChannel
	}
	if len(f) > 0 {
		writeValidation(w, f)
		return
	}
	if err := h.deps.Ytdlp.UpdateSettings(r.Context(), req.AutoUpdate, req.Channel, p.Actor(auth.ClientInfoFrom(r.Context()))); err != nil {
		h.ytdlpError(w, r, err)
		return
	}
	h.writeYtdlpStatus(w, r, p)
}

func (h *handlers) ytdlpDismiss(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	version, ok := readVersion(w, r)
	if !ok {
		return
	}
	if err := h.deps.Ytdlp.Dismiss(r.Context(), p.User.ID, version); err != nil {
		h.ytdlpError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
