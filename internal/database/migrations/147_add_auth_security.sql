-- Copyright (c) 2026, s0up and the autobrr contributors.
-- SPDX-License-Identifier: GPL-2.0-or-later

-- Failed password logins, for the Security settings audit list.
CREATE TABLE IF NOT EXISTS login_failures (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    ip TEXT NOT NULL,
    username TEXT NOT NULL DEFAULT '',
    user_agent TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_login_failures_created_at ON login_failures (created_at);
CREATE INDEX IF NOT EXISTS idx_login_failures_ip ON login_failures (ip);

-- Auto-ban ledger: one row per banned IP, extended on repeat offences.
CREATE TABLE IF NOT EXISTS ip_bans (
    ip TEXT PRIMARY KEY,
    banned_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    banned_until TIMESTAMP NOT NULL,
    reason TEXT NOT NULL DEFAULT ''
);

-- Auto-ban rules, single row, editable from Security settings.
CREATE TABLE IF NOT EXISTS auth_security_settings (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    ban_enabled BOOLEAN NOT NULL DEFAULT 1,
    max_failures INTEGER NOT NULL DEFAULT 5,
    window_minutes INTEGER NOT NULL DEFAULT 15,
    ban_minutes INTEGER NOT NULL DEFAULT 15,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);