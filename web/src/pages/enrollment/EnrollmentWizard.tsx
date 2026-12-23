import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { createPortal } from 'react-dom'
import {
  AlertTriangle, Ban, Check, CheckCircle2, Copy, Download, Loader2, Monitor, Printer, RefreshCw, Smartphone, Terminal,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, Segmented, cx } from '../../components/ui'
import { QrCode } from '../../components/QrCode'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import {
  downloadAdbProvisioningScript,
  fetchEnrollmentBatchProgress,
  fetchEnrollmentConfig,
  fetchGroups,
  fetchLicense,
  issueEnrollmentToken,
  revokeEnrollmentToken,
  shortId,
  type ApiAdbScriptDownload,
  type ApiAdbScriptPlatform,
  type ApiEnrollmentConfig,
  type ApiGroup,
  type ApiIssuedEnrollmentToken,
  type ApiLicense,
} from '../../lib/api'
import { canProvisionBlankDevice, provisioningPayload } from '../../lib/enrollmentQr'
import { buildWindowsEnrollCommands, buildWindowsEnrollScript, evaluateWindowsReadiness } from '../../lib/windowsEnrollment'
import { fmtDateTime } from '../../lib/format'
import { formatUserError } from '../../lib/errors'
import { licenseBlocksEnrollment, licenseWriteState } from '../../lib/licenseReadiness'
import { ENROLLMENT_ISSUE_ROLES, ORG_MANAGE_ROLES } from '../../lib/roles'
import { useSession } from '../../app/AuthSession'
import { useToast } from '../../app/toast'
import { BatchProgress } from './BatchProgress'
import { LiveEnrollmentPanel } from './LiveEnrollmentPanel'

type Load<T> = { k: 'loading' } | { k: 'error'; message: string } | { k: 'ready'; data: T }
type Step = 1 | 2 | 3 | 4
type Platform = 'android' | 'windows'
type WifiSecurity = 'WPA' | 'WEP' | 'NONE'
type CheckStatus = 'ready' | 'warn' | 'missing'

const POLL_MS = 4000
const TTL_OPTIONS = [
  { seconds: 3600, key: 'ttl1h' },
  { seconds: 86400, key: 'ttl24h' },
  { seconds: 604800, key: 'ttl7d' },
] as const
const USE_OPTIONS = [1, 10, 50, 100] as const
const inputCls = 'h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink disabled:opacity-60'

const SERVER_ISSUE_CODES = new Set(['agent_public_url_missing', 'agent_public_url_not_https', 'agent_public_url_localhost', 'spki_pins_missing'])
const AGENT_ISSUE_CODES = new Set([
  'agent_apk_url_missing', 'agent_apk_url_not_https', 'agent_apk_url_localhost',
  'agent_apk_sha256_missing', 'agent_apk_ca_missing', 'agent_apk_private_ca_qr_unsupported',
  'agent_apk_signature_checksum_missing',
])
const AGENT_NETWORK_CODES = new Set(['agent_apk_url_not_https', 'agent_apk_url_localhost', 'agent_apk_ca_missing', 'agent_apk_private_ca_qr_unsupported'])

function statusBadge(status: CheckStatus, label: string) {
  const tone = status === 'ready' ? 'ok' : status === 'warn' ? 'warn' : 'danger'
  return <Badge tone={tone}>{label}</Badge>
}

