package httpapi

import (
	"net/http"
	"strings"

	"github.com/PeterKelemen2/VortexDL/internal/auth"
	"github.com/PeterKelemen2/VortexDL/internal/password"
	"github.com/PeterKelemen2/VortexDL/internal/users"
)

type adminCreateUserRequest struct {
	Username         string  `json:"username"`
	Email            *string `json:"email"`
	Role             string  `json:"role"`
	Password         *string `json:"password"`
	GeneratePassword bool    `json:"generate_password"`
}

func (h *handlers) adminCreateUser(w http.ResponseWriter, r *http.Request, p *auth.Principal) {
	var req adminCreateUserRequest
	if !readJSON(w, r, &req) {
		return
	}
	if (req.Password != nil) == req.GeneratePassword {
		writeValidation(w, fields{"password": "Give either a password or generate_password: true."})
		return
	}
	pw := ""
	if req.GeneratePassword {
		var err error
		if pw, err = password.Generate(); err != nil {
			h.internalError(w, r, err)
			return
		}
	} else {
		pw = *req.Password
	}
	email := ""
	if req.Email != nil {
		email = *req.Email
	}
	ci := auth.ClientInfoFrom(r.Context())
	u, err := h.deps.Users.Create(r.Context(), p.Actor(ci), users.CreateParams{
		Username:      strings.TrimSpace(req.Username),
		Email:         email,
		Role:          req.Role,
		Password:      pw,
		EmailVerified: true, // an admin vouches for the accounts they create
	})
	if err != nil {
		h.serviceError(w, r, err, "password")
		return
	}
	// Read back through the same query as GET /admin/users/{id}, so every
	// AdminUser field (sessions, avatar, last seen) is filled the same way.
	view, err := h.deps.Users.AdminGet(r.Context(), u.ID)
	if err != nil {
		h.internalError(w, r, err)
		return
	}
	resp := map[string]any{"user": h.adminUserFrom(view)}
	if req.GeneratePassword {
		resp["generated_password"] = pw
	}
	writeJSON(w, http.StatusCreated, resp)
}
