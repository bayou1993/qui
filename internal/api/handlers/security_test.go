// Copyright (c) 2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/autobrr/qui/internal/auth"
	"github.com/autobrr/qui/internal/domain"
	"github.com/autobrr/qui/internal/models"
	"github.com/autobrr/qui/internal/testutil/testdb"

	"github.com/alexedwards/scs/v2"
)

type securityRig struct {
	store  *models.AuthSecurityStore
	auth   *AuthHandler
	router chi.Router
}

func newSecurityRig(t *testing.T) *securityRig {
	t.Helper()

	db := testdb.NewMigratedSQLite(t, "auth-security")
	authService := auth.NewService(db)
	_, err := authService.SetupUser(t.Context(), "alice", "password1234")
	require.NoError(t, err)

	instanceStore, err := models.NewInstanceStore(db, []byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	store := models.NewAuthSecurityStore(db)

	sessionManager := scs.New()
	authHandler, err := NewAuthHandler(authService, sessionManager, &domain.Config{}, instanceStore, nil, nil, store)
	require.NoError(t, err)

	securityHandler := NewSecurityHandler(store)
	router := chi.NewRouter()
	router.Route("/api/security", securityHandler.Routes)
	router.Route("/api/auth", func(r chi.Router) {
		r.Use(sessionManager.LoadAndSave)
		r.Post("/login", authHandler.Login)
	})

	return &securityRig{store: store, auth: authHandler, router: router}
}

func (rig *securityRig) login(t *testing.T, username, password string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/auth/login",
		strings.NewReader(`{"username":"`+username+`","password":"`+password+`"}`))
	req.Header.Set("Content-Type", "application/json")
	rig.router.ServeHTTP(rec, req)
	return rec
}

func (rig *securityRig) get(t *testing.T) *securityOverview {
	t.Helper()
	rec := httptest.NewRecorder()
	rig.router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/security", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var overview securityOverview
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &overview))
	return &overview
}

func (rig *securityRig) putSettings(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/security/settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rig.router.ServeHTTP(rec, req)
	return rec
}

func (rig *securityRig) deletePath(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	rig.router.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodDelete, path, nil))
	return rec
}

func TestSecurityOverviewDefaults(t *testing.T) {
	rig := newSecurityRig(t)

	overview := rig.get(t)
	require.Equal(t, models.AuthSecuritySettings{BanEnabled: true, MaxFailures: 5, WindowMinutes: 15, BanMinutes: 15}, overview.Settings)
	require.Empty(t, overview.Failures)
	require.Empty(t, overview.Bans)
}

func TestLoginFailureBanCycle(t *testing.T) {
	rig := newSecurityRig(t)

	for i := range 5 {
		rec := rig.login(t, "alice", "wrong")
		require.Equalf(t, http.StatusUnauthorized, rec.Code, "failure %d", i+1)
	}

	banned := rig.login(t, "alice", "password1234")
	require.Equal(t, http.StatusLocked, banned.Code)
	require.NotEmpty(t, banned.Header().Get("Retry-After"))

	overview := rig.get(t)
	require.Empty(t, overview.Failures, "banning clears the counted failures")
	require.Len(t, overview.Bans, 1)

	removed := rig.deletePath(t, "/api/security/bans/192.0.2.1")
	require.Equal(t, http.StatusOK, removed.Code)

	require.Equal(t, http.StatusUnauthorized, rig.login(t, "alice", "wrong").Code)
	require.Len(t, rig.get(t).Failures, 1)

	require.Equal(t, http.StatusOK, rig.login(t, "alice", "password1234").Code)
	require.Empty(t, rig.get(t).Failures, "a successful login clears that ip's failures")
}

func TestSecuritySettingsRulesAreHonoured(t *testing.T) {
	rig := newSecurityRig(t)

	bad := rig.putSettings(t, `{"maxFailures":0}`)
	require.Equal(t, http.StatusBadRequest, bad.Code)

	saved := rig.putSettings(t, `{"banEnabled":true,"maxFailures":3,"windowMinutes":5,"banMinutes":2}`)
	require.Equal(t, http.StatusOK, saved.Code)
	require.Equal(t, models.AuthSecuritySettings{BanEnabled: true, MaxFailures: 3, WindowMinutes: 5, BanMinutes: 2}, rig.get(t).Settings)

	for range 3 {
		require.Equal(t, http.StatusUnauthorized, rig.login(t, "alice", "wrong").Code)
	}
	require.Equal(t, http.StatusLocked, rig.login(t, "alice", "wrong").Code, "three failures in the window ban the ip")
}

func TestClearLoginFailuresKeepsBans(t *testing.T) {
	rig := newSecurityRig(t)

	rig.putSettings(t, `{"maxFailures":2,"windowMinutes":5,"banMinutes":2}`)
	for range 2 {
		require.Equal(t, http.StatusUnauthorized, rig.login(t, "alice", "wrong").Code)
	}
	require.Len(t, rig.get(t).Bans, 1)

	cleared := rig.deletePath(t, "/api/security/failures")
	require.Equal(t, http.StatusOK, cleared.Code)

	overview := rig.get(t)
	require.Empty(t, overview.Failures)
	require.Len(t, overview.Bans, 1)
}