export function EnrollmentWizard({ base }: { base: string }) {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const credentials: RequestCredentials = mode === 'api' ? 'include' : 'omit'
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()

  const [step, setStep] = useState<Step>(1)
  const [groups, setGroups] = useState<Load<ApiGroup[]>>({ k: 'loading' })
  const [enrollConfig, setEnrollConfig] = useState<Load<ApiEnrollmentConfig>>({ k: 'loading' })
  const [license, setLicense] = useState<ApiLicense | null>(null)
  const [licenseUnread, setLicenseUnread] = useState(false)
  const [rechecking, setRechecking] = useState(false)

  const [platform, setPlatform] = useState<Platform>('android')
  const [groupId, setGroupId] = useState('')
  const [ttlSeconds, setTtlSeconds] = useState<number>(86400)
  const [maxUses, setMaxUses] = useState<number>(1)
  const [wifi, setWifi] = useState<{ ssid: string; password: string; security: WifiSecurity; hidden: boolean }>({
    ssid: '', password: '', security: 'WPA', hidden: false,
  })

  const [issuing, setIssuing] = useState(false)
  const [issueError, setIssueError] = useState<string | null>(null)
  const [issued, setIssued] = useState<ApiIssuedEnrollmentToken | null>(null)
  const [enrolledDevice, setEnrolledDevice] = useState<{ id: string; serial_number?: string; last_seen_at?: string } | null>(null)
  const [checkingStatus, setCheckingStatus] = useState(false)
  const [showBatch, setShowBatch] = useState(false)
  const [revoking, setRevoking] = useState(false)
  const [advancedOpen, setAdvancedOpen] = useState(false)

  // ADB script controls inside Lanjutan on Step 3
  const [scriptPlatform, setScriptPlatform] = useState<ApiAdbScriptPlatform>(() =>
    typeof navigator !== 'undefined' && /Win/i.test(navigator.platform || navigator.userAgent) ? 'windows' : 'unix',
  )
  const [scriptDeviceCount, setScriptDeviceCount] = useState<number>(1)
  const [downloadingScript, setDownloadingScript] = useState(false)
  const [scriptError, setScriptError] = useState<string | null>(null)
  const [downloadedScript, setDownloadedScript] = useState<ApiAdbScriptDownload | null>(null)

  const loadAll = useCallback(async (signal?: AbortSignal) => {
    setRechecking(true)
    const [gRes, cRes, lRes] = await Promise.allSettled([
      fetchGroups(base, signal, credentials),
      fetchEnrollmentConfig(base, { credentials, signal }),
      fetchLicense(base, { credentials, signal }),
    ])
    if (signal?.aborted) return
    if (gRes.status === 'fulfilled') {
      setGroups({ k: 'ready', data: gRes.value.groups })
      setGroupId((prev) => prev || gRes.value.groups[0]?.id || '')
    } else {
      setGroups({ k: 'error', message: formatUserError(gRes.reason, t) })
    }
    if (cRes.status === 'fulfilled') {
      setEnrollConfig({ k: 'ready', data: cRes.value })
    } else {
      setEnrollConfig({ k: 'error', message: formatUserError(cRes.reason, t) })
    }
    if (lRes.status === 'fulfilled') {
      setLicense(lRes.value)
      setLicenseUnread(false)
    } else {
      setLicense(null)
      setLicenseUnread(true)
    }
    setRechecking(false)
  }, [base, credentials, t])

  useEffect(() => {
    const c = new AbortController()
    void loadAll(c.signal)
    return () => c.abort()
  }, [loadAll])

  const roleMayIssue = admin != null && ENROLLMENT_ISSUE_ROLES.has(admin.role)
  const canCreateGroup = admin != null && ORG_MANAGE_ROLES.has(admin.role)
  const canManageLicense = license?.managed ?? Boolean(admin?.instance_admin)
  const isInstanceAdmin = Boolean(admin?.instance_admin)
  const writeState = licenseWriteState(license, licenseUnread)
  const canWrite = roleMayIssue && writeState === 'ok' && !licenseBlocksEnrollment(license)

  // Compute real prerequisite checks (no fake/hardcoded data).
  const groupCheck: { status: CheckStatus; detail: string } = useMemo(() => {
    if (groups.k === 'loading') return { status: 'missing', detail: '…' }
    if (groups.k === 'error') return { status: 'missing', detail: groups.message }
    if (groups.data.length === 0) return { status: 'missing', detail: t('enrollWizard.checks.groups.missing') }
    return { status: 'ready', detail: t('enrollWizard.checks.groups.ok', { count: groups.data.length }) }
  }, [groups, t])

  const seatCheck: { status: CheckStatus; detail: string; fixKey: 'fixConnect' | 'fixManage' } = useMemo(() => {
    if (licenseUnread || !license) {
      return { status: 'missing', detail: t('enrollWizard.checks.seats.missingUnknown'), fixKey: 'fixManage' }
    }
    if (license.state === 'unlicensed') {
      if (license.strict_unlicensed) {
        return { status: 'missing', detail: t('enrollWizard.checks.seats.missingNoLicense'), fixKey: 'fixConnect' }
      }
      return { status: 'ready', detail: t('enrollWizard.checks.seats.okUnlicensed'), fixKey: 'fixConnect' }
    }
    if (license.state !== 'valid' && license.state !== 'grace') {
      return {
        status: 'missing',
        detail: t('enrollWizard.checks.seats.missingState'),
        fixKey: license.server_url ? 'fixManage' : 'fixConnect',
      }
    }
    const total = license.seats ?? 0
    const used = license.devices_used ?? 0
    if (license.writes_blocked) {
      return { status: 'missing', detail: t('enrollWizard.checks.seats.missingState'), fixKey: 'fixManage' }
    }
    if (total > 0 && used >= total) {
      return { status: 'missing', detail: t('enrollWizard.checks.seats.missingFull', { used, total }), fixKey: 'fixManage' }
    }
    if (total > 0) {
      return { status: 'ready', detail: t('enrollWizard.checks.seats.ok', { free: total - used, total }), fixKey: 'fixManage' }
    }
    return { status: 'ready', detail: t('enrollWizard.checks.seats.okUnlicensed'), fixKey: 'fixManage' }
  }, [license, licenseUnread, t])

  const serverCheck: { status: CheckStatus; detail: string } = useMemo(() => {
    if (enrollConfig.k === 'loading') return { status: 'missing', detail: '…' }
    if (enrollConfig.k === 'error') return { status: 'missing', detail: enrollConfig.message }
    const cfg = enrollConfig.data
    const serverIssues = cfg.issues.filter((i) => SERVER_ISSUE_CODES.has(i.code))
    if (serverIssues.length > 0) {
      const msg = serverIssues.map((iss) => t('enrollLive.configIssues.codes.' + iss.code, {
        defaultValue: t('enrollLive.configIssues.unknown'),
        url: cfg.agent_public_url,
      })).join(' ')
      return { status: 'missing', detail: msg }
    }
    if (!cfg.agent_public_url) return { status: 'missing', detail: t('enrollWizard.checks.server.missingUrl') }
    if (!cfg.has_spki_pins) return { status: 'missing', detail: t('enrollWizard.checks.server.missingPins') }
    return { status: 'ready', detail: t('enrollWizard.checks.server.ok', { url: cfg.agent_public_url }) }
  }, [enrollConfig, t])

  const agentCheck: { status: CheckStatus; detail: string; needsNetwork: boolean } = useMemo(() => {
    if (enrollConfig.k === 'loading') return { status: 'missing', detail: '…', needsNetwork: false }
    if (enrollConfig.k === 'error') return { status: 'missing', detail: enrollConfig.message, needsNetwork: false }
    const cfg = enrollConfig.data
    const apkIssues = cfg.issues.filter((i) => AGENT_ISSUE_CODES.has(i.code))
    const needsNetwork = apkIssues.some((i) => AGENT_NETWORK_CODES.has(i.code))
    if (apkIssues.length > 0) {
      // Only private-CA QR warning still permits USB ADB / Windows enrollment.
      if (cfg.ready_for_adb_script && apkIssues.every((i) => i.code === 'agent_apk_private_ca_qr_unsupported')) {
        return { status: 'warn', detail: t('enrollWizard.checks.agent.warnAdbOnly'), needsNetwork: true }
      }
      const msg = apkIssues.map((iss) => t('enrollLive.configIssues.codes.' + iss.code, {
        defaultValue: t('enrollLive.configIssues.unknown'),
        url: cfg.agent_public_url,
      })).join(' ')
      return { status: 'missing', detail: msg, needsNetwork }
    }
    if (!cfg.agent_apk_url) return { status: 'missing', detail: t('enrollWizard.checks.agent.missing'), needsNetwork: false }
    return {
      status: 'ready',
      detail: cfg.agent_apk_version
        ? t('enrollWizard.checks.agent.ok', { version: cfg.agent_apk_version })
        : t('enrollWizard.checks.agent.okNoVersion'),
      needsNetwork: false,
    }
  }, [enrollConfig, t])

  const allReady = groupCheck.status === 'ready'
    && seatCheck.status === 'ready'
    && serverCheck.status === 'ready'
    && agentCheck.status !== 'missing'

  // Poll the real server for a device enrolled with the current issued token.
  const checkEnrolled = useCallback(async (signal?: AbortSignal) => {
    if (!issued || enrolledDevice) return
    setCheckingStatus(true)
    try {
      const progress = await fetchEnrollmentBatchProgress(base, issued.id, '', signal)
      if (signal?.aborted) return
      if (progress.devices && progress.devices.length > 0) {
        setEnrolledDevice(progress.devices[0])
        setStep(4)
        // Refresh license counts so Step 4 shows real remaining quota.
        fetchLicense(base, { credentials, signal })
          .then((v) => { if (!signal?.aborted) setLicense(v) })
          .catch(() => {})
      }
    } catch {
      /* transient poll errors simply retry on next tick or manual click */
    } finally {
      if (!signal?.aborted) setCheckingStatus(false)
    }
  }, [base, credentials, enrolledDevice, issued])

  useEffect(() => {
    if (step !== 3 || !issued || enrolledDevice) return
    const c = new AbortController()
    const id = setInterval(() => { void checkEnrolled(c.signal) }, POLL_MS)
    return () => { clearInterval(id); c.abort() }
  }, [step, issued, enrolledDevice, checkEnrolled])

  const groupName = (id: string) =>
    groups.k === 'ready' ? groups.data.find((g) => g.id === id)?.name ?? shortId(id) : shortId(id)

  const issue = async () => {
    if (!groupId || issuing || !canWrite || groups.k !== 'ready') return
    setIssuing(true)
    setIssueError(null)
    try {
      const ssid = wifi.ssid.trim()
      const body = platform === 'windows'
        ? { group_id: groupId, ttl_seconds: ttlSeconds, max_uses: 1 }
        : {
            group_id: groupId,
            ttl_seconds: ttlSeconds,
            max_uses: maxUses,
            ...(ssid ? {
              wifi_ssid: ssid,
              wifi_security: wifi.security,
              wifi_hidden: wifi.hidden,
              ...(wifi.security !== 'NONE' && wifi.password ? { wifi_password: wifi.password } : {}),
            } : {}),
          }
      const [tok, cfg] = await Promise.all([
        issueEnrollmentToken(base, body, { credentials }),
        fetchEnrollmentConfig(base, { credentials }).catch(() => null),
      ])
      if (cfg) setEnrollConfig({ k: 'ready', data: cfg })
      setIssued(tok)
      setEnrolledDevice(null)
      setShowBatch(false)
      setStep(3)
      toast({ tone: 'ok', title: t('enrollLive.issued') })
    } catch (e) {
      setIssueError(formatUserError(e, t))
    } finally {
      setIssuing(false)
    }
  }

  const revokeCurrent = async () => {
    if (!issued || revoking || issued.status === 'revoked') return
    if (!(await askConfirm(t('enrollLive.revokeConfirm'), { danger: true }))) return
    setRevoking(true)
    try {
      const updated = await revokeEnrollmentToken(base, issued.id, { credentials })
      setIssued((prev) => prev && prev.id === updated.id ? { ...prev, ...updated } : prev)
      toast({ tone: 'ok', title: t('enrollLive.revoked') })
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t) })
    } finally {
      setRevoking(false)
    }
  }

  const validScriptDeviceCount = Number.isInteger(scriptDeviceCount) && scriptDeviceCount >= 1 && scriptDeviceCount <= 50
  const downloadAdbScript = async () => {
    if (!groupId || !validScriptDeviceCount || downloadingScript || groups.k !== 'ready') return
    setDownloadingScript(true)
    setScriptError(null)
    try {
      const res = await downloadAdbProvisioningScript(
        base,
        { group_id: groupId, platform: scriptPlatform, ttl_seconds: 1800, device_count: scriptDeviceCount },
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
    } catch (e) {
      setScriptError(formatUserError(e, t))
    } finally {
      setDownloadingScript(false)
    }
  }

  const copy = (value: string) => {
    void navigator.clipboard?.writeText(value)
    toast({ tone: 'ok', title: t('common.copied') })
  }

  const blankQrReady = enrollConfig.k === 'ready' && enrollConfig.data.ready_for_blank_qr === true
  const qrValue = useMemo(() => issued ? JSON.stringify(provisioningPayload(issued)) : '', [issued])
  const prettyPayload = useMemo(() => issued ? JSON.stringify(provisioningPayload(issued), null, 2) : '', [issued])
  const canPrint = blankQrReady && issued != null && issued.status === 'active'
    && (!issued.expires_at || Date.parse(issued.expires_at) > Date.now()) && canProvisionBlankDevice(issued)
  const windowsReadiness = useMemo(
    () => enrollConfig.k === 'ready' ? evaluateWindowsReadiness(enrollConfig.data) : { ready: false, issues: [] },
    [enrollConfig],
  )
  const windowsCommands = useMemo(() => {
    if (!issued || platform !== 'windows') return null
    try {
      return { ok: true as const, commands: buildWindowsEnrollCommands(issued), script: buildWindowsEnrollScript(issued) }
    } catch (e) {
      return { ok: false as const, error: e instanceof Error ? e.message : String(e) }
    }
  }, [issued, platform])

  const steps: { n: Step; label: string }[] = [
    { n: 1, label: t('enrollWizard.steps.check') },
    { n: 2, label: t('enrollWizard.steps.choose') },
    { n: 3, label: t('enrollWizard.steps.connect') },
    { n: 4, label: t('enrollWizard.steps.done') },
  ]

  const activeStep: Step = step === 4 && !enrolledDevice ? 1 : step

  const checkRows = [
    {
      id: 'groups',
      title: t('enrollWizard.checks.groups.title'),
      status: groupCheck.status,
      detail: groupCheck.detail,
      fix: canCreateGroup
        ? <Link to="/groups" search={{ returnTo: 'enrollment' }}><Button size="sm" variant="primary">{t('enrollWizard.checks.groups.fix')}</Button></Link>
        : <span className="text-[12px] text-ink-3">{t('enrollWizard.checks.groups.contact')}</span>,
    },
    {
      id: 'seats',
      title: t('enrollWizard.checks.seats.title'),
      status: seatCheck.status,
      detail: seatCheck.detail,
      fix: canManageLicense
        ? <Link to="/settings" search={{ tab: 'license', returnTo: 'enrollment' }}><Button size="sm" variant="primary">{t('enrollWizard.checks.seats.' + seatCheck.fixKey)}</Button></Link>
        : <span className="text-[12px] text-ink-3">{t('enrollWizard.checks.seats.contact')}</span>,
    },
    {
      id: 'server',
      title: t('enrollWizard.checks.server.title'),
      status: serverCheck.status,
      detail: serverCheck.detail,
      fix: isInstanceAdmin
        ? <Link to="/settings" search={{ tab: 'server', panel: 'network', returnTo: 'enrollment' }}><Button size="sm" variant="primary">{t('enrollWizard.checks.server.fix')}</Button></Link>
        : <span className="text-[12px] text-ink-3">{t('enrollWizard.checks.server.contact')}</span>,
    },
    {
      id: 'agent',
      title: t('enrollWizard.checks.agent.title'),
      status: agentCheck.status,
      detail: agentCheck.detail,
      fix: isInstanceAdmin
        ? <Link to="/settings" search={{ tab: 'server', panel: agentCheck.needsNetwork ? 'network' : 'agent', returnTo: 'enrollment' }}>
            <Button size="sm" variant="primary">{t(agentCheck.needsNetwork ? 'enrollWizard.checks.agent.fixNetwork' : 'enrollWizard.checks.agent.fix')}</Button>
          </Link>
        : <span className="text-[12px] text-ink-3">{t('enrollWizard.checks.agent.contact')}</span>,
    },
  ]

  return (
    <div className="mx-auto max-w-[920px] space-y-4 px-4 pb-8 sm:px-6" data-testid="enroll-wizard">
      {confirmDialog}

      <ol className="grid grid-cols-2 overflow-hidden rounded-card border border-line bg-surface text-[13px] sm:grid-cols-4" aria-label={t('enroll.title')}>
        {steps.map((s) => {
          const current = activeStep === s.n
          const done = activeStep > s.n
          return (
            <li
              key={s.n}
              aria-current={current ? 'step' : undefined}
              className={cx(
                'flex items-center gap-2 border-b border-r border-line px-3 py-2.5 sm:border-b-0 sm:last:border-r-0',
                current ? 'bg-sunken font-semibold text-ink' : done ? 'text-ink-2' : 'text-ink-3',
              )}
            >
              <span className={cx(
                'flex size-5 shrink-0 items-center justify-center rounded-full text-[11px] font-bold',
                done ? 'bg-ok text-on-danger' : current ? 'bg-graphite text-on-graphite' : 'border border-line-strong',
              )}>
                {done ? <Check className="size-3" /> : s.n}
              </span>
              <span className="truncate">{s.label}</span>
            </li>
          )
        })}
      </ol>

      {activeStep === 1 && (
        <Card className="overflow-hidden" data-testid="enroll-step-1">
          <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
            <div>
              <h2 className="text-[16px] font-semibold">{t('enrollWizard.checkTitle')}</h2>
              <p className="text-[13px] text-ink-3">{t('enrollWizard.checkHint')}</p>
            </div>
            <Button size="sm" className="ml-auto" disabled={rechecking} onClick={() => void loadAll()}>
              <RefreshCw className={cx('size-3.5', rechecking && 'animate-spin')} />{t('enrollWizard.recheck')}
            </Button>
          </div>
          <ul className="divide-y divide-line">
            {checkRows.map((row) => (
              <li key={row.id} data-testid={`check-${row.id}`} className="flex flex-wrap items-center gap-3 px-5 py-3.5 sm:flex-nowrap">
                <div className="w-[82px] shrink-0">
                  {statusBadge(row.status, t('enrollWizard.status.' + row.status))}
                </div>
                <div className="min-w-0 flex-1">
                  <p className="text-[14px] font-semibold text-ink">{row.title}</p>
                  <p className="break-words text-[13px] text-ink-2">{row.detail}</p>
                </div>
                {row.status !== 'ready' && <div className="shrink-0">{row.fix}</div>}
              </li>
            ))}
          </ul>
          {enrollConfig.k === 'ready' && enrollConfig.data.issues.length > 0 && (
            <div role="status" data-testid="provisioning-config-banner" className="border-t border-line bg-safety-soft px-5 py-3 text-[12px] text-safety-ink">
              <ul className="list-disc space-y-1 pl-5">
                {enrollConfig.data.issues.map((iss) => (
                  <li key={iss.code}>
                    {t('enrollLive.configIssues.codes.' + iss.code, {
                      defaultValue: t('enrollLive.configIssues.unknown'),
                      url: enrollConfig.data.agent_public_url,
                    })}
                  </li>
                ))}
              </ul>
              <p className="mt-2">
                {isInstanceAdmin
                  ? <Link to="/settings" search={{ tab: 'server', panel: 'network', returnTo: 'enrollment' }} className="font-semibold underline underline-offset-2">{t('enrollLive.configIssues.openSettings')} →</Link>
                  : <span>{t('enrollLive.configIssues.contactAdmin')}</span>}
              </p>
            </div>
          )}
          <div className="flex flex-wrap items-center gap-3 border-t border-line bg-sunken/40 px-5 py-3">
            {!allReady && <p className="text-[13px] text-ink-2">{t('enrollWizard.fixBlockedHint')}</p>}
            {!roleMayIssue && <p className="text-[13px] text-ink-2">{t('enrollLive.readOnly.role')}</p>}
            <Button
              variant="primary"
              className="ml-auto"
              disabled={!allReady || !canWrite}
              data-testid="enroll-next-step"
              onClick={() => setStep(2)}
            >
              {t('enrollWizard.next')}
            </Button>
          </div>
        </Card>
      )}

      {activeStep === 2 && (
        <Card className="overflow-hidden" data-testid="enroll-step-2">
          <div className="border-b border-line px-5 py-3">
            <h2 className="text-[16px] font-semibold">{t('enrollWizard.chooseTitle')}</h2>
          </div>
          <form className="space-y-4 p-5" onSubmit={(e) => { e.preventDefault(); void issue() }}>
            <div className="space-y-1.5">
              <span className="label-mech">{t('enrollWizard.platformLabel')}</span>
              <div className="grid grid-cols-2 gap-2.5 sm:max-w-[360px]">
                <button
                  type="button"
                  data-testid="enroll-platform-android"
                  aria-pressed={platform === 'android'}
                  onClick={() => setPlatform('android')}
                  className={cx(
                    'flex items-center justify-center gap-2 rounded-ctl border px-3 py-2.5 text-[14px] font-semibold transition-colors',
                    platform === 'android' ? 'border-graphite bg-graphite text-on-graphite' : 'border-line-strong bg-surface text-ink-2 hover:text-ink',
                  )}
                >
                  <Smartphone className="size-4" />{t('enrollWizard.android')}
                </button>
                <button
                  type="button"
                  data-testid="enroll-platform-windows"
                  aria-pressed={platform === 'windows'}
                  onClick={() => setPlatform('windows')}
                  className={cx(
                    'flex items-center justify-center gap-2 rounded-ctl border px-3 py-2.5 text-[14px] font-semibold transition-colors',
                    platform === 'windows' ? 'border-graphite bg-graphite text-on-graphite' : 'border-line-strong bg-surface text-ink-2 hover:text-ink',
                  )}
                >
                  <Monitor className="size-4" />{t('enrollWizard.windows')}
                </button>
              </div>
            </div>

            <label className="flex max-w-[420px] flex-col gap-1.5">
              <span className="label-mech">{t('enrollWizard.groupLabel')}</span>
              <select
                data-testid="enroll-group-select"
                value={groupId}
                disabled={groups.k !== 'ready' || issuing}
                onChange={(e) => setGroupId(e.target.value)}
                className={inputCls}
              >
                {groups.k === 'ready' && groups.data.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
              </select>
            </label>

            {platform === 'android' && (
              <div className="grid gap-3 sm:grid-cols-2">
                <label className="flex flex-col gap-1.5">
                  <span className="label-mech">{t('enrollWizard.wifiOptional')}</span>
                  <input className={inputCls} value={wifi.ssid} maxLength={32} disabled={issuing}
                    onChange={(e) => setWifi({ ...wifi, ssid: e.target.value })} />
                </label>
                <label className="flex flex-col gap-1.5">
                  <span className="label-mech">{t('enrollWizard.wifiPassword')}</span>
                  <input className={inputCls} type="password" autoComplete="new-password" value={wifi.password}
                    disabled={issuing || !wifi.ssid || wifi.security === 'NONE'}
                    onChange={(e) => setWifi({ ...wifi, password: e.target.value })} />
                </label>
              </div>
            )}

            <details className="rounded-ctl border border-line px-3.5 py-2.5">
              <summary className="cursor-pointer text-[13px] font-semibold text-ink-2 hover:text-ink">{t('enrollWizard.advanced')}</summary>
              <div className="mt-3 grid gap-3 sm:grid-cols-2">
                <label className="flex flex-col gap-1.5">
                  <span className="label-mech">{t('enrollLive.ttl')}</span>
                  <select value={ttlSeconds} disabled={issuing} onChange={(e) => setTtlSeconds(Number(e.target.value))} className={inputCls}>
                    {TTL_OPTIONS.map((o) => <option key={o.seconds} value={o.seconds}>{t('enrollLive.' + o.key)}</option>)}
                  </select>
                </label>
                {platform === 'android' && (
                  <>
                    <label className="flex flex-col gap-1.5">
                      <span className="label-mech">{t('enrollLive.maxUses')}</span>
                      <select value={maxUses} disabled={issuing} onChange={(e) => setMaxUses(Number(e.target.value))} className={inputCls}>
                        {USE_OPTIONS.map((n) => <option key={n} value={n}>{n}</option>)}
                      </select>
                    </label>
                    <label className="flex flex-col gap-1.5">
                      <span className="label-mech">{t('enrollLive.wifi.security')}</span>
                      <select value={wifi.security} disabled={issuing || !wifi.ssid}
                        onChange={(e) => setWifi({ ...wifi, security: e.target.value as WifiSecurity })} className={inputCls}>
                        <option value="WPA">WPA/WPA2</option>
                        <option value="WEP">WEP</option>
                        <option value="NONE">{t('enrollLive.wifi.open')}</option>
                      </select>
                    </label>
                    <label className="flex items-center gap-2 self-end pb-2 text-[13px] text-ink-2">
                      <input type="checkbox" checked={wifi.hidden} disabled={issuing || !wifi.ssid}
                        onChange={(e) => setWifi({ ...wifi, hidden: e.target.checked })} />
                      {t('enrollLive.wifi.hidden')}
                    </label>
                  </>
                )}
              </div>
            </details>

            {issueError && (
              <p role="alert" className="rounded-ctl border border-danger/30 bg-danger-soft px-3 py-2 text-[13px] text-danger">
                {t('enrollLive.issueError', { message: issueError })}
              </p>
            )}

            <div className="flex flex-wrap gap-2 pt-1">
              <Button type="button" disabled={issuing} onClick={() => setStep(1)}>{t('enrollWizard.back')}</Button>
              <Button type="submit" variant="primary" disabled={!groupId || issuing} data-testid="enroll-show-instructions">
                {issuing && <Loader2 className="size-4 animate-spin" />}
                {t('enrollWizard.showInstructions')}
              </Button>
            </div>
          </form>
        </Card>
      )}

      {activeStep === 3 && issued && (
        <div className="space-y-4" data-testid="enroll-step-3">
          {canPrint && createPortal(
            <section id="enrollment-print-sheet" className="hidden print:block">
              <style>{`@media print { #root { display: none !important; } }`}</style>
              <h1>{t('enrollLive.printBatch')}</h1>
              <p>{groupName(issued.group_id)} · {t('enrollLive.maxUses')}: {issued.max_uses ?? '—'}</p>
              <QrCode value={qrValue} size={360} />
              <ol>
                <li>{t('enrollWizard.androidSteps.1')}</li>
                <li>{t('enrollWizard.androidSteps.2')}</li>
                <li>{t('enrollWizard.androidSteps.3')}</li>
                <li>{t('enrollWizard.androidSteps.4')}</li>
              </ol>
              <p>{t('enrollLive.printWarning')}</p>
            </section>,
            document.body,
          )}

          <Card className="overflow-hidden">
            <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
              <h2 className="text-[16px] font-semibold">
                {platform === 'windows' ? t('enrollWizard.connectWindowsTitle') : t('enrollWizard.connectAndroidTitle')}
              </h2>
              <Badge tone={issued.status === 'active' ? 'ok' : 'danger'} className="ml-auto">
                {t('enroll.status.' + issued.status, { defaultValue: issued.status })}
              </Badge>
            </div>

            <div className="space-y-4 p-5">
              {platform === 'android' ? (
                <>
                  {!blankQrReady && (
                    <div role="status" data-testid="qr-not-ready-warning" className="rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[12px] text-safety-ink">
                      <p className="flex items-start gap-1.5 font-semibold">
                        <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
                        <span>{t('enrollLive.qrBlockedHint')}</span>
                      </p>
                    </div>
                  )}
                  <div className="flex flex-wrap items-start gap-5">
                    <div className="shrink-0 rounded-[6px] border border-line bg-white p-1.5" data-testid="enrollment-qr-preview">
                      {blankQrReady ? (
                        <div className={issued.status === 'active' ? '' : 'opacity-30 grayscale'}>
                          <QrCode value={qrValue} size={208} />
                        </div>
                      ) : (
                        <div data-testid="enrollment-qr-blocked" className="flex size-[208px] flex-col items-center justify-center gap-2 rounded-[4px] border border-dashed border-safety/60 bg-safety-soft/40 p-4 text-center text-[12px] text-safety-ink">
                          <AlertTriangle className="size-6" />
                          <span className="font-semibold">{t('enrollLive.qrBlockedBadge')}</span>
                        </div>
                      )}
                    </div>
                    <ol className="min-w-[220px] flex-1 list-decimal space-y-2 pl-5 text-[14px] text-ink-2">
                      <li>{t('enrollWizard.androidSteps.1')}</li>
                      <li>{t('enrollWizard.androidSteps.2')}</li>
                      <li>{t('enrollWizard.androidSteps.3')}</li>
                      <li>{t('enrollWizard.androidSteps.4')}</li>
                    </ol>
                  </div>
                </>
              ) : (
                <div className="space-y-3">
                  {!windowsReadiness.ready && (
                    <p role="status" className="rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[12px] text-safety-ink">
                      {t('enrollLive.windows.readinessBlockedHint')}
                    </p>
                  )}
                  {windowsCommands?.ok ? (
                    <>
                      <ol className="list-decimal space-y-1.5 pl-5 text-[14px] text-ink-2">
                        <li>{t('enrollLive.windows.step1Title')}</li>
                        <li>{t('enrollLive.windows.step2Title')}</li>
                      </ol>
                      <pre className="overflow-x-auto rounded-ctl border border-line bg-sunken p-3 font-mono text-[12px] text-ink">
                        {windowsCommands.commands.combinedCommand}
                      </pre>
                      <div className="flex flex-wrap gap-2">
                        <Button variant="primary" disabled={issued.status !== 'active'} onClick={() => copy(windowsCommands.commands.combinedCommand)}>
                          <Copy className="size-4" />{t('enrollLive.windows.copyCommands')}
                        </Button>
                        <Button disabled={issued.status !== 'active'} onClick={() => {
                          const { filename, content } = windowsCommands.script
                          const blob = new Blob([content], { type: 'text/plain;charset=utf-8' })
                          const url = URL.createObjectURL(blob)
                          const a = document.createElement('a')
                          a.href = url
                          a.download = filename
                          document.body.appendChild(a)
                          a.click()
                          a.remove()
                          URL.revokeObjectURL(url)
                        }}>
                          <Download className="size-4" />{t('enrollLive.windows.downloadPs1')}
                        </Button>
                      </div>
                    </>
                  ) : (
                    <p role="alert" className="text-[13px] text-danger">{windowsCommands?.error}</p>
                  )}
                </div>
              )}

              <div className="rounded-ctl border border-line bg-sunken/50 px-4 py-3 text-[13px]" aria-live="polite" data-testid="enroll-waiting-box">
                <p className="flex items-center gap-2 font-semibold text-ink">
                  <Loader2 className="size-4 animate-spin text-info" />{t('enrollWizard.waitingTitle')}
                </p>
                <p className="mt-0.5 text-ink-3">{t('enrollWizard.waitingHint')}</p>
              </div>

              <div className="flex flex-wrap gap-2">
                <Button variant="primary" disabled={checkingStatus} onClick={() => void checkEnrolled()} data-testid="enroll-check-status">
                  <RefreshCw className={cx('size-4', checkingStatus && 'animate-spin')} />
                  {checkingStatus ? t('enrollWizard.checkingStatus') : t('enrollWizard.checkStatus')}
                </Button>
                {platform === 'android' && canPrint && (
                  <Button onClick={() => void (async () => {
                    if (!(await askConfirm(t('enrollLive.printWarning')))) return
                    window.print()
                  })()}>
                    <Printer className="size-4" />{t('enrollWizard.printQr')}
                  </Button>
                )}
                <Button onClick={() => { setIssued(null); setEnrolledDevice(null); setStep(2) }}>{t('enrollWizard.addAnother')}</Button>
              </div>

              <details className="rounded-ctl border border-line px-4 py-3" data-testid="enroll-step3-advanced">
                <summary className="cursor-pointer text-[13px] font-semibold text-ink-2 hover:text-ink">{t('enrollWizard.advancedTools')}</summary>
                <div className="mt-3 space-y-3">
                  <dl className="grid gap-2 text-[12px] sm:grid-cols-2">
                    <div><dt className="label-mech">{t('enrollLive.tokenLabel')}</dt><dd className="break-all font-mono">{issued.token}</dd></div>
                    <div><dt className="label-mech">{t('enrollLive.group')}</dt><dd>{groupName(issued.group_id)}</dd></div>
                    <div><dt className="label-mech">{t('enrollLive.server')}</dt><dd className="break-all font-mono">{issued.server_address}</dd></div>
                    <div><dt className="label-mech">{t('enrollLive.col.expires')}</dt><dd className="font-mono">{issued.expires_at ? fmtDateTime(Date.parse(issued.expires_at)) : t('enrollLive.noExpiry')}</dd></div>
                  </dl>
                  <div className="flex flex-wrap gap-2">
                    {platform === 'android' && (
                      <Button size="sm" disabled={!blankQrReady} onClick={() => copy(qrValue)}>
                        <Copy className="size-3.5" />{t('enrollLive.copyPayload')}
                      </Button>
                    )}
                    <Button size="sm" onClick={() => copy(issued.token)}>
                      <Copy className="size-3.5" />{t('enrollLive.copyToken')}
                    </Button>
                    <Button size="sm" onClick={() => setShowBatch((v) => !v)}>{t('enrollLive.batchProgress')}</Button>
                    {issued.status !== 'revoked' && (
                      <Button size="sm" variant="danger" disabled={revoking} onClick={() => void revokeCurrent()}>
                        <Ban className="size-3.5" />{t('enrollLive.revoke')}
                      </Button>
                    )}
                  </div>
                  {platform === 'android' && (
                    <div className="space-y-2 border-t border-line pt-3">
                      <div className="flex items-center gap-2"><Terminal className="size-4 text-ink-3" /><MechLabel>{t('enrollLive.adbScript.title')}</MechLabel></div>
                      <div className="grid gap-2 sm:grid-cols-[1fr_140px]">
                        <Segmented
                          label={t('enrollLive.adbScript.platform')}
                          value={scriptPlatform}
                          onChange={setScriptPlatform}
                          options={[
                            { value: 'windows', label: t('enrollLive.adbScript.windows') },
                            { value: 'unix', label: t('enrollLive.adbScript.unix') },
                          ]}
                        />
                        <input
                          type="number"
                          min={1}
                          max={50}
                          value={Number.isNaN(scriptDeviceCount) ? '' : scriptDeviceCount}
                          onChange={(e) => setScriptDeviceCount(e.target.value === '' ? Number.NaN : Number(e.target.value))}
                          className={inputCls}
                          aria-label={t('enrollLive.adbScript.deviceCount')}
                        />
                      </div>
                      <Button
                        size="sm"
                        disabled={!validScriptDeviceCount || downloadingScript || enrollConfig.k !== 'ready' || !enrollConfig.data.ready_for_adb_script}
                        onClick={() => void downloadAdbScript()}
                      >
                        <Download className="size-3.5" />{t('enrollLive.adbScript.download')}
                      </Button>
                      {scriptError && <p role="alert" className="text-[12px] text-danger">{scriptError}</p>}
                      {downloadedScript && <p className="font-mono text-[11px] text-ink-2">{downloadedScript.filename}</p>}
                    </div>
                  )}
                  {platform === 'android' && (
                    <details className="border-t border-line pt-2">
                      <summary className="cursor-pointer text-[12px] font-semibold text-ink-2">{t('enrollLive.payloadLabel')}</summary>
                      <pre className="mt-2 max-h-48 overflow-auto rounded-ctl border border-line bg-sunken p-3 font-mono text-[11px]">{prettyPayload}</pre>
                    </details>
                  )}
                </div>
              </details>
            </div>
          </Card>

          {showBatch && <BatchProgress base={base} id={issued.id} close={() => setShowBatch(false)} />}
        </div>
      )}

      {activeStep === 4 && enrolledDevice && (
        <Card className="overflow-hidden" data-testid="enroll-step-4">
          <div className="flex items-center gap-2 border-b border-line px-5 py-3">
            <CheckCircle2 className="size-5 text-ok" />
            <h2 className="text-[16px] font-semibold">{t('enrollWizard.doneTitle')}</h2>
          </div>
          <div className="space-y-4 p-5">
            <div className="rounded-ctl border border-ok/30 bg-ok-soft px-4 py-3 text-[14px]">
              <p className="font-medium text-ink">
                {t('enrollWizard.doneBody', {
                  serial: enrolledDevice.serial_number || shortId(enrolledDevice.id),
                  group: groupName(issued?.group_id || groupId),
                })}
              </p>
              {license && (license.seats ?? 0) > 0 && (
                <p className="mt-1 text-[13px] text-ink-2">
                  {t('enrollWizard.doneSeats', { used: license.devices_used ?? 0, total: license.seats ?? 0 })}
                </p>
              )}
            </div>
            <div className="flex flex-wrap gap-2">
              <Link to="/devices/$deviceId" params={{ deviceId: enrolledDevice.id }}>
                <Button variant="primary" data-testid="enroll-view-device">{t('enrollWizard.viewDevice')}</Button>
              </Link>
              <Link to="/groups/$groupId" params={{ groupId: issued?.group_id || groupId }}>
                <Button>{t('enrollWizard.configureGroup')}</Button>
              </Link>
              <Button onClick={() => { setIssued(null); setEnrolledDevice(null); setStep(2) }}>{t('enrollWizard.addMore')}</Button>
            </div>
          </div>
        </Card>
      )}

      {activeStep === 1 && (
        <details
          open={advancedOpen}
          onToggle={(e) => setAdvancedOpen((e.currentTarget as HTMLDetailsElement).open)}
          className="rounded-card border border-line bg-surface"
          data-testid="enroll-advanced-from-start"
        >
          <summary className="cursor-pointer px-5 py-3 text-[13px] font-semibold text-ink-2 hover:text-ink">
            {t('enrollWizard.advancedFromStart')}
          </summary>
          {advancedOpen && <div className="border-t border-line pt-4"><LiveEnrollmentPanel base={base} /></div>}
        </details>
      )}
    </div>
  )
}
