// Copyright (c) 2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package handlers

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/autobrr/qui/internal/models"
)

// SecurityHandler exposes the login-failure audit and the auto-ban ledger
// behind Settings → Security, plus the rule editing that drives both.
type SecurityHandler struct {
	store *models.AuthSecurityStore
}

func NewSecurityHandler(store *models.AuthSecurityStore) *SecurityHandler {
	return &SecurityHandler{store: store}
}

type securityOverview struct {
	Settings models.AuthSecuritySettings `json:"settings"`
	Failures []models.LoginFailure       `json:"failures"`
	Bans     []models.IPBan              `json:"bans"`
}

type securitySettingsRequest struct {
	BanEnabled    *bool `json:"banEnabled"`
	MaxFailures   *int  `json:"maxFailures"`
	WindowMinutes *int  `json:"windowMinutes"`
	BanMinutes    *int  `json:"banMinutes"`
}

const maxListedFailures = 100

func (h *SecurityHandler) Routes(r chi.Router) {
	r.Get("/", h.Get)
	r.Put("/settings", h.UpdateSettings)
	r.Delete("/failures", h.ClearFailures)
	r.Delete("/bans/{ip}", h.DeleteBan)
}

func (h *SecurityHandler) overview(ctx context.Context) (*securityOverview, error) {
	settings, err := h.store.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	failures, err := h.store.ListFailures(ctx, maxListedFailures)
	if err != nil {
		return nil, err
	}
	bans, err := h.store.ListBans(ctx)
	if err != nil {
		return nil, err
	}
	if failures == nil {
		failures = []models.LoginFailure{}
	}
	if bans == nil {
		bans = []models.IPBan{}
	}
	return &securityOverview{Settings: settings, Failures: failures, Bans: bans}, nil
}

func (h *SecurityHandler) Get(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		RespondError(w, http.StatusServiceUnavailable, "Security store unavailable")
		return
	}
	overview, err := h.overview(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to load security overview")
		return
	}
	RespondJSON(w, r, http.StatusOK, overview)
}

func (h *SecurityHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		RespondError(w, http.StatusServiceUnavailable, "Security store unavailable")
		return
	}
	var req securitySettingsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCredentialsBodySize)).Decode(&req); err != nil {
		RespondError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	current, err := h.store.GetSettings(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to load security settings")
		return
	}
	if req.BanEnabled != nil {
		current.BanEnabled = *req.BanEnabled
	}
	if req.MaxFailures != nil {
		current.MaxFailures = *req.MaxFailures
	}
	if req.WindowMinutes != nil {
		current.WindowMinutes = *req.WindowMinutes
	}
	if req.BanMinutes != nil {
		current.BanMinutes = *req.BanMinutes
	}
	if current.MaxFailures < 1 || current.MaxFailures > 100 {
		RespondError(w, http.StatusBadRequest, "Max failures must be between 1 and 100")
		return
	}
	if current.WindowMinutes < 1 || current.WindowMinutes > 1440 {
		RespondError(w, http.StatusBadRequest, "Failure window must be between 1 and 1440 minutes")
		return
	}
	if current.BanMinutes < 1 || current.BanMinutes > 10080 {
		RespondError(w, http.StatusBadRequest, "Ban duration must be between 1 and 10080 minutes")
		return
	}

	saved, err := h.store.UpdateSettings(r.Context(), current)
	if err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to save security settings")
		return
	}

	failures, err := h.store.ListFailures(r.Context(), maxListedFailures)
	if err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to load security overview")
		return
	}
	bans, err := h.store.ListBans(r.Context())
	if err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to load security overview")
		return
	}
	if failures == nil {
		failures = []models.LoginFailure{}
	}
	if bans == nil {
		bans = []models.IPBan{}
	}
	RespondJSON(w, r, http.StatusOK, securityOverview{Settings: saved, Failures: failures, Bans: bans})
}

func (h *SecurityHandler) ClearFailures(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		RespondError(w, http.StatusServiceUnavailable, "Security store unavailable")
		return
	}
	if err := h.store.ClearFailures(r.Context()); err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to clear login failures")
		return
	}
	RespondJSON(w, r, http.StatusOK, map[string]string{"message": "Login failure records cleared"})
}

func (h *SecurityHandler) DeleteBan(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		RespondError(w, http.StatusServiceUnavailable, "Security store unavailable")
		return
	}
	ip := chi.URLParam(r, "ip")
	if ip == "" {
		RespondError(w, http.StatusBadRequest, "Missing ban ip")
		return
	}
	if err := h.store.DeleteBan(r.Context(), ip); err != nil {
		RespondError(w, http.StatusInternalServerError, "Failed to remove ban")
		return
	}
	RespondJSON(w, r, http.StatusOK, map[string]string{"message": "Ban removed for " + ip})
}
