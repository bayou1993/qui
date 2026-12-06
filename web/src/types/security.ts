/*
 * Copyright (c) 2026, s0up and the autobrr contributors.
 * SPDX-License-Identifier: GPL-2.0-or-later
 */

export interface AuthSecuritySettings {
  banEnabled: boolean
  maxFailures: number
  windowMinutes: number
  banMinutes: number
}

export interface LoginFailureRow {
  id: number
  createdAt: string
  ip: string
  username: string
  userAgent: string
  reason: string
}

export interface IPBanRow {
  ip: string
  bannedAt: string
  bannedUntil: string
  reason: string
}

export interface SecurityOverview {
  settings: AuthSecuritySettings
  failures: LoginFailureRow[]
  bans: IPBanRow[]
}

export interface SecurityMessage {
  message: string
}
