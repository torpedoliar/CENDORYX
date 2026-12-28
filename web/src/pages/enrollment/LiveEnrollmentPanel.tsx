import { Fragment, useCallback, useEffect, useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { AlertTriangle, Ban, CheckCircle2, Copy, Download, Loader2, Plus, RefreshCw, Terminal, KeyRound, QrCodeIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, Segmented, IconTile } from '../../components/ui'
import { QrCode } from '../../components/QrCode'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import { createPortal } from 'react-dom'
import { BatchProgress } from './BatchProgress'
import { WindowsEnrollmentTab } from './WindowsEnrollmentTab'
import { AdbScriptInstructions } from './AdbScriptInstructions'
import { useRevokeZone } from './useRevokeZone'
import { enrollmentFixSearch } from '../../lib/enrollmentIssues'
import {
  ApiError, downloadAdbProvisioningScript, fetchEnrollmentConfig, fetchEnrollmentTokens, fetchGroups, fetchLicense,
  issueEnrollmentToken, revokeEnrollmentToken, shortId,
  type ApiAdbScriptDownload, type ApiAdbScriptPlatform, type ApiEnrollmentConfig, type ApiEnrollmentToken,
  type ApiGroup, type ApiIssuedEnrollmentToken, type ApiLicense,
} from '../../lib/api'
import { fmtDateTime } from '../../lib/format'
import { canProvisionBlankDevice, provisioningPayload } from '../../lib/enrollmentQr'
import { ENROLLMENT_ISSUE_ROLES } from '../../lib/roles'
import { licenseBlocksEnrollment, licenseWriteState, seatsFull } from '../../lib/licenseReadiness'
import { useSession } from '../../app/AuthSession'
import { useToast } from '../../app/toast'
import { formatUserError } from '../../lib/errors'
import { EditionNotice, useLocked } from '../../components/EditionNotice'

type Load<T> = { k: 'loading' } | { k: 'error'; message: string } | { k: 'ready'; data: T }

const statusTone = (status: string): 'ok' | 'warn' | 'danger' | 'neutral' =>
  status === 'active' ? 'ok' : status === 'exhausted' ? 'warn' : status === 'revoked' ? 'danger' : 'neutral'

const TTL_OPTIONS = [
  { seconds: 3600, key: 'ttl1h' },
  { seconds: 86400, key: 'ttl24h' },
  { seconds: 604800, key: 'ttl7d' },
] as const

const USE_OPTIONS = [1, 10, 50, 100] as const

type WifiSecurity = 'WPA' | 'WEP' | 'NONE'

const inputCls = 'h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink disabled:opacity-60'

/**
 * Issues and lists real enrollment tokens (ADR 0029). The raw bearer token is returned by
 * POST /v1/enrollment-tokens exactly once; the list endpoint only ever carries its id and
 * derived status. The QR therefore exists only for the response that created the token.
 */
export function LiveEnrollmentPanel({ base }: { base: string }) {
  const windowsLocked = useLocked('windows_agent')
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const credentials: RequestCredentials = mode === 'api' ? 'include' : 'omit'

  const [groups, setGroups] = useState<Load<ApiGroup[]>>({ k: 'loading' })
  const [tokens, setTokens] = useState<Load<ApiEnrollmentToken[]>>({ k: 'loading' })
  const [enrollConfig, setEnrollConfig] = useState<Load<ApiEnrollmentConfig>>({ k: 'loading' })
  const [moreTokens, setMoreTokens] = useState(false)
  const [groupId, setGroupId] = useState('')
  const [scriptGroupId, setScriptGroupId] = useState('')
  const [scriptPlatform, setScriptPlatform] = useState<ApiAdbScriptPlatform>(() =>
    typeof navigator !== 'undefined' && /Win/i.test(navigator.platform || navigator.userAgent) ? 'windows' : 'unix',
  )
  const [scriptDeviceCount, setScriptDeviceCount] = useState<number>(1)
  const [downloadingScript, setDownloadingScript] = useState(false)
  const [scriptError, setScriptError] = useState<string | null>(null)
  const [downloadedScript, setDownloadedScript] = useState<ApiAdbScriptDownload | null>(null)
  const [ttlSeconds, setTtlSeconds] = useState<number>(86400)
  const [maxUses, setMaxUses] = useState<number>(1)
  const [issuing, setIssuing] = useState(false)
  const [issueError, setIssueError] = useState<string | null>(null)
  const [issued, setIssued] = useState<ApiIssuedEnrollmentToken | null>(null)
  // Ephemeral Windows token state: kept only in React memory, never written to storage or URL.
  const [windowsIssued, setWindowsIssued] = useState<ApiIssuedEnrollmentToken | null>(null)
  const [batchId, setBatchId] = useState<string | null>(null)
  const blankQrReady = enrollConfig.k === 'ready' && enrollConfig.data.ready_for_blank_qr === true
  const canPrint = blankQrReady && issued != null && issued.status === 'active' &&
    (!issued.expires_at || Date.parse(issued.expires_at) > Date.now()) && canProvisionBlankDevice(issued)
  const [revoking, setRevoking] = useState<string | null>(null)
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()
  const [platformTab, setPlatformTab] = useState<'android' | 'windows'>('android')
  const [wifi, setWifi] = useState<{ ssid: string; password: string; security: WifiSecurity; hidden: boolean }>({ ssid: '', password: '', security: 'WPA', hidden: false })

  // Whether this visitor may perform an enrollment action at all. The server is still the
  // enforcement boundary; this only stops the page from offering a button that cannot work,
  // and from showing a write surface to a viewer or to a license that blocks enrollment.
  const [license, setLicense] = useState<ApiLicense | null>(null)
  const [licenseUnread, setLicenseUnread] = useState(false)
  useEffect(() => {
    if (mode !== 'api') return
    const c = new AbortController()
    fetchLicense(base, { signal: c.signal, credentials })
      .then((v) => { if (!c.signal.aborted) setLicense(v) })
      .catch(() => { if (!c.signal.aborted) setLicenseUnread(true) })
    return () => c.abort()
  }, [base, credentials, mode])
  const roleMayIssue = admin != null && ENROLLMENT_ISSUE_ROLES.has(admin.role)
  const writeState = licenseWriteState(license, licenseUnread)
  const readonlyReason: 'role' | 'license' | 'unknown' | null = !roleMayIssue ? 'role'
    : writeState === 'unknown' ? 'unknown'
      : writeState === 'readonly' || licenseBlocksEnrollment(license) ? 'license'
        : null
  const canWrite = readonlyReason == null

  const loadGroups = useCallback(async () => {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    setGroups({ k: 'loading' })
    try {
      const page = await fetchGroups(base, controller.signal, credentials)
      setGroups({ k: 'ready', data: page.groups })
    } catch (e) {
      setGroups({ k: 'error', message: formatUserError(e, t) })
    } finally {
      clearTimeout(timer)
    }
  }, [base, credentials])

  const loadTokens = useCallback(async () => {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    setTokens({ k: 'loading' })
    try {
      const page = await fetchEnrollmentTokens(base, { credentials, signal: controller.signal })
      setTokens({ k: 'ready', data: page.tokens })
      setMoreTokens(Boolean(page.next_page_token))
    } catch (e) {
      setTokens({ k: 'error', message: formatUserError(e, t, 'enrollLive.loadError') })
    } finally {
      clearTimeout(timer)
    }
  }, [base, credentials])

  const loadEnrollConfig = useCallback(async (): Promise<ApiEnrollmentConfig | null> => {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    try {
      const cfg = await fetchEnrollmentConfig(base, { credentials, signal: controller.signal })
      setEnrollConfig({ k: 'ready', data: cfg })
      return cfg
    } catch (e) {
      setEnrollConfig({ k: 'error', message: formatUserError(e, t) })
      return null
    } finally {
      clearTimeout(timer)
    }
  }, [base, credentials])

  useEffect(() => { void loadGroups() }, [loadGroups])
  useEffect(() => { void loadTokens() }, [loadTokens])
  useEffect(() => { void loadEnrollConfig() }, [loadEnrollConfig])

  useEffect(() => {
    if (groups.k === 'ready' && groups.data.length > 0) {
      if (!groupId) setGroupId(groups.data[0].id)
      if (!scriptGroupId) setScriptGroupId(groups.data[0].id)
    }
  }, [groups, groupId, scriptGroupId])

  useEffect(() => {
    if (tokens.k !== 'ready') return
    setWindowsIssued((prev) => {
      if (!prev) return prev
      const match = tokens.data.find((tok) => tok.id === prev.id)
      if (!match || (match.status === prev.status && match.uses_count === prev.uses_count)) return prev
      return { ...prev, status: match.status, uses_count: match.uses_count }
    })
  }, [tokens])

  const groupName = (id: string): string =>
    groups.k === 'ready' ? groups.data.find((g) => g.id === id)?.name ?? shortId(id) : shortId(id)

  const issue = async () => {
    if (!groupId || issuing || groups.k !== 'ready') return
    setIssuing(true)
    setIssueError(null)
    try {
      const ssid = wifi.ssid.trim()
      const [token] = await Promise.all([
        issueEnrollmentToken(base, {
          group_id: groupId, ttl_seconds: ttlSeconds, max_uses: maxUses,
          ...(ssid ? {
            wifi_ssid: ssid, wifi_security: wifi.security, wifi_hidden: wifi.hidden,
            ...(wifi.security !== 'NONE' && wifi.password ? { wifi_password: wifi.password } : {}),
          } : {}),
        }, { credentials }),
        loadEnrollConfig(),
      ])
      setIssued(token)
      toast({ tone: 'ok', title: t('enrollLive.issued') })
      await loadTokens()
    } catch (e) {
      setIssueError(formatUserError(e, t))
    } finally {
      setIssuing(false)
    }
  }

  const revoke = async (id: string) => {
    setRevoking(id)
    try {
      const updated = await revokeEnrollmentToken(base, id, { credentials })
      // Keep the one-time QR card in step with the server: the raw token stays visible
      // (it is already on screen), but its badge and warning must say it is revoked.
      setIssued((prev) => prev && prev.id === id ? { ...prev, ...updated } : prev)
      setWindowsIssued((prev) => prev && prev.id === id ? { ...prev, ...updated } : prev)
      toast({ tone: 'ok', title: t('enrollLive.revoked') })
      await loadTokens()
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t) })
    } finally {
      setRevoking(null)
    }
  }

  const revokeZone = useRevokeZone(revoke)

  const qrValue = useMemo(
    () => issued ? JSON.stringify(provisioningPayload(issued)) : '',
    [issued],
  )
  const prettyPayload = useMemo(
    () => issued ? JSON.stringify(provisioningPayload(issued), null, 2) : '',
    [issued],
  )

  const copy = (value: string) => {
    void navigator.clipboard?.writeText(value)
    toast({ tone: 'ok', title: t('common.copied') })
  }

  const validScriptDeviceCount = Number.isInteger(scriptDeviceCount) && scriptDeviceCount >= 1 && scriptDeviceCount <= 50

  const downloadAdbScript = async () => {
    if (!scriptGroupId || !validScriptDeviceCount || downloadingScript || groups.k !== 'ready') return
    setDownloadingScript(true)
    setScriptError(null)
    try {
      const res = await downloadAdbProvisioningScript(
        base,
        { group_id: scriptGroupId, platform: scriptPlatform, ttl_seconds: 1800, device_count: scriptDeviceCount },
        { credentials },
      )
      const blob = new Blob([res.content], { type: 'text/plain;charset=utf-8' })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = res.filename
      document.body.appendChild(a)
      a.click()
      a.remove()
      URL.revokeObjectURL(url)
      setDownloadedScript(res)
      toast({ tone: 'ok', title: t('enrollLive.adbScript.downloaded', { file: res.filename }) })
      await loadTokens()
    } catch (e) {
      if (e instanceof ApiError && e.issues && e.issues.length > 0) {
        const first = e.issues[0]
        setScriptError(t('enrollLive.configIssues.codes.' + first.code, {
          defaultValue: t('enrollLive.configIssues.unknown'),
          url: enrollConfig.k === 'ready' ? enrollConfig.data.agent_public_url : '',
        }))
        void loadEnrollConfig()
      } else {
        setScriptError(formatUserError(e, t))
      }
    } finally {
      setDownloadingScript(false)
    }
  }

  return (
    <div className="mx-4 mb-6 space-y-4 sm:mx-6">
      {confirmDialog}
      {readonlyReason && (
        <div role="note" data-testid="enrollment-readonly-notice" className="rounded-card border border-line bg-sunken px-4 py-3 text-[13px] text-ink-2">
          <p className="font-semibold text-ink">{t('enrollLive.readOnly.title')}</p>
          <p className="mt-0.5">{t(`enrollLive.readOnly.${readonlyReason}`)}</p>
        </div>
      )}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Segmented
          label={t('enrollLive.platformTab.label')}
          value={platformTab}
          onChange={setPlatformTab}
          size="md"
          options={[
            { value: 'android', label: t('enrollLive.platformTab.android') },
            { value: 'windows', label: t('enrollLive.platformTab.windows') },
          ]}
        />
      </div>
      <div className="grid grid-cols-1 gap-4 2xl:grid-cols-[minmax(0,1fr)_480px]">
      <Card className="h-fit overflow-hidden" data-testid="enrollment-tokens-card">
        <div className="card-head">
          <IconTile size="sm" tone="warn"><KeyRound className="size-4" /></IconTile>
          <h2>{t('enrollLive.listTitle')}</h2>
          <div className="ml-auto">
            <Button size="sm" onClick={() => void loadTokens()} aria-label={t('live.reload')}><RefreshCw className="size-3.5" /></Button>
          </div>
        </div>
        <p className="border-b border-line px-4 py-2 text-[13px] text-ink-3 sm:px-5">{t('enrollLive.note')}</p>
        {tokens.k === 'loading' && (
          <div className="space-y-2 p-5" aria-busy="true">{[0, 1, 2].map((i) => <div key={i} className="h-9 animate-pulse rounded-ctl bg-sunken" />)}</div>
        )}
        {tokens.k === 'error' && (
          <div className="flex items-start gap-2 p-5 text-[13px] text-danger" role="alert">
            <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden />
            <span>{tokens.message}</span>
          </div>
        )}
        {tokens.k === 'ready' && tokens.data.length === 0 && (
          <div className="p-10 text-center text-[13px] text-ink-3">{t('enrollLive.empty')}</div>
        )}
        {tokens.k === 'ready' && tokens.data.length > 0 && (
          <div className="overflow-x-auto">
            <table className="w-full min-w-[680px] text-left text-[14px]">
              <thead className="bg-surface">
                <tr className="h-9 border-b border-line">
                  {(['token', 'group', 'uses', 'expires', 'status'] as const).map((k) => (
                    <th key={k} className="px-5 font-normal whitespace-nowrap"><MechLabel>{t('enrollLive.col.' + k)}</MechLabel></th>
                  ))}
                  <th className="px-5" />
                </tr>
              </thead>
              <tbody>
                {tokens.data.map((tok) => (
                  <Fragment key={tok.id}>
                  <tr className="border-b border-line last:border-0">
                    <td className="px-5 py-2.5">
                      <div className="font-mono text-[12px]" title={tok.id}>{shortId(tok.id)}</div>
                      <div className="text-[11px] text-ink-3">{fmtDateTime(Date.parse(tok.created_at))}</div>
                      <div className="text-[11px] text-ink-3">{t('enrollLive.secretOnce')}</div>
                    </td>
                    <td className="px-5 py-2.5">
                      <div className="text-[13px]">{groupName(tok.group_id)}</div>
                      <div className="font-mono text-[11px] text-ink-3" title={tok.group_id}>{shortId(tok.group_id)}</div>
                    </td>
                    <td className="px-5 py-2.5 font-mono text-[12px]">{tok.uses_count} / {tok.max_uses ?? '—'}</td>
                    <td className="px-5 py-2.5 tnum text-[12px]">{tok.expires_at ? fmtDateTime(Date.parse(tok.expires_at)) : t('enrollLive.noExpiry')}</td>
                    <td className="px-5 py-2.5">
                      <Badge tone={statusTone(tok.status)}>{t('enroll.status.' + tok.status, { defaultValue: tok.status })}</Badge>
                    </td>
                    <td className="px-5 py-2.5 text-right">
                      <Button size="sm" variant="ghost" onClick={() => setBatchId(tok.id)}>{t('enrollLive.batchProgress')}</Button>
                      {canWrite && tok.status !== 'revoked' && revokeZone.armedId !== tok.id && (
                        <Button size="sm" variant="ghost" className="text-danger" disabled={revoking === tok.id || revokeZone.armedId != null} onClick={() => revokeZone.arm(tok.id)} data-testid="enrollment-revoke">
                          <Ban className="size-3.5" />{t('enrollLive.revoke')}
                        </Button>
                      )}
                      {!canWrite && tok.status !== 'revoked' && (
                        <Badge tone="neutral">{t('enrollLive.readOnly.badge')}</Badge>
                      )}
                    </td>
                  </tr>
                  {revokeZone.armedId === tok.id && (
                    <tr className="border-b border-line">
                      <td colSpan={6} className="px-5 py-3">{revokeZone.zone}</td>
                    </tr>
                  )}
                  </Fragment>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {tokens.k === 'ready' && moreTokens && (
          <p className="border-t border-line px-5 py-2.5 text-[12px] text-ink-3">{t('enrollLive.moreTokens')}</p>
        )}
      </Card>

      <div className="space-y-4">
        {platformTab === 'windows' && windowsLocked ? (
          <EditionNotice feature="windows_agent" />
        ) : platformTab === 'windows' ? (
          <>
            {batchId && <BatchProgress key={batchId} base={base} id={batchId} close={() => setBatchId(null)} />}
            <WindowsEnrollmentTab
              base={base}
              credentials={credentials}
              groups={groups}
              enrollConfig={enrollConfig}
              admin={admin}
              license={license}
              groupName={groupName}
              issued={windowsIssued}
              onIssuedChange={setWindowsIssued}
              onReloadConfig={loadEnrollConfig}
              onTokensChanged={loadTokens}
              canIssue={canWrite}
            />
          </>
        ) : (
          <>
        {enrollConfig.k === 'ready' && enrollConfig.data.issues.length > 0 && (
          <div role="status" data-testid="provisioning-config-banner" className="rounded-card border border-safety/50 bg-safety-soft p-4 text-[12px] text-safety-ink">
            <div className="flex items-start gap-2 font-semibold">
              <AlertTriangle className="mt-[1px] size-4 shrink-0" aria-hidden />
              <span>{t('enrollLive.configIssues.title')}</span>
            </div>
            <ul className="mt-2 list-disc space-y-1 pl-5">
              {enrollConfig.data.issues.map((iss) => (
                <li key={iss.code}>
                  {t('enrollLive.configIssues.codes.' + iss.code, {
                    defaultValue: t('enrollLive.configIssues.unknown'),
                    url: enrollConfig.data.agent_public_url,
                  })}
                </li>
              ))}
            </ul>
            <p className="mt-2.5">
              {admin?.instance_admin
                ? <Link to="/settings" search={enrollmentFixSearch(enrollConfig.k === 'ready' ? enrollConfig.data.issues : [])} className="font-semibold underline underline-offset-2 hover:opacity-80">{t('enrollLive.configIssues.openSettings')} →</Link>
                : <span>{t('enrollLive.configIssues.contactAdmin')}</span>}
            </p>
          </div>
        )}

        {canWrite ? (
        <Card className="overflow-hidden" data-testid="enrollment-issue-card">
          <div className="card-head"><IconTile size="sm"><Plus className="size-4" /></IconTile><h2>{t('enrollLive.issueTitle')}</h2></div>
          <div className="space-y-3 p-5">
            {groups.k === 'error' && <p role="alert" className="text-[12px] text-danger">{groups.message}</p>}
            <label className="flex flex-col gap-1.5">
              <span className="label-mech">{t('enrollLive.group')}</span>
              <select
                value={groupId} disabled={groups.k !== 'ready' || issuing}
                onChange={(e) => setGroupId(e.target.value)}
                className="h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink disabled:opacity-60"
              >
                {groups.k === 'loading' && <option value="">{t('enrollLive.loadingGroups')}</option>}
                {groups.k === 'ready' && groups.data.length === 0 && <option value="">{t('enrollLive.noGroups')}</option>}
                {groups.k === 'ready' && groups.data.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
              </select>
            </label>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <label className="flex flex-col gap-1.5">
                <span className="label-mech">{t('enrollLive.ttl')}</span>
                <select value={ttlSeconds} disabled={issuing} onChange={(e) => setTtlSeconds(Number(e.target.value))}
                  className="h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink">
                  {TTL_OPTIONS.map((o) => <option key={o.seconds} value={o.seconds}>{t('enrollLive.' + o.key)}</option>)}
                </select>
              </label>
              <label className="flex flex-col gap-1.5">
                <span className="label-mech">{t('enrollLive.maxUses')}</span>
                <select value={maxUses} disabled={issuing} onChange={(e) => setMaxUses(Number(e.target.value))}
                  className="h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink">
                  {USE_OPTIONS.map((n) => <option key={n} value={n}>{n}</option>)}
                </select>
              </label>
            </div>
            <p className="text-[13px] text-ink-3">{t('enrollLive.ttlNote')}</p>
            <details className="rounded-ctl border border-line px-3 py-2" open={wifi.ssid !== ''}>
              <summary className="cursor-pointer text-[13px] font-semibold text-ink-2">{t('enrollLive.wifi.title')}</summary>
              <div className="mt-2 space-y-2">
                <label className="flex flex-col gap-1.5">
                  <span className="label-mech">{t('enrollLive.wifi.ssid')}</span>
                  <input className={inputCls} value={wifi.ssid} maxLength={32} disabled={issuing} aria-label={t('enrollLive.wifi.ssid')}
                    onChange={(e) => setWifi({ ...wifi, ssid: e.target.value })} />
                </label>
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                  <label className="flex flex-col gap-1.5">
                    <span className="label-mech">{t('enrollLive.wifi.security')}</span>
                    <select value={wifi.security} disabled={issuing || !wifi.ssid} onChange={(e) => setWifi({ ...wifi, security: e.target.value as WifiSecurity })}
                      aria-label={t('enrollLive.wifi.security')} className="h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink">
                      <option value="WPA">WPA/WPA2</option>
                      <option value="WEP">WEP</option>
                      <option value="NONE">{t('enrollLive.wifi.open')}</option>
                    </select>
                  </label>
                  <label className="flex flex-col gap-1.5">
                    <span className="label-mech">{t('enrollLive.wifi.password')}</span>
                    <input className={inputCls} type="password" autoComplete="new-password" value={wifi.password} aria-label={t('enrollLive.wifi.password')}
                      disabled={issuing || !wifi.ssid || wifi.security === 'NONE'} onChange={(e) => setWifi({ ...wifi, password: e.target.value })} />
                  </label>
                </div>
                <label className="flex items-center gap-2 text-[13px] text-ink-2">
                  <input type="checkbox" checked={wifi.hidden} disabled={issuing || !wifi.ssid} onChange={(e) => setWifi({ ...wifi, hidden: e.target.checked })} />
                  {t('enrollLive.wifi.hidden')}
                </label>
                <p className="text-[13px] text-ink-3">{t('enrollLive.wifi.note')}</p>
              </div>
            </details>
            <Button variant="primary" className="w-full" disabled={seatsFull(license) || !groupId || issuing || groups.k !== 'ready'} onClick={() => void issue()}>
              {issuing ? <Loader2 className="size-4 animate-spin" /> : <Plus className="size-4" />}
              {issuing ? t('enrollLive.issuing') : t('enrollLive.issue')}
            </Button>
            {seatsFull(license) && (
              <p className="text-[13px] text-safety-ink">
                {t('enrollWizard.checks.seats.missingFull', { used: license?.devices_used ?? 0, total: license?.seats ?? 0 })}
              </p>
            )}
            {issueError && (
              <p role="alert" className="rounded-ctl border border-danger/30 bg-danger-soft px-3 py-2 text-[12px] text-danger">
                {t('enrollLive.issueError', { message: issueError })}
              </p>
            )}
          </div>
        </Card>
        ) : null}

        {batchId && <BatchProgress key={batchId} base={base} id={batchId} close={() => setBatchId(null)} />}
        {canPrint && createPortal(
          <section id="enrollment-print-sheet" className="hidden print:block">
            {/* The dashboard root is hidden in print; this portaled sheet is outside it. */}
            <style>{`@media print { #root { display: none !important; } }`}</style>
            <h1>{t('enrollLive.printBatch')}</h1>
            <p>{groupName(issued.group_id)} · {t('enrollLive.maxUses')}: {issued.max_uses ?? '—'}</p>
            <p>{issued.expires_at ? fmtDateTime(Date.parse(issued.expires_at)) : t('enrollLive.noExpiry')}</p>
            <QrCode value={qrValue} size={360} />
            <h2>{t('enrollLive.operatorStepsTitle')}</h2>
            <ol>
              <li>{t('enrollLive.operatorSteps.1')}</li>
              <li>{t('enrollLive.operatorSteps.2')}</li>
              <li>{t('enrollLive.operatorSteps.3')}</li>
            </ol>
            <p>
              {issued.wifi_ssid
                ? t('enrollLive.wifiNotes.autoConnect', {
                  ssid: issued.wifi_ssid,
                  security: issued.wifi_security === 'NONE' ? t('enrollLive.wifi.open') : (issued.wifi_security ?? 'WPA'),
                })
                : t('enrollLive.wifiNotes.manual')}
            </p>
            <p>{t('enrollLive.printWarning')}</p>
          </section>, document.body)}
        {issued && (
          <Card className="overflow-hidden" data-testid="issued-qr-card">
            <div className="card-head">
              <IconTile size="sm"><QrCodeIcon className="size-4" /></IconTile>
              <h2>{t('enrollLive.qrTitle')}</h2>
              <span className="ml-auto flex items-center gap-2">
                {!blankQrReady && <span data-testid="qr-not-ready-badge"><Badge tone="warn">{t('enrollLive.qrBlockedBadge')}</Badge></span>}
                <Badge tone={statusTone(issued.status)}>{t('enroll.status.' + issued.status, { defaultValue: issued.status })}</Badge>
              </span>
            </div>
            <div className="p-5">
              {!blankQrReady && (
                <div className="mb-3 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[12px] text-safety-ink" data-testid="qr-not-ready-warning">
                  <p className="flex items-start gap-1.5 font-semibold">
                    <AlertTriangle className="mt-[1px] size-3.5 shrink-0" aria-hidden />
                    <span>{t('enrollLive.qrBlockedHint')}</span>
                  </p>
                  {enrollConfig.k === 'ready' && enrollConfig.data.issues.length > 0 && (
                    <ul className="mt-1.5 list-disc space-y-0.5 pl-5">
                      {enrollConfig.data.issues.map((iss) => (
                        <li key={iss.code}>
                          {t('enrollLive.configIssues.codes.' + iss.code, {
                            defaultValue: t('enrollLive.configIssues.unknown'),
                            url: enrollConfig.data.agent_public_url,
                          })}
                        </li>
                      ))}
                    </ul>
                  )}
                  {enrollConfig.k === 'error' && (
                    <p className="mt-1.5 whitespace-pre-line">{enrollConfig.message}</p>
                  )}
                  <p className="mt-1.5">
                    {admin?.instance_admin
                      ? <Link to="/settings" search={enrollmentFixSearch(enrollConfig.k === 'ready' ? enrollConfig.data.issues : [])} className="font-semibold underline underline-offset-2 hover:opacity-80">{t('enrollLive.configIssues.openSettings')} →</Link>
                      : <span>{t('enrollLive.configIssues.contactAdmin')}</span>}
                  </p>
                </div>
              )}
              {blankQrReady && (canProvisionBlankDevice(issued) ? (
                <p className="mb-3 flex items-start gap-1.5 rounded-ctl border border-line bg-sunken px-3 py-2 text-[12px] text-ink-2">
                  <CheckCircle2 className="mt-[1px] size-3.5 shrink-0" aria-hidden />{t('enrollLive.blankReady')}
                </p>
              ) : (
                <p className="mb-3 flex items-start gap-1.5 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[12px] text-safety-ink">
                  <AlertTriangle className="mt-[1px] size-3.5 shrink-0" aria-hidden />{t('enrollLive.provisional')}
                </p>
              ))}
              <div className="flex flex-wrap gap-5">
                <div className="relative shrink-0 rounded-[6px] border border-line bg-white p-1.5" data-testid="enrollment-qr-preview">
                  {blankQrReady ? (
                    <div className={issued.status === 'active' ? '' : 'pointer-events-none select-none opacity-30 grayscale'}>
                      <QrCode value={qrValue} size={208} />
                    </div>
                  ) : (
                    <div
                      data-testid="enrollment-qr-blocked"
                      className="flex size-[208px] flex-col items-center justify-center gap-2 rounded-[4px] border border-dashed border-safety/60 bg-safety-soft/40 p-4 text-center text-[12px] text-safety-ink"
                    >
                      <AlertTriangle className="size-6 shrink-0" aria-hidden />
                      <span className="font-semibold">{t('enrollLive.qrBlockedBadge')}</span>
                    </div>
                  )}
                </div>
                <dl className="min-w-0 flex-1 space-y-2.5 text-[13px]">
                  <div>
                    <dt className="label-mech">{t('enrollLive.tokenLabel')}</dt>
                    <dd className="break-all font-mono text-[12px]">{issued.token}</dd>
                  </div>
                  <div>
                    <dt className="label-mech">{t('enrollLive.server')}</dt>
                    <dd className="break-all font-mono text-[12px]">{issued.server_address}</dd>
                  </div>
                  <div>
                    <dt className="label-mech">{t('enrollLive.group')}</dt>
                    <dd>{groupName(issued.group_id)}</dd>
                  </div>
                  <div>
                    <dt className="label-mech">{t('enrollLive.col.expires')}</dt>
                    <dd className="tnum text-[12px]">{issued.expires_at ? fmtDateTime(Date.parse(issued.expires_at)) : t('enrollLive.noExpiry')}</dd>
                  </div>
                  <div>
                    <dt className="label-mech">{t('enrollLive.maxUses')}</dt>
                    <dd className="font-mono text-[12px]">{issued.uses_count} / {issued.max_uses ?? '—'}</dd>
                  </div>
                  {issued.wifi_ssid && (
                    <div>
                      <dt className="label-mech">{t('enrollLive.wifi.title')}</dt>
                      <dd className="text-[12px]">{issued.wifi_ssid} · {issued.wifi_security === 'NONE' ? t('enrollLive.wifi.open') : issued.wifi_security}{issued.wifi_hidden ? ` · ${t('enrollLive.wifi.hiddenShort')}` : ''}</dd>
                    </div>
                  )}
                </dl>
              </div>
              <div className="mt-3 space-y-2 rounded-ctl border border-line bg-sunken p-3 text-[12px]" data-testid="enrollment-operator-steps">
                <p className="font-semibold text-ink-2">{t('enrollLive.operatorStepsTitle')}</p>
                <ol className="list-decimal space-y-1 pl-5 text-ink-2">
                  <li>{t('enrollLive.operatorSteps.1')}</li>
                  <li>{t('enrollLive.operatorSteps.2')}</li>
                  <li>{t('enrollLive.operatorSteps.3')}</li>
                </ol>
                <div className="border-t border-line pt-2 text-ink-3" data-testid="enrollment-wifi-notes">
                  <span className="font-semibold text-ink-2">{t('enrollLive.wifiNotesTitle')}: </span>
                  {issued.wifi_ssid
                    ? t('enrollLive.wifiNotes.autoConnect', {
                      ssid: issued.wifi_ssid,
                      security: issued.wifi_security === 'NONE' ? t('enrollLive.wifi.open') : (issued.wifi_security ?? 'WPA'),
                    })
                    : t('enrollLive.wifiNotes.manual')}
                </div>
              </div>
              {issued.status === 'active'
                ? <p className="mt-3 text-[12px] font-medium text-safety-ink">{t('enrollLive.rawTokenHint')}</p>
                : <p className="mt-3 text-[12px] font-medium text-danger">{t('enrollLive.notActive')}</p>}
              <div className="mt-3 flex flex-wrap gap-2">
                <Button variant="primary" disabled={!blankQrReady} onClick={() => copy(qrValue)}><Copy className="size-4" />{t('enrollLive.copyPayload')}</Button>
                <Button onClick={() => copy(issued.token)}><Copy className="size-4" />{t('enrollLive.copyToken')}</Button>
                {canPrint && <Button onClick={() => void (async () => {
                  if (issued.expires_at && Date.parse(issued.expires_at) <= Date.now()) return
                  const fresh = await loadEnrollConfig()
                  if (!fresh || fresh.ready_for_blank_qr !== true || !canProvisionBlankDevice(issued)) return
                  if (!(await askConfirm(t('enrollLive.printWarning'), { title: t('enrollLive.printBatch'), confirmLabel: t('enrollLive.printBatch') }))) return
                  window.print()
                })()}>{t('enrollLive.printBatch')}</Button>}
                <Button onClick={() => { setIssued(null); setWifi(v => ({ ...v, password: '' })) }}>{t('common.close')}</Button>
              </div>
              <details className="mt-3">
                <summary className="cursor-pointer text-[12px] font-semibold text-ink-2">{t('enrollLive.payloadLabel')}</summary>
                <pre className="mt-2 max-h-56 overflow-auto rounded-ctl border border-line bg-sunken p-3 font-mono text-[11px] leading-relaxed text-ink-2">{prettyPayload}</pre>
              </details>
            </div>
          </Card>
        )}

        {canWrite && (
        <Card className="overflow-hidden" data-testid="adb-script-card">
          <div className="card-head">
            <IconTile size="sm" tone="danger"><Ban className="size-4" /></IconTile>
            <Terminal className="size-4 text-ink-3" aria-hidden />
            <h2 className="title-card">{t('enrollLive.adbScript.title')}</h2>
            <span className="ml-auto">
              <Badge tone="neutral">{t('enrollLive.adbScript.defaultsBadge', { count: validScriptDeviceCount ? scriptDeviceCount : 1 })}</Badge>
            </span>
          </div>
          <div className="space-y-3 p-5">
            <p className="text-[12px] text-ink-2">{t('enrollLive.adbScript.subtitle')}</p>
            <label className="flex flex-col gap-1.5">
              <span className="label-mech">{t('enrollLive.adbScript.group')}</span>
              <select
                data-testid="adb-script-group"
                value={scriptGroupId}
                disabled={groups.k !== 'ready' || downloadingScript}
                onChange={(e) => setScriptGroupId(e.target.value)}
                className={inputCls}
              >
                {groups.k === 'loading' && <option value="">{t('enrollLive.loadingGroups')}</option>}
                {groups.k === 'ready' && groups.data.length === 0 && <option value="">{t('enrollLive.noGroups')}</option>}
                {groups.k === 'ready' && groups.data.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
              </select>
            </label>
            <div className="grid gap-3 sm:grid-cols-[1fr_140px]">
              <div className="flex flex-col gap-1.5">
                <span className="label-mech">{t('enrollLive.adbScript.platform')}</span>
                <Segmented
                  label={t('enrollLive.adbScript.platform')}
                  value={scriptPlatform}
                  onChange={setScriptPlatform}
                  options={[
                    { value: 'windows', label: t('enrollLive.adbScript.windows') },
                    { value: 'unix', label: t('enrollLive.adbScript.unix') },
                  ]}
                />
              </div>
              <label className="flex flex-col gap-1.5">
                <span className="label-mech">{t('enrollLive.adbScript.deviceCount')}</span>
                <input
                  data-testid="adb-script-device-count"
                  type="number"
                  min={1}
                  max={50}
                  step={1}
                  disabled={downloadingScript}
                  value={Number.isNaN(scriptDeviceCount) ? '' : scriptDeviceCount}
                  onChange={(e) => setScriptDeviceCount(e.target.value === '' ? Number.NaN : Number(e.target.value))}
                  className={inputCls}
                />
              </label>
            </div>
            <p className="text-[11px] text-ink-3">{t('enrollLive.adbScript.deviceCountNote')}</p>
            <p className="text-[11px] text-ink-3">{t('enrollLive.adbScript.defaultsNote')}</p>
            <Button
              variant="primary"
              className="w-full"
              data-testid="adb-script-download"
              disabled={seatsFull(license) || !scriptGroupId || !validScriptDeviceCount || downloadingScript || groups.k !== 'ready' || enrollConfig.k !== 'ready' || !enrollConfig.data.ready_for_adb_script}
              onClick={() => void downloadAdbScript()}
            >
              {downloadingScript ? <Loader2 className="size-4 animate-spin" /> : <Download className="size-4" />}
              {downloadingScript ? t('enrollLive.adbScript.downloading') : t('enrollLive.adbScript.download')}
            </Button>
            {enrollConfig.k === 'ready' && !enrollConfig.data.ready_for_adb_script && (
              <p className="text-[12px] text-safety-ink">{t('enrollLive.adbScript.blockedHint')}</p>
            )}
            {seatsFull(license) && (
              <p data-testid="adb-script-seats-full" className="text-[13px] text-safety-ink">
                {t('enrollWizard.checks.seats.missingFull', { used: license?.devices_used ?? 0, total: license?.seats ?? 0 })}
              </p>
            )}
            {scriptError && (
              <p role="alert" className="rounded-ctl border border-danger/30 bg-danger-soft px-3 py-2 text-[12px] text-danger">
                {t('enrollLive.adbScript.errorPrefix', { message: scriptError })}
              </p>
            )}
            {downloadedScript && (
              <AdbScriptInstructions
                key={downloadedScript.tokenIds.join(',')}
                base={base}
                credentials={credentials}
                script={downloadedScript}
                tokens={tokens.k === 'ready' ? tokens.data : undefined}
                onRevoked={loadTokens}
              />
            )}
          </div>
        </Card>
        )}
          </>
        )}
      </div>
      </div>
    </div>
  )
}
