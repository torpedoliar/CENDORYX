import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { createPortal } from 'react-dom'
import {
  AlertTriangle, Ban, Check, CheckCircle2, Copy, Download, Loader2, Monitor, Printer, RefreshCw, Smartphone, Terminal, ClipboardCheck, QrCodeIcon,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, Segmented, cx, IconTile } from '../../components/ui'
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
import { evaluateWindowsReadiness } from '../../lib/windowsEnrollment'
import { AGENT_ISSUE_CODES, AGENT_NETWORK_CODES, SERVER_ISSUE_CODES } from '../../lib/enrollmentIssues'
import { fmtDateTime } from '../../lib/format'
import { formatUserError } from '../../lib/errors'
import { licenseBlocksEnrollment, licenseWriteState, seatsFull } from '../../lib/licenseReadiness'
import { ENROLLMENT_ISSUE_ROLES, ORG_MANAGE_ROLES } from '../../lib/roles'
import { useSession } from '../../app/AuthSession'
import { useToast } from '../../app/toast'
import { BatchProgress } from './BatchProgress'
import { LiveEnrollmentPanel } from './LiveEnrollmentPanel'
import { AdbScriptInstructions } from './AdbScriptInstructions'
import { WindowsIssuedCommands, WindowsMsiWarning } from './WindowsCommands'
import { useRevokeZone } from './useRevokeZone'
import { EditionNotice, useLocked } from '../../components/EditionNotice'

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
const inputCls = 'h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink disabled:opacity-60'

function statusBadge(status: CheckStatus, label: string) {
  const tone = status === 'ready' ? 'ok' : status === 'warn' ? 'warn' : 'danger'
  return <Badge tone={tone}>{label}</Badge>
}

