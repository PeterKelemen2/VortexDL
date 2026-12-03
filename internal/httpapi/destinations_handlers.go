package httpapi

import (
	"errors"
	"net/http"

	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/jobs"
	"github.com/PeterKelemen2/VortexDL/internal/library"
)

// destinationError writes the response for a library error.
func (h *handlers) destinationError(w http.ResponseWriter, r *http.Request, field string, err error) {
	var pe *library.PathError
	switch {
	case errors.As(err, &pe):
		writeValidation(w, fields{field: pe.Reason})
	case errors.Is(err, library.ErrNotFound):
		writeError(w, http.StatusNotFound, "destination_not_found", "No such destination.")
	case errors.Is(err, library.ErrFolderNotFound):
		writeError(w, http.StatusNotFound, "folder_not_found", "No such folder in this destination.")
	case errors.Is(err, library.ErrFolderExists):
		writeError(w, http.StatusConflict, "folder_exists", "A folder or file with that name already exists.")
	case errors.Is(err, jobs.ErrFolderCreation):
		writeError(w, http.StatusForbidden, "folder_creation_disabled", "Creating folders is turned off (ALLOW_CREATE_FOLDERS=false).")
	case errors.Is(err, library.ErrUnavailable):
		h.deps.Log.Warn("destination unavailable", "path", r.URL.Path, "err", err)
		writeError(w, http.StatusServiceUnavailable, "destination_unavailable", "The destination can't be read or written right now. Check that it is mounted.")
	default:
		h.internalError(w, r, err)
	}
}

func (h *handlers) listDestinations(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	writeJSON(w, http.StatusOK, h.deps.Jobs.Destinations())
}

func (h *handlers) browseDestination(w http.ResponseWriter, r *http.Request, _ *auth.Principal) {
	res, err := h.deps.Jobs.Browse(r.PathValue("name"), r.URL.Query().Get("path"))
	if err != nil {
		h.destinationError(w, r, "path", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type createFolderRequest struct {
	Path string `json:"path"`
}

type createFolderResponse struct {
	Destination string `json:"destination"`
	Path        string `json:"path"`
}

func (h *handlers) createDestinationFolder(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var req createFolderRequest
	if !readJSON(w, r, &req) {
		return
	}
	name := r.PathValue("name")
	clean, err := h.deps.Jobs.CreateFolder(r.Context(), p.Actor(auth.ClientInfoFrom(r.Context())), name, req.Path)
	if err != nil {
		h.destinationError(w, r, "path", err)
		return
	}
	writeJSON(w, http.StatusCreated, createFolderResponse{Destination: name, Path: clean})
}
