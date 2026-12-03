package httpapi

import (
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/avatars"
	"github.com/PeterKelemen2/VortexDL/internal/media"
)

// avatarRoutes registers /auth/me/avatars* and /media/avatars/*.
func (h *handlers) avatarRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/me/avatars", h.user(h.listAvatars))
	mux.HandleFunc("POST /auth/me/avatars", h.user(h.uploadAvatar))
	mux.HandleFunc("DELETE /auth/me/avatars/{image_id}", h.user(h.deleteAvatar))
	mux.HandleFunc("PUT /auth/me/avatars/{image_id}/crop", h.user(h.cropAvatar))
	mux.HandleFunc("POST /auth/me/avatars/{image_id}/activate", h.user(h.activateAvatar))
	mux.HandleFunc("GET /media/avatars/{image_id}/{variant}", h.user(h.getAvatarImage))
}

// profileImageJSON is the ProfileImage schema.
type profileImageJSON struct {
	ID        int64             `json:"id"`
	Width     int               `json:"width"`
	Height    int               `json:"height"`
	Crop      *cropJSON         `json:"crop"`
	IsActive  bool              `json:"is_active"`
	URLs      map[string]string `json:"urls"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// cropJSON is the CropRequest schema.
type cropJSON struct {
	X    int `json:"x"`
	Y    int `json:"y"`
	Size int `json:"size"`
}

func profileImageFrom(im avatars.Image) *profileImageJSON {
	out := &profileImageJSON{
		ID: im.ID, Width: im.Width, Height: im.Height, IsActive: im.Active, URLs: im.URLs(),
		CreatedAt: im.CreatedAt.UTC(), UpdatedAt: im.UpdatedAt.UTC(),
	}
	if im.Crop != nil {
		out.Crop = &cropJSON{X: im.Crop.X, Y: im.Crop.Y, Size: im.Crop.Size}
	}
	return out
}

// withProfileImage fills me.ProfileImage with the user's active image. On
// failure it writes a 500 and returns false.
func (h *handlers) withProfileImage(w http.ResponseWriter, r *http.Request, me *meJSON) bool {
	if h.deps.Avatars == nil {
		return true
	}
	im, err := h.deps.Avatars.Active(r.Context(), me.ID)
	if err != nil {
		h.internalError(w, r, err)
		return false
	}
	if im != nil {
		me.ProfileImage = profileImageFrom(*im)
	}
	return true
}

// avatarError writes the response for an avatars service error.
func (h *handlers) avatarError(w http.ResponseWriter, r *http.Request, err error) {
	var ce *avatars.CropError
	switch {
	case errors.Is(err, avatars.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "No such image.")
	case errors.Is(err, avatars.ErrNotCropped):
		writeError(w, http.StatusConflict, "not_cropped", "Crop the image before using it.")
	case errors.As(err, &ce):
		writeValidation(w, fields(ce.Fields))
	case errors.Is(err, media.ErrUnsupported):
		writeError(w, http.StatusBadRequest, "unsupported_image", "Upload a JPEG, PNG or WebP image of at least 32×32 pixels.")
	case errors.Is(err, media.ErrTooLarge):
		writeError(w, http.StatusBadRequest, "image_too_large", "The image file is too large.")
	case errors.Is(err, media.ErrDimensions):
		writeError(w, http.StatusBadRequest, "image_dimensions_too_large", "The image has too many pixels (at most 16 MP and 8000 px on a side).")
	default:
		h.internalError(w, r, err)
	}
}

func (h *handlers) listAvatars(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	list, err := h.deps.Avatars.List(r.Context(), p.User.ID)
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	out := make([]*profileImageJSON, 0, len(list))
	for _, im := range list {
		out = append(out, profileImageFrom(im))
	}
	writeJSON(w, http.StatusOK, out)
}

// multipartOverhead is what the body may hold beyond the image itself:
// boundaries and part headers.
const multipartOverhead = 64 << 10

// errReader remembers the first read error, so a body cut off by the size
// cap or by the client can be told apart from a bad image.
type errReader struct {
	r   io.Reader
	err error
}

func (e *errReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && err != io.EOF && e.err == nil {
		e.err = err
	}
	return n, err
}

func (h *handlers) uploadAvatar(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	r.Body = http.MaxBytesReader(w, r.Body, h.deps.Avatars.MaxBytes()+multipartOverhead)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", `Send the image as multipart/form-data in the field "image".`)
		return
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			writeError(w, http.StatusBadRequest, "invalid_request", `The field "image" is missing.`)
			return
		}
		if err != nil {
			h.uploadReadError(w, err)
			return
		}
		if part.FormName() != "image" {
			continue // NextPart skips the rest of it, within the size cap
		}
		// The part's Content-Type and file name are ignored: the type comes
		// from the bytes, and the name isn't kept.
		body := &errReader{r: part}
		im, err := h.deps.Avatars.Upload(r.Context(), p.Actor(auth.ClientInfoFrom(r.Context())), p.User.ID, body)
		if body.err != nil && !errors.Is(err, media.ErrTooLarge) {
			h.uploadReadError(w, body.err)
			return
		}
		if err != nil {
			h.avatarError(w, r, err)
			return
		}
		writeJSON(w, http.StatusCreated, profileImageFrom(im))
		return
	}
}

// uploadReadError answers an upload whose body couldn't be read.
func (h *handlers) uploadReadError(w http.ResponseWriter, err error) {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		writeError(w, http.StatusBadRequest, "image_too_large", "The image file is too large.")
		return
	}
	writeError(w, http.StatusBadRequest, "invalid_request", "The upload is not valid multipart/form-data.")
}

// cropRequest has pointers, so a missing field can be told from 0.
type cropRequest struct {
	X    *int `json:"x"`
	Y    *int `json:"y"`
	Size *int `json:"size"`
}

func (h *handlers) cropAvatar(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "image_id")
	if !ok {
		h.avatarError(w, r, avatars.ErrNotFound)
		return
	}
	var req cropRequest
	if !readJSON(w, r, &req) {
		return
	}
	missing := fields{}
	for name, v := range map[string]*int{"x": req.X, "y": req.Y, "size": req.Size} {
		if v == nil {
			missing[name] = "Required."
		}
	}
	if len(missing) > 0 {
		writeValidation(w, missing)
		return
	}
	c := media.Crop{X: *req.X, Y: *req.Y, Size: *req.Size}
	im, err := h.deps.Avatars.Crop(r.Context(), p.Actor(auth.ClientInfoFrom(r.Context())), p.User.ID, id, c)
	if err != nil {
		h.avatarError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, profileImageFrom(im))
}

func (h *handlers) activateAvatar(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "image_id")
	if !ok {
		h.avatarError(w, r, avatars.ErrNotFound)
		return
	}
	im, err := h.deps.Avatars.Activate(r.Context(), p.Actor(auth.ClientInfoFrom(r.Context())), p.User.ID, id)
	if err != nil {
		h.avatarError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, profileImageFrom(im))
}

func (h *handlers) deleteAvatar(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "image_id")
	if !ok {
		h.avatarError(w, r, avatars.ErrNotFound)
		return
	}
	if err := h.deps.Avatars.Delete(r.Context(), p.Actor(auth.ClientInfoFrom(r.Context())), p.User.ID, id); err != nil {
		h.avatarError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// getAvatarImage serves image bytes to signed-in users. The URL carries
// ?v=<updated_at>, so the browser may cache each URL for a day.
func (h *handlers) getAvatarImage(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	id, ok := pathID(r, "image_id")
	if !ok {
		h.avatarError(w, r, avatars.ErrNotFound)
		return
	}
	f, err := h.deps.Avatars.Open(r.Context(), p.User.ID, id, r.PathValue("variant"))
	if err != nil {
		h.avatarError(w, r, err)
		return
	}
	defer f.Close()
	hd := w.Header()
	hd.Set("Content-Type", f.ContentType)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "private, max-age=86400")
	// Opened directly as a page, the image can't run anything. <img> loads
	// follow the CSP of the page that embeds them (img-src 'self').
	hd.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	http.ServeContent(w, r, "", f.ModTime, f.File)
}