export function EnrollmentWizard({ base }: { base: string }) {
  const windowsLocked = useLocked('windows_agent')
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
  const [enrolledCount, setEnrolledCount] = useState(0)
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

  // Someone who may not issue still needs the read-only notice and token list under "advanced".
  const readOnly = (license != null || licenseUnread) && !canWrite
  useEffect(() => { if (readOnly) setAdvancedOpen(true) }, [readOnly])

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
    if (seatsFull(license)) {
      return { status: 'missing', detail: t('enrollWizard.checks.seats.missingFull', { used, total }), fixKey: 'fixManage' }
    }
    if (total > 0) {
      return { status: 'ready', detail: t('enrollWizard.checks.seats.ok', { free: total - used, total }), fixKey: 'fixManage' }
    }
    return { status: 'ready', detail: t('enrollWizard.checks.seats.okNoLimit'), fixKey: 'fixManage' }
  }, [license, licenseUnread, t])

  const serverCheck: { status: CheckStatus; detail: string } = useMemo(() => {
    if (enrollConfig.k === 'loading') return { status: 'missing', detail: '…' }
    if (enrollConfig.k === 'error') return { status: 'missing', detail: enrollConfig.message }
    const cfg = enrollConfig.data
    const describe = (code: string) => t('enrollLive.configIssues.codes.' + code, {
      defaultValue: `${t('enrollLive.configIssues.unknown')} (${code})`,
      url: cfg.agent_public_url,
    })
    const unknown = cfg.issues.filter((i) => !SERVER_ISSUE_CODES.has(i.code) && !AGENT_ISSUE_CODES.has(i.code)).map((i) => describe(i.code))
    const serverIssues = cfg.issues.filter((i) => SERVER_ISSUE_CODES.has(i.code))
    if (serverIssues.length > 0) return { status: 'missing', detail: [...serverIssues.map((i) => describe(i.code)), ...unknown].join(' ') }
    if (!cfg.agent_public_url) return { status: 'missing', detail: t('enrollWizard.checks.server.missingUrl') }
    if (!cfg.has_spki_pins) return { status: 'missing', detail: t('enrollWizard.checks.server.missingPins') }
    const ok = t('enrollWizard.checks.server.ok', { url: cfg.agent_public_url })
    // An unrecognised code is shown, not enforced: the server still gates issue, QR and script.
    return unknown.length > 0 ? { status: 'warn', detail: [ok, ...unknown].join(' ') } : { status: 'ready', detail: ok }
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

  // The Android agent APK is irrelevant to a Windows PC, so it must not lock that path.
  const allReady = groupCheck.status === 'ready'
    && seatCheck.status === 'ready'
    && serverCheck.status !== 'missing'
    && (platform === 'windows' || agentCheck.status !== 'missing')

  // A slow answer about a token the operator has moved on from must not finish the wizard.
  const currentTokenId = useRef<string | undefined>(undefined)
  currentTokenId.current = issued?.id
  // The QR token is one of the batch; a USB script enrolls with its own tokenIds. A
  // device enrolled through the script still belongs to this wizard step.
  const watchedTokenIds = useMemo(() => {
    const ids = new Set<string>()
    if (issued?.id) ids.add(issued.id)
    for (const id of downloadedScript?.tokenIds ?? []) ids.add(id)
    return [...ids]
  }, [issued?.id, downloadedScript])
  const watchedTokenKey = watchedTokenIds.join(',')

  // Poll the real server for a device enrolled with the QR token or any script token.
  const checkEnrolled = useCallback(async (signal?: AbortSignal) => {
    const ids = watchedTokenKey ? watchedTokenKey.split(',') : []
    if (ids.length === 0 || enrolledDevice) return
    setCheckingStatus(true)
    try {
      const results = await Promise.allSettled(
        ids.map((id) => fetchEnrollmentBatchProgress(base, id, '', signal)),
      )
      if (signal?.aborted || currentTokenId.current !== issued?.id) return
      const seen = new Map<string, { id: string; serial_number?: string; last_seen_at?: string }>()
      for (const r of results) {
        if (r.status !== 'fulfilled') continue
        for (const dev of r.value.devices ?? []) seen.set(dev.id, dev)
      }
      const devices = [...seen.values()]
      if (devices.length > 0) {
        setEnrolledCount(devices.length)
        setEnrolledDevice(devices[0])
        setStep(4)
        // Refresh license counts so Step 4 shows real remaining quota. Not tied to the poll's
        // signal: leaving step 3 aborts that one.
        fetchLicense(base, { credentials })
          .then(setLicense)
          .catch(() => { setLicense(null); setLicenseUnread(true) })
      }
    } catch {
      /* transient poll errors simply retry on next tick or manual click */
    } finally {
      if (!signal?.aborted) setCheckingStatus(false)
    }
  }, [base, credentials, enrolledDevice, issued?.id, watchedTokenKey])

  useEffect(() => {
    if (step !== 3 || watchedTokenKey === '' || enrolledDevice) return
    const c = new AbortController()
    const id = setInterval(() => { void checkEnrolled(c.signal) }, POLL_MS)
    return () => { clearInterval(id); c.abort() }
  }, [step, watchedTokenKey, enrolledDevice, checkEnrolled])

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
      // The previous batch's script tokens are spent or abandoned: stop watching them.
      setDownloadedScript(null)
      setEnrolledDevice(null)
      setEnrolledCount(0)
      setShowBatch(false)
      setStep(3)
      toast({ tone: 'ok', title: t('enrollLive.issued') })
    } catch (e) {
      setIssueError(formatUserError(e, t))
    } finally {
      setIssuing(false)
    }
  }

  const revoke = async (id: string) => {
    setRevoking(true)
    try {
      const updated = await revokeEnrollmentToken(base, id, { credentials })
      setIssued((prev) => prev && prev.id === updated.id ? { ...prev, ...updated } : prev)
      toast({ tone: 'ok', title: t('enrollLive.revoked') })
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t) })
    } finally {
      setRevoking(false)
    }
  }
  const revokeZone = useRevokeZone(revoke)
  const disarmRevoke = revokeZone.disarm
  // Leaving the token's screen must not let a countdown run where Undo is out of sight.
  useEffect(() => disarmRevoke(), [step, issued?.id, disarmRevoke])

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

  const printQr = async () => {
    if (!issued) return
    // Re-check at click time: the token may have expired, or the server settings changed, since render.
    const fresh = await fetchEnrollmentConfig(base, { credentials }).catch((e: unknown) => {
      toast({ tone: 'info', title: formatUserError(e, t) })
      return null
    })
    if (!fresh) return
    setEnrollConfig({ k: 'ready', data: fresh })
    const expired = issued.expires_at != null && Date.parse(issued.expires_at) <= Date.now()
    if (expired || fresh.ready_for_blank_qr !== true || !canProvisionBlankDevice(issued)) {
      toast({ tone: 'info', title: t(expired ? 'enrollLive.notActive' : 'enrollLive.qrBlockedHint') })
      return
    }
    if (!(await askConfirm(t('enrollLive.printWarning'), { title: t('enrollWizard.printQr'), confirmLabel: t('enrollWizard.printQr') }))) return
    window.print()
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
          <div className="card-head">
            <IconTile size="sm"><ClipboardCheck className="size-4" /></IconTile>
            <div>
              <h2 className="text-[16px] font-semibold">{t('enrollWizard.checkTitle')}</h2>
              <p className="text-[13px] text-ink-3">{t('enrollWizard.checkHint')}</p>
            </div>
            <Button size="sm" className="ml-auto" disabled={rechecking} onClick={() => void loadAll()}>
              <RefreshCw className={cx('size-3.5', rechecking && 'animate-spin')} />{t('enrollWizard.recheck')}
            </Button>
          </div>
          <div className="space-y-1.5 border-b border-line px-5 py-3">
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
                disabled={windowsLocked}
                aria-pressed={platform === 'windows'}
                onClick={() => setPlatform('windows')}
                className={cx(
                  'flex items-center justify-center gap-2 rounded-ctl border px-3 py-2.5 text-[14px] font-semibold transition-colors disabled:cursor-not-allowed disabled:opacity-60',
                  platform === 'windows' ? 'border-graphite bg-graphite text-on-graphite' : 'border-line-strong bg-surface text-ink-2 hover:text-ink',
                )}
              >
                <Monitor className="size-4" />{t('enrollWizard.windows')}
              </button>
            </div>
            <EditionNotice feature="windows_agent" className="sm:max-w-[360px]" />
          </div>
          <ul className="divide-y divide-line">
            {checkRows.filter((row) => platform !== 'windows' || row.id !== 'agent').map((row) => (
              <li key={row.id} data-testid={`check-${row.id}`} className="flex flex-wrap items-center gap-3 px-5 py-3.5 sm:flex-nowrap">
                <div className="w-[82px] shrink-0">
                  {statusBadge(row.status, t('enrollWizard.status.' + row.status))}
                </div>
                <div className="min-w-0 flex-1">
                  <p className="text-[14px] font-semibold text-ink">{row.title}</p>
                  <p className="break-words text-[13px] whitespace-pre-line text-ink-2">{row.detail}</p>
                </div>
                {row.status !== 'ready' && <div className="shrink-0">{row.fix}</div>}
              </li>
            ))}
          </ul>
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
          <div className="card-head">
            <IconTile size="sm"><Smartphone className="size-4" /></IconTile>
            <h2 className="text-[16px] font-semibold">{t('enrollWizard.chooseTitle')}</h2>
          </div>
          <form className="space-y-4 p-5" onSubmit={(e) => { e.preventDefault(); void issue() }}>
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
            <div className="card-head">
              <IconTile size="sm"><QrCodeIcon className="size-4" /></IconTile>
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
                  <WindowsMsiWarning />
                  <WindowsIssuedCommands issued={issued} />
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
                  <Button onClick={() => void printQr()} data-testid="enroll-print-qr">
                    <Printer className="size-4" />{t('enrollWizard.printQr')}
                  </Button>
                )}
                <Button onClick={() => { setIssued(null); setEnrolledDevice(null); setStep(seatsFull(license) ? 1 : 2) }}>{t('enrollWizard.addAnother')}</Button>
              </div>

              <details className="rounded-ctl border border-line px-4 py-3" data-testid="enroll-step3-advanced">
                <summary className="cursor-pointer text-[13px] font-semibold text-ink-2 hover:text-ink">{t('enrollWizard.advancedTools')}</summary>
                <div className="mt-3 space-y-3">
                  <dl className="grid gap-2 text-[12px] sm:grid-cols-2">
                    <div><dt className="label-mech">{t('enrollLive.tokenLabel')}</dt><dd className="break-all font-mono">{issued.token}</dd></div>
                    <div><dt className="label-mech">{t('enrollLive.group')}</dt><dd>{groupName(issued.group_id)}</dd></div>
                    <div><dt className="label-mech">{t('enrollLive.server')}</dt><dd className="break-all font-mono">{issued.server_address}</dd></div>
                    <div><dt className="label-mech">{t('enrollLive.col.expires')}</dt><dd className="tnum">{issued.expires_at ? fmtDateTime(Date.parse(issued.expires_at)) : t('enrollLive.noExpiry')}</dd></div>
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
                      <Button size="sm" variant="danger" disabled={revoking || revokeZone.armedId != null} onClick={() => revokeZone.arm(issued.id)} data-testid="enroll-revoke-token">
                        <Ban className="size-3.5" />{t('enrollLive.revoke')}
                      </Button>
                    )}
                  </div>
                  {revokeZone.zone}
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
                      {downloadedScript && (
                        <AdbScriptInstructions key={downloadedScript.tokenIds.join(',')} base={base} credentials={credentials} script={downloadedScript} />
                      )}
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
          <div className="card-head">
            <IconTile size="sm" tone="ok"><CheckCircle2 className="size-4" /></IconTile>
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
              {enrolledCount > 1 && (
                <p className="mt-1 text-[13px] text-ink-2" data-testid="enroll-done-count">
                  {t('enrollWizard.doneCount', { count: enrolledCount })}
                </p>
              )}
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
              <Button onClick={() => { setIssued(null); setEnrolledDevice(null); setStep(seatsFull(license) ? 1 : 2) }}>{t('enrollWizard.addMore')}</Button>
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
