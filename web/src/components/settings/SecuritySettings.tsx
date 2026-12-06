/*
 * Copyright (c) 2025-2026, s0up and the autobrr contributors.
 * SPDX-License-Identifier: GPL-2.0-or-later
 */

import { useMutation, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query"
import { LogOut } from "lucide-react"
import { useRef, useState, type ChangeEvent } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"

import { EmptyTile } from "@/components/kit/EmptyTile"
import { Field } from "@/components/kit/Field"
import { Section } from "@/components/kit/Section"
import { SwitchRow } from "@/components/kit/SwitchRow"
import { securityQuery } from "@/components/settings/tab-queries"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { useAuth } from "@/hooks/useAuth"
import { useDateTimeFormatters } from "@/hooks/useDateTimeFormatters"
import { api } from "@/lib/api"
import { canRegisterProtocolHandler, getMagnetHandlerRegistrationGuidance, registerMagnetHandler } from "@/lib/protocol-handler"
import type { AuthSecuritySettings, SecurityOverview } from "@/types"

export function SecuritySettings() {
  return (
    <>
      <ChangePasswordSection />
      {canRegisterProtocolHandler() && <BrowserIntegrationSection />}
      <LoginSecuritySection />
      <FailedLoginsSection />
      <BansSection />
    </>
  )
}

const EMPTY = { currentPassword: "", newPassword: "", confirmPassword: "" }
type PasswordFields = typeof EMPTY

function ChangePasswordSection() {
  const { t } = useTranslation("settings")
  const { user, setIsAuthenticated } = useAuth()
  const [values, setValues] = useState(EMPTY)
  const [errors, setErrors] = useState<Partial<PasswordFields>>({})
  const inputs = useRef<Partial<Record<keyof PasswordFields, HTMLInputElement | null>>>({})

  const mutation = useMutation({
    mutationFn: () => api.changePassword(values.currentPassword, values.newPassword),
    onSuccess: () => {
      toast.success(t("changePassword.toasts.success"))
      setIsAuthenticated(false)
    },
    onError: () => toast.error(t("changePassword.toasts.error")),
  })

  const validate = (): Partial<PasswordFields> => ({
    currentPassword: values.currentPassword ? undefined : t("changePassword.validation.currentRequired"),
    newPassword: !values.newPassword
      ? t("changePassword.validation.newRequired")
      : values.newPassword.length < 8 ? t("changePassword.validation.minLength") : undefined,
    confirmPassword: !values.confirmPassword
      ? t("changePassword.validation.confirmRequired")
      : values.confirmPassword !== values.newPassword ? t("changePassword.validation.mismatch") : undefined,
  })

  const submit = () => {
    const next = validate()
    setErrors(next)
    const firstInvalid = (Object.keys(EMPTY) as (keyof PasswordFields)[]).find((name) => next[name])
    if (firstInvalid) {
      inputs.current[firstInvalid]?.focus()
      return
    }
    mutation.mutate()
  }

  const field = (name: keyof PasswordFields, autoComplete: "current-password" | "new-password") => ({
    name,
    ref: (input: HTMLInputElement | null) => {
      inputs.current[name] = input
    },
    type: "password",
    autoComplete,
    value: values[name],
    onChange: (event: ChangeEvent<HTMLInputElement>) => {
      setValues((prev) => ({ ...prev, [name]: event.target.value }))
      setErrors((prev) => ({ ...prev, [name]: undefined }))
    },
  })

  return (
    <Section
      title={t("security.changePassword.title")}
      description={t("security.changePassword.description")}
      submit={{ label: t("changePassword.submit"), onSubmit: submit, pending: mutation.isPending, dirty: Object.values(values).some(Boolean) }}
      footer={<><LogOut className="size-3.5 shrink-0" aria-hidden />{t("security.changePassword.signOutNote")}</>}
    >
      <input type="text" name="username" autoComplete="username" value={user?.username ?? ""} readOnly hidden />
      <div className="grid gap-6 sm:grid-cols-2">
        <Field label={t("changePassword.currentPassword")} error={errors.currentPassword}>
          <Input {...field("currentPassword", "current-password")} />
        </Field>
        <div aria-hidden="true" className="max-sm:hidden" />
        <Field label={t("changePassword.newPassword")} description={t("changePassword.newPasswordHint")} error={errors.newPassword}>
          <Input {...field("newPassword", "new-password")} />
        </Field>
        <Field label={t("changePassword.confirmPassword")} error={errors.confirmPassword}>
          <Input {...field("confirmPassword", "new-password")} />
        </Field>
      </div>
    </Section>
  )
}

function BrowserIntegrationSection() {
  const { t } = useTranslation("settings")

  const register = () => {
    if (registerMagnetHandler()) {
      toast.success(t("security.browserIntegration.toasts.requested"), { description: getMagnetHandlerRegistrationGuidance() })
    } else {
      toast.error(t("security.browserIntegration.toasts.failed"))
    }
  }

  return (
    <Section
      title={t("security.browserIntegration.title")}
      description={t("security.browserIntegration.registerDescription")}
      actions={<Button variant="outline" size="sm" onClick={register}>{t("security.browserIntegration.registerButton")}</Button>}
    />
  )
}

type RuleField = "maxFailures" | "windowMinutes" | "banMinutes"

const RULE_LIMITS: Record<RuleField, { min: number; max: number }> = {
  maxFailures: { min: 1, max: 100 },
  windowMinutes: { min: 1, max: 1440 },
  banMinutes: { min: 1, max: 10080 },
}

const RULE_FIELDS: { name: RuleField; labelKey: string; descriptionKey: string }[] = [
  { name: "maxFailures", labelKey: "loginSecurity.rules.maxFailures.label", descriptionKey: "loginSecurity.rules.maxFailures.description" },
  { name: "windowMinutes", labelKey: "loginSecurity.rules.windowMinutes.label", descriptionKey: "loginSecurity.rules.windowMinutes.description" },
  { name: "banMinutes", labelKey: "loginSecurity.rules.banMinutes.label", descriptionKey: "loginSecurity.rules.banMinutes.description" },
]

type RuleDraft = {
  banEnabled: boolean
  maxFailures: string
  windowMinutes: string
  banMinutes: string
}

function loginRulesDraft(settings: AuthSecuritySettings): RuleDraft {
  return {
    banEnabled: settings.banEnabled,
    maxFailures: String(settings.maxFailures),
    windowMinutes: String(settings.windowMinutes),
    banMinutes: String(settings.banMinutes),
  }
}

function LoginSecuritySection() {
  const { t } = useTranslation("settings")
  const query = useQuery(securityQuery)
  const settings = query.data?.settings

  if (!settings) {
    return <Section title={t("loginSecurity.title")} description={t("loginSecurity.description")} queries={[query]} loadingShape="form" />
  }

  const key = [settings.banEnabled, settings.maxFailures, settings.windowMinutes, settings.banMinutes].join("\n")

  return <LoginRulesForm key={key} settings={settings} query={query} />
}

function LoginRulesForm({ settings, query }: { settings: AuthSecuritySettings; query: UseQueryResult<SecurityOverview> }) {
  const { t } = useTranslation("settings")
  const queryClient = useQueryClient()
  const [draft, setDraft] = useState<RuleDraft>(() => loginRulesDraft(settings))
  const [errors, setErrors] = useState<Partial<Record<RuleField, string>>>({})
  const inputs = useRef<Partial<Record<RuleField, HTMLInputElement | null>>>({})

  const mutation = useMutation({
    mutationFn: (values: AuthSecuritySettings) => api.updateSecuritySettings(values),
    onSuccess: (overview) => {
      queryClient.setQueryData(securityQuery.queryKey, overview)
      toast.success(t("loginSecurity.toasts.rulesSaved"))
    },
    onError: (error) => toast.error(error instanceof Error ? error.message : t("loginSecurity.toasts.rulesSaveFailed")),
  })

  const dirty = draft.banEnabled !== settings.banEnabled
    || draft.maxFailures !== String(settings.maxFailures)
    || draft.windowMinutes !== String(settings.windowMinutes)
    || draft.banMinutes !== String(settings.banMinutes)

  const submit = () => {
    const nextErrors: Partial<Record<RuleField, string>> = {}
    const numbers: Record<RuleField, number> = { maxFailures: 0, windowMinutes: 0, banMinutes: 0 }

    for (const field of RULE_FIELDS) {
      const limit = RULE_LIMITS[field.name]
      const text = draft[field.name].trim()
      const value = text === "" ? Number.NaN : Number(text)

      if (!Number.isFinite(value)) {
        nextErrors[field.name] = t("loginSecurity.rules.validation.number")
        continue
      }

      const whole = Math.trunc(value)
      if (whole < limit.min || whole > limit.max) {
        nextErrors[field.name] = t("loginSecurity.rules.validation.range", { min: limit.min, max: limit.max })
        continue
      }

      numbers[field.name] = whole
    }

    setErrors(nextErrors)

    const firstInvalid = RULE_FIELDS.map((field) => field.name).find((name) => nextErrors[name])
    if (firstInvalid) {
      inputs.current[firstInvalid]?.focus()
      return
    }

    mutation.mutate({ banEnabled: draft.banEnabled, ...numbers })
  }

  return (
    <Section
      title={t("loginSecurity.title")}
      description={t("loginSecurity.description")}
      queries={[query]}
      submit={{ label: t("loginSecurity.rules.save"), onSubmit: submit, pending: mutation.isPending, dirty }}
    >
      <SwitchRow
        label={t("loginSecurity.rules.autoBan.label")}
        description={t("loginSecurity.rules.autoBan.description")}
        checked={draft.banEnabled}
        pending={mutation.isPending}
        onCheckedChange={(banEnabled) => setDraft((prev) => ({ ...prev, banEnabled }))}
      />
      <div className="grid gap-6 sm:grid-cols-2">
        {RULE_FIELDS.map((field) => (
          <Field key={field.name} label={t(field.labelKey)} description={t(field.descriptionKey)} error={errors[field.name]}>
            <Input
              ref={(input) => { inputs.current[field.name] = input }}
              type="number"
              inputMode="numeric"
              min={RULE_LIMITS[field.name].min}
              max={RULE_LIMITS[field.name].max}
              value={draft[field.name]}
              onChange={(event) => {
                const value = event.target.value
                setDraft((prev) => ({ ...prev, [field.name]: value }))
                setErrors((prev) => ({ ...prev, [field.name]: undefined }))
              }}
              className="max-sm:h-10 sm:w-48"
            />
          </Field>
        ))}
      </div>
    </Section>
  )
}

function FailedLoginsSection() {
  const { t } = useTranslation("settings")
  const query = useQuery(securityQuery)
  const queryClient = useQueryClient()
  const { formatISOTimestamp } = useDateTimeFormatters()
  const failures = query.data?.failures ?? []

  const clear = useMutation({
    mutationFn: () => api.clearLoginFailures(),
    onSuccess: () => {
      toast.success(t("loginSecurity.failures.toasts.cleared"))
      void queryClient.invalidateQueries({ queryKey: securityQuery.queryKey })
    },
    onError: (error) => toast.error(error instanceof Error ? error.message : t("loginSecurity.failures.toasts.failed")),
  })

  return (
    <Section
      title={t("loginSecurity.failures.title")}
      description={t("loginSecurity.failures.description")}
      queries={[query]}
      actions={(
        <Button variant="outline" size="sm" pending={clear.isPending} disabled={failures.length === 0} onClick={() => clear.mutate()}>
          {t("loginSecurity.failures.clear")}
        </Button>
      )}
    >
      {failures.length === 0 ? (
        <EmptyTile title={t("loginSecurity.failures.empty")} />
      ) : (
        <div className="-mx-6 border-t max-sm:-mx-4">
          <Table>
            <TableHeader>
              <TableRow className="hover:bg-transparent">
                <TableHead className="w-full pl-6 max-sm:pl-4">{t("loginSecurity.failures.columns.time")}</TableHead>
                <TableHead>{t("loginSecurity.failures.columns.ip")}</TableHead>
                <TableHead>{t("loginSecurity.failures.columns.username")}</TableHead>
                <TableHead className="pr-6 max-sm:pr-4">{t("loginSecurity.failures.columns.reason")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {failures.map((failure) => (
                <TableRow key={failure.id}>
                  <TableCell className="w-full pl-6 max-sm:pl-4">{formatISOTimestamp(failure.createdAt)}</TableCell>
                  <TableCell>{failure.ip}</TableCell>
                  <TableCell>{failure.username}</TableCell>
                  <TableCell className="pr-6 max-sm:pr-4">{failure.reason}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </Section>
  )
}

function BansSection() {
  const { t } = useTranslation("settings")
  const query = useQuery(securityQuery)
  const queryClient = useQueryClient()
  const { formatISOTimestamp } = useDateTimeFormatters()
  const bans = query.data?.bans ?? []

  const unban = useMutation({
    mutationFn: (ip: string) => api.deleteBan(ip),
    onSuccess: () => {
      toast.success(t("loginSecurity.bans.toasts.removed"))
      void queryClient.invalidateQueries({ queryKey: securityQuery.queryKey })
    },
    onError: (error) => toast.error(error instanceof Error ? error.message : t("loginSecurity.bans.toasts.failed")),
  })

  return (
    <Section title={t("loginSecurity.bans.title")} description={t("loginSecurity.bans.description")} queries={[query]}>
      {bans.length === 0 ? (
        <EmptyTile title={t("loginSecurity.bans.empty")} />
      ) : (
        <div className="-mx-6 border-t max-sm:-mx-4">
          <Table>
            <TableHeader>
              <TableRow className="hover:bg-transparent">
                <TableHead className="w-full pl-6 max-sm:pl-4">{t("loginSecurity.bans.columns.ip")}</TableHead>
                <TableHead>{t("loginSecurity.bans.columns.bannedUntil")}</TableHead>
                <TableHead>{t("loginSecurity.bans.columns.reason")}</TableHead>
                <TableHead className="pr-6 max-sm:pr-4"><span className="sr-only">{t("loginSecurity.bans.columns.actions")}</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {bans.map((ban) => (
                <TableRow key={ban.ip}>
                  <TableCell className="w-full pl-6 max-sm:pl-4">{ban.ip}</TableCell>
                  <TableCell>{formatISOTimestamp(ban.bannedUntil)}</TableCell>
                  <TableCell>{ban.reason}</TableCell>
                  <TableCell className="pr-6 max-sm:pr-4">
                    <Button variant="outline" size="xs" pending={unban.isPending && unban.variables === ban.ip} onClick={() => unban.mutate(ban.ip)}>
                      {t("loginSecurity.bans.unban")}
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </Section>
  )
}
