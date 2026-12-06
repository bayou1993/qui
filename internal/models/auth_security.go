// Copyright (c) 2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package models

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/autobrr/qui/internal/dbinterface"
)

// AuthSecuritySettings holds the auto-ban rules shown and edited from
// Security settings. Defaults apply until the row exists.
type AuthSecuritySettings struct {
	BanEnabled    bool `json:"banEnabled"`
	MaxFailures   int  `json:"maxFailures"`
	WindowMinutes int  `json:"windowMinutes"`
	BanMinutes    int  `json:"banMinutes"`
}

func defaultAuthSecuritySettings() AuthSecuritySettings {
	return AuthSecuritySettings{
		BanEnabled:    true,
		MaxFailures:   5,
		WindowMinutes: 15,
		BanMinutes:    15,
	}
}

// LoginFailure is one recorded failed password login.
type LoginFailure struct {
	ID        int       `json:"id"`
	CreatedAt time.Time `json:"createdAt"`
	IP        string    `json:"ip"`
	Username  string    `json:"username"`
	UserAgent string    `json:"userAgent"`
	Reason    string    `json:"reason"`
}

// IPBan is one row of the auto-ban ledger.
type IPBan struct {
	IP          string    `json:"ip"`
	BannedAt    time.Time `json:"bannedAt"`
	BannedUntil time.Time `json:"bannedUntil"`
	Reason      string    `json:"reason"`
}

type AuthSecurityStore struct {
	db dbinterface.Querier
}

func NewAuthSecurityStore(db dbinterface.Querier) *AuthSecurityStore {
	return &AuthSecurityStore{db: db}
}

func (s *AuthSecurityStore) GetSettings(ctx context.Context) (AuthSecuritySettings, error) {
	var settings AuthSecuritySettings
	err := s.db.QueryRowContext(ctx,
		`SELECT ban_enabled, max_failures, window_minutes, ban_minutes FROM auth_security_settings WHERE id = 1`,
	).Scan(&settings.BanEnabled, &settings.MaxFailures, &settings.WindowMinutes, &settings.BanMinutes)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultAuthSecuritySettings(), nil
	}
	return settings, err
}

func (s *AuthSecurityStore) UpdateSettings(ctx context.Context, settings AuthSecuritySettings) (AuthSecuritySettings, error) {
	var out AuthSecuritySettings
	err := s.db.QueryRowContext(ctx, `
		INSERT INTO auth_security_settings (id, ban_enabled, max_failures, window_minutes, ban_minutes, updated_at)
		VALUES (1, ?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT (id) DO UPDATE SET
			ban_enabled = excluded.ban_enabled,
			max_failures = excluded.max_failures,
			window_minutes = excluded.window_minutes,
			ban_minutes = excluded.ban_minutes,
			updated_at = CURRENT_TIMESTAMP
		RETURNING ban_enabled, max_failures, window_minutes, ban_minutes
	`, settings.BanEnabled, settings.MaxFailures, settings.WindowMinutes, settings.BanMinutes,
	).Scan(&out.BanEnabled, &out.MaxFailures, &out.WindowMinutes, &out.BanMinutes)
	return out, err
}

func (s *AuthSecurityStore) RecordFailure(ctx context.Context, ip, username, userAgent, reason string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO login_failures (created_at, ip, username, user_agent, reason) VALUES (CURRENT_TIMESTAMP, ?, ?, ?, ?)`,
		ip, username, userAgent, reason,
	)
	return err
}

func (s *AuthSecurityStore) ListFailures(ctx context.Context, limit int) ([]LoginFailure, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, created_at, ip, username, user_agent, reason
		FROM login_failures
		ORDER BY created_at DESC, id DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []LoginFailure
	for rows.Next() {
		var f LoginFailure
		if err := rows.Scan(&f.ID, &f.CreatedAt, &f.IP, &f.Username, &f.UserAgent, &f.Reason); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *AuthSecurityStore) CountFailuresSince(ctx context.Context, ip string, since time.Time) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM login_failures WHERE ip = ? AND created_at >= ?`,
		ip, since,
	).Scan(&count)
	return count, err
}

func (s *AuthSecurityStore) ClearFailures(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM login_failures`)
	return err
}

func (s *AuthSecurityStore) ClearFailuresForIP(ctx context.Context, ip string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM login_failures WHERE ip = ?`, ip)
	return err
}

func (s *AuthSecurityStore) ListBans(ctx context.Context) ([]IPBan, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT ip, banned_at, banned_until, reason
		FROM ip_bans
		WHERE banned_until > ?
		ORDER BY banned_until DESC
	`, time.Now())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []IPBan
	for rows.Next() {
		var b IPBan
		if err := rows.Scan(&b.IP, &b.BannedAt, &b.BannedUntil, &b.Reason); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *AuthSecurityStore) GetActiveBan(ctx context.Context, ip string, now time.Time) (*IPBan, error) {
	var b IPBan
	err := s.db.QueryRowContext(ctx,
		`SELECT ip, banned_at, banned_until, reason FROM ip_bans WHERE ip = ? AND banned_until > ?`,
		ip, now,
	).Scan(&b.IP, &b.BannedAt, &b.BannedUntil, &b.Reason)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &b, err
}

func (s *AuthSecurityStore) BanIP(ctx context.Context, ip string, until time.Time, reason string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO ip_bans (ip, banned_at, banned_until, reason)
		VALUES (?, CURRENT_TIMESTAMP, ?, ?)
		ON CONFLICT (ip) DO UPDATE SET
			banned_until = excluded.banned_until,
			reason = excluded.reason
	`, ip, until, reason)
	return err
}

func (s *AuthSecurityStore) DeleteBan(ctx context.Context, ip string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ip_bans WHERE ip = ?`, ip)
	return err
}
