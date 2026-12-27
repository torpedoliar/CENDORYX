import type { TFunction } from 'i18next'
import { ApiError, type ApiKioskPreflight } from './api'

const KNOWN_ERROR_CODES = new Set([
  'invalid_request',
  'unauthenticated',
  'unauthorized',
  'forbidden',
  'not_found',
  'conflict',
  'rate_limited',
  'too_many_requests',
  'setup_required',
  'setup_complete',
  'updater_unconfigured',
  'license_server_unavailable',
  'license_server_unreachable',
  'license_unavailable',
  'license_error',
  'code_used',
  'code_expired',
  'code_revoked',
  'registration_code_not_found',
  'activation_code_not_found',
  'installation_not_registered',
  'customer_mismatch',
  'key_mismatch',
  'rekey_required',
  'customer_inactive',
  'offline_confirmation_required',
  'stale_license_set',
  'set_conflict',
  'downgrade_v2_rejected',
  'future_license_set',
  'update_rejected',
  'rollback_rejected',
  'delivery_failed',
  'totp_required',
  'unavailable',
  'error',
  'in_use',
  'last_owner',
  'invalid_release',
  'not_configured',
  'not_implemented',
  'not_ready',
  'backup_failed',
  'provisioning_not_configured',
  'kiosk_preflight_failed',
  'cross_site_move_unsupported',
])

const REASON_PATTERNS: ReadonlyArray<readonly [RegExp, string]> = [
  [/edition does not include/i, 'editionLocked'],
  [/lisensi sudah berakhir/i, 'licenseEndedFeature'],
  [/lisensi sudah dibatalkan/i, 'licenseCancelledFeature'],
  [/lisensi tidak sah/i, 'licenseNotValidFeature'],
  [/belum ada lisensi aktif/i, 'licenseMissingFeature'],
  [/status lisensi belum bisa dibaca/i, 'planUnreadable'],
  [/only available for Android devices/i, 'androidOnly'],
  [/name already exists/i, 'duplicateName'],
  [/package and version code already exists/i, 'duplicateApkVersion'],
  [/employee id already exists/i, 'duplicateEmployeeId'],
  [/admin with this email already exists/i, 'duplicateEmail'],
  [/not a valid domain name/i, 'domainNameInvalid'],
  [/setup code is not valid/i, 'setupCodeInvalid'],
  [/not signed with APK Signature/i, 'apkNotSigned'],
  [/not a readable APK/i, 'apkNotReadable'],
  [/not the Cendoryx agent/i, 'apkWrongPackage'],
  [/last active owner|last owner/i, 'lastOwner'],
  [/still in use|in use|devices still|operators still/i, 'inUse'],
  [/invalid credentials/i, 'invalidCreds'],
  [/license expired/i, 'licenseExpiredReadOnly'],
  [/device count exceeds licensed seats/i, 'licenseOverCapacityReadOnly'],
  [/license revoked/i, 'licenseRevokedReadOnly'],
  [/license record invalid|license is invalid/i, 'licenseInvalidReadOnly'],
  [/v1 licenses are no longer accepted/i, 'licenseV1NotAccepted'],
  [/password did not match/i, 'passwordMismatch'],
  [/code does not match/i, 'totpMismatch'],
  [/two-factor is already enabled/i, 'twoFactorAlreadyEnabled'],
  [/two-factor is already disabled/i, 'twoFactorAlreadyDisabled'],
  [/must be a UUID/i, 'invalidUUID'],
  [/page_token is not valid/i, 'invalidPageToken'],
  [/loopback|localhost|unspecified/i, 'localhostAgentHost'],
  [/SMTP server.*not set/i, 'smtpNotConfigured'],
  [/Telegram bot token is not set/i, 'telegramNotConfigured'],
  [/no master key/i, 'masterKeyMissing'],
  [/not approved for kiosk/i, 'kioskPrereqNotApproved'],
  [/no launcher activity/i, 'kioskPrereqNoLauncher'],
  [/cannot be in apps\.blocked|protected/i, 'kioskPrereqBlocked'],
  [/kiosk preflight failed/i, 'kioskPreflightFailed'],
  [/already claimed|already sent|cannot be cancelled/i, 'commandAlreadyClaimed'],
  [/key_id is not trusted/i, 'licenseUnknownKey'],
  [/signature does not verify|signature is invalid/i, 'licenseBadSignature'],
  [/instance_id does not match/i, 'licenseInstanceMismatch'],
  [/instance_key_fingerprint does not match/i, 'licenseFingerprintMismatch'],
  [/newly issued license is required after revocation/i, 'licenseFloorAfterRevocation'],
  [/older license cannot replace/i, 'licenseFloorOlder'],
  [/newly issued offline license is required/i, 'licenseOfflineNewRequired'],
  [/did not return a license/i, 'licensePending'],
]

const PREFLIGHT_BLOCKED_CODES = new Set([
  'no_capable_target_devices',
  'agent_upgrade_required',
  'kiosk_items_allowlist_mismatch',
  'release_not_approved',
  'release_not_launchable',
  'unmet_requirements',
])

const PREFLIGHT_REASON_CODES = new Set([
  'agent_unsupported',
  'no_inventory',
  'stale_inventory',
  'missing_category',
  'missing_package',
  'not_launchable',
  'blocked_by_apps_rule',
  'release_not_approved',
  'release_not_launchable',
  'incompatible_sdk',
  'unknown_device_sdk',
  'incompatible_abi',
  'insufficient_storage',
  'incompatible_version_downgrade',
  'unmet_requirements',
])

function clientErrorId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.getRandomValues === 'function') {
    const buf = new Uint8Array(4)
    crypto.getRandomValues(buf)
    return 'client-' + [...buf].map((b) => b.toString(16).padStart(2, '0')).join('')
  }
  return 'client-' + Math.random().toString(36).slice(2, 10)
}

function matchReasonKey(reason: string): string | null {
  for (const [pattern, key] of REASON_PATTERNS) {
    if (pattern.test(reason)) return key
  }
  return null
}

function httpBucketKey(status: number): string | null {
  if (status === 400 || status === 401 || status === 403 || status === 404 || status === 409 || status === 413 || status === 422 || status === 429) {
    return String(status)
  }
  if (status >= 500 && status <= 599) return '5xx'
  return null
}

/**
 * Client-side validation error carrying an i18n key rather than raw prose.
 */
export class LocalValidationError extends Error {
  readonly key: string
  constructor(key: string) {
    super(key)
    this.name = 'LocalValidationError'
    this.key = key
  }
}

// Messages whose own text already says what to do; a generic step would repeat or contradict it.
const SAYS_WHAT_TO_DO = new Set([
  'errors.network.offline',
  'errors.network.timeout',
  ...[
    'invalid_request', 'unauthenticated', 'unauthorized', 'conflict', 'rate_limited', 'too_many_requests',
    'license_server_unreachable', 'code_used', 'code_expired', 'code_revoked', 'registration_code_not_found',
    'activation_code_not_found', 'installation_not_registered', 'customer_mismatch', 'key_mismatch',
    'rekey_required', 'customer_inactive', 'offline_confirmation_required', 'delivery_failed', 'totp_required',
    'unavailable', 'last_owner', 'backup_failed', 'cross_site_move_unsupported',
  ].map((c) => `errors.codes.${c}`),
  ...[
    'domainNameInvalid', 'lastOwner', 'invalidPageToken', 'licenseInvalidReadOnly', 'licenseV1NotAccepted',
    'licenseOverCapacityReadOnly', 'licenseUnknownKey', 'licenseFloorAfterRevocation', 'licenseOfflineNewRequired',
    'licensePending', 'editionLocked', 'planUnreadable', 'licenseEndedFeature', 'licenseCancelledFeature', 'licenseNotValidFeature', 'licenseMissingFeature', 'duplicateName', 'duplicateApkVersion', 'duplicateEmployeeId', 'duplicateEmail', 'setupCodeInvalid', 'androidOnly',
  ].map((r) => `errors.reasons.${r}`),
  'errors.http.400',
  'errors.http.401',
  'errors.http.409',
  'errors.http.429',
])

function actionKey(err: unknown, reasonKey: string | null): string {
  if (reasonKey?.startsWith('license')) return 'errors.actions.checkLicense'
  if (reasonKey === 'invalidCreds') return 'errors.actions.checkInput'
  if (err instanceof ApiError) {
    if (err.status === 401) return 'errors.actions.signInAgain'
    if (err.status === 403 || err.code === 'forbidden') return 'errors.actions.askAdmin'
    if (err.status === 400 || err.status === 413 || err.status === 422) return 'errors.actions.checkInput'
    if (err.status === 404 || err.status === 409) return 'errors.actions.reloadAndRetry'
    if (err.status >= 500 || err.code === 'error') return 'errors.actions.retryOrSupport'
  }
  return 'errors.actions.retryLater'
}

/** Status, known error code and a sanitized reference id. Never server prose or exception text. */
function detailCode(err: unknown): string {
  if (err instanceof DOMException && err.name === 'AbortError') return 'network:timeout'
  if (err instanceof TypeError) return 'network:offline'
  if (err instanceof ApiError) {
    const parts: string[] = []
    if (err.status > 0) parts.push(`HTTP ${err.status}`)
    if (err.code && KNOWN_ERROR_CODES.has(err.code)) parts.push(`code=${err.code}`)
    const ref = err.requestId?.trim()
    if (ref && /^[A-Za-z0-9._:-]{1,64}$/.test(ref)) parts.push(`ref=${ref}`)
    if (parts.length > 0) return parts.join(' · ')
  }
  return `ref=${clientErrorId()}`
}

/**
 * Formats any caught error as three lines: what happened, what to do, and "Detail: <code>".
 * Never passes raw server/JS exception strings (`err.message`) to the DOM. The newlines are
 * shown by the `pre-line` rule for alerts and statuses in styles/index.css.
 */
export function formatUserError(err: unknown, t: TFunction, contextKey?: string): string {
  if (err instanceof LocalValidationError) {
    return t(err.key)
  }
  const reasonKey = err instanceof ApiError && err.reason ? matchReasonKey(err.reason) : null
  // A cause precise enough to show next to the caller's own "what failed" line.
  let cause: string | null = null
  if (err instanceof DOMException && err.name === 'AbortError') cause = 'errors.network.timeout'
  else if (err instanceof TypeError) cause = 'errors.network.offline'
  else if (reasonKey) cause = `errors.reasons.${reasonKey}`
  else if (err instanceof ApiError && err.code && err.code !== 'error' && KNOWN_ERROR_CODES.has(err.code)) cause = `errors.codes.${err.code}`
  // Without a caller message, fall back to the status or the server's catch-all code.
  if (!cause && !contextKey && err instanceof ApiError) {
    const statusKey = httpBucketKey(err.status)
    if (err.code === 'error') cause = 'errors.codes.error'
    else if (statusKey) cause = `errors.http.${statusKey}`
  }
  const keys = [contextKey, cause].filter((k): k is string => Boolean(k))
  if (keys.length === 0) keys.push('errors.fallback')
  const lines = keys.map((key) => t(key, { seconds: (err instanceof ApiError && err.retryAfterSeconds) || 60 }))
  if (!keys.some((key) => SAYS_WHAT_TO_DO.has(key))) lines.push(t(actionKey(err, reasonKey)))
  lines.push(`${t('errors.detailLabel')}: ${detailCode(err)}`)
  return lines.join('\n')
}

export type PreflightBlockedView = {
  text: string
  linkTo?: '/apps' | '/devices'
  linkLabel?: string
}

/**
 * Formats a kiosk preflight block/reason code into translated text + optional remediation link.
 */
export function formatPreflightBlocked(code: string | undefined, t: TFunction): PreflightBlockedView {
  if (!code) {
    return { text: t('kiosk.preflightBlocked.unmet_requirements') }
  }
  if (PREFLIGHT_BLOCKED_CODES.has(code)) {
    const text = t(`kiosk.preflightBlocked.${code}`)
    if (code === 'release_not_approved' || code === 'release_not_launchable') {
      return { text, linkTo: '/apps', linkLabel: t('kiosk.preflightBlocked.linkApps') }
    }
    if (code === 'no_capable_target_devices' || code === 'agent_upgrade_required') {
      return { text, linkTo: '/devices', linkLabel: t('kiosk.preflightBlocked.linkDevices') }
    }
    return { text }
  }
  if (PREFLIGHT_REASON_CODES.has(code)) {
    return { text: t(`kiosk.preflightReason.${code}`) }
  }
  return { text: t('kiosk.preflightBlocked.unmet_requirements') }
}

/**
 * One sentence for a publish refused by kiosk preflight (422), naming the phones that
 * block it. For screens without the review panel's device list.
 */
export function formatPreflightFailure(preflight: ApiKioskPreflight, t: TFunction): string {
  const blocked = formatPreflightBlocked(preflight.publish_blocked_reason, t).text
  const unmet = preflight.unmet_devices.map((d) => {
    const ver = d.agent_version ? ` v${d.agent_version}` : ''
    const reason = t(`kiosk.preflightReason.${d.reason}`, { defaultValue: formatPreflightBlocked(d.reason, t).text })
    return `${d.device_name}${ver} (${reason})`
  }).join(', ')
  return unmet ? `${blocked} ${t('kiosk.preflightPhones', { list: unmet })}` : blocked
}

/**
 * Translates an Android `policy_rule_status[].reason` string into user-facing prose.
 * Keep the raw `reason` in a `title` tooltip if technical inspection is needed.
 */
export function formatRuleApplyReason(reason: string | undefined, t: TFunction): string {
  if (!reason) return ''

  const waiting = /^waiting_prereq:\s*(.+?)\s*\(attempt\s+(\d+)\/(\d+)\)$/i.exec(reason)
  if (waiting) {
    return t('device.policyRuleReasons.waitingPrereq', {
      pkg: waiting[1],
      attempt: waiting[2],
      max: waiting[3],
    })
  }

  const revoked = /^prereq_release_revoked:\s*(.+)$/i.exec(reason)
  if (revoked) {
    return t('device.policyRuleReasons.prereqReleaseRevoked', { pkg: revoked[1].trim() })
  }

  if (reason.startsWith('prereq_install_failed:')) {
    const blocked = /^prereq_install_failed:\s*blocked package\s+(.+)$/i.exec(reason)
    if (blocked) {
      return t('device.policyRuleReasons.prereqBlockedPackage', { pkg: blocked[1].trim() })
    }
    const maxAttempts = /^prereq_install_failed:\s*max attempts exceeded for\s+(.+)$/i.exec(reason)
    if (maxAttempts) {
      return t('device.policyRuleReasons.prereqMaxAttempts', { pkg: maxAttempts[1].trim() })
    }
    if (reason.includes('INSTALL_FAILED_UPDATE_INCOMPATIBLE')) return t('device.policyRuleReasons.installUpdateIncompatible')
    if (reason.includes('INSTALL_FAILED_OLDER_SDK')) return t('device.policyRuleReasons.installOlderSdk')
    if (reason.includes('INSTALL_FAILED_NO_MATCHING_ABIS')) return t('device.policyRuleReasons.installNoMatchingAbis')
    if (reason.includes('INSTALL_FAILED_VERSION_DOWNGRADE')) return t('device.policyRuleReasons.installVersionDowngrade')
    if (reason.includes('INSTALL_FAILED_INVALID_APK')) return t('device.policyRuleReasons.installInvalidApk')
    if (reason.includes('INSTALL_FAILED_INSUFFICIENT_STORAGE')) return t('device.policyRuleReasons.installInsufficientStorage')
    if (reason.includes('INSTALL_FAILED_MISSING_SPLIT')) return t('device.policyRuleReasons.installMissingSplit')
    if (reason.includes('INSTALL_FAILED_CONFLICTING_PROVIDER')) return t('device.policyRuleReasons.installConflictingProvider')
    if (reason.includes('INSTALL_FAILED_PERMISSION_MODEL_DOWNGRADE')) return t('device.policyRuleReasons.installPermissionDowngrade')
    return t('device.policyRuleReasons.prereqInstallFailed')
  }

  if (reason === 'lock_task_unavailable') return t('device.policyRuleReasons.lockTaskUnavailable')
  if (reason === 'device policy service unavailable') return t('device.policyRuleReasons.dpmUnavailable')
  if (reason === 'device owner required') return t('device.policyRuleReasons.deviceOwnerRequired')
  if (reason === 'multi-app kiosk policy is not active') return t('device.policyRuleReasons.kioskNotActive')
  if (reason === 'kiosk_not_locked') return t('device.policyRuleReasons.kioskNotLocked')
  if (reason === 'kiosk_app_crashing') return t('device.policyRuleReasons.kioskAppCrashing')
  if (reason === 'password_not_set') return t('device.policyRuleReasons.passwordNotSet')
  if (reason === 'rejected: platform refused the status bar lock') return t('device.policyRuleReasons.statusBarRefused')
  if (reason.startsWith('refused to block ') || reason.startsWith('platform refused ')) {
    return t('device.policyRuleReasons.appsRefused')
  }
  if (reason.startsWith('rejected:')) return t('device.policyRuleReasons.rejected')

  return t('device.policyRuleReasons.generic')
}

const REMOTE_STOP_REASON_KEYS: Record<string, string> = {
  device_stop: 'device.remoteView.stopReasons.deviceStop',
  device_overlay_stop: 'device.remoteView.stopReasons.deviceStop',
  remote_control_stop: 'device.remoteView.stopReasons.deviceStop',
  viewer_closed: 'device.remoteView.stopReasons.viewerClosed',
  admin_stop: 'device.remoteView.stopReasons.adminStop',
  max_duration: 'device.remoteView.stopReasons.maxDuration',
  projection_stopped: 'device.remoteView.stopReasons.captureStopped',
  encoder_ended: 'device.remoteView.stopReasons.captureStopped',
  service_destroyed: 'device.remoteView.stopReasons.captureStopped',
  agent_closed: 'device.remoteView.stopReasons.agentClosed',
  conflict_race: 'device.remoteView.stopReasons.conflictRace',
  'server URL not configured': 'device.remoteView.stopReasons.configIncomplete',
  'TLS pins unavailable': 'device.remoteView.stopReasons.configIncomplete',
  'media projection manager missing': 'device.remoteView.stopReasons.captureDenied',
  'media projection null': 'device.remoteView.stopReasons.captureDenied',
}

/**
 * Translates a WebSocket remote-control `stop.reason` value into user-facing prose.
 */
export function formatRemoteStopReason(reason: string | undefined, t: TFunction): string {
  const r = reason?.trim()
  if (!r) return t('device.remoteView.stopReasons.generic')
  const key = REMOTE_STOP_REASON_KEYS[r]
  if (key) return t(key)
  if (r.startsWith('ws_closed:')) return t('device.remoteView.stopReasons.wsClosed')
  if (r.startsWith('remote start failed:')) return t('device.remoteView.stopReasons.startFailed')
  return t('device.remoteView.stopReasons.generic')
}

const KNOWN_ALERT_TYPE_KEYS = new Set([
  'offline',
  'low_battery',
  'storage_low',
  'outdated_agent',
  'v_devOptions',
  'v_unapprovedApp',
  'v_usbDebug',
  'operator.unknown',
  'shift.not_shared_mode',
  'device.offline',
  'device.battery_low',
  'device.storage_low',
  'device.geofence',
  'backup.failed',
  'license.server_unreachable',
  'license.package_voided',
  'license.package_expiring',
  'license.package_expired',
  'license.v2_grace_forfeited',
  'license.set_conflict',
  'device.wipe_failed',
])

const ALERT_SUMMARY_MATCHERS: Array<[RegExp, (m: RegExpExecArray, t: TFunction) => string]> = [
  // store/wipe_failed.go (certain) and store/agent.go (only the handset said so).
  [/^(.+?)\s+did not reset: its data is still on it/, (m, t) => t('alerts.summaries.wipeSurvived', { device: m[1].trim() })],
  [/^(.+?)\s+reported that the factory reset failed\. Not confirmed/, (m, t) => t('alerts.summaries.wipeUnconfirmed', { device: m[1].trim() })],
  [
    /^(.+?)\s+offline since\s+.+?\((\d+)m without a heartbeat,\s*threshold\s+(\d+)m\)$/i,
    (m, t) => t('alerts.summaries.deviceOffline', { device: m[1].trim(), silent: m[2], threshold: m[3] }),
  ],
  [
    /^(.+?)\s+battery at\s+(\d+)%\s+and not charging$/i,
    (m, t) => t('alerts.summaries.deviceBatteryLow', { device: m[1].trim(), pct: m[2] }),
  ],
  [
    /^(.+?)\s+storage low:\s+(\d+)\s+MiB free$/i,
    (m, t) => t('alerts.summaries.deviceStorageLow', { device: m[1].trim(), free: m[2] }),
  ],
  [
    /^(.+?)\s+left the site geofence\s*\((\d+)\s*m from centre\)$/i,
    (m, t) => t('alerts.summaries.deviceGeofence', { device: m[1].trim(), meters: m[2] }),
  ],
  [
    /^Shift login refused:\s*unknown or inactive operator\s+(.+)$/i,
    (m, t) => t('alerts.summaries.operatorUnknown', { operator: m[1].trim() }),
  ],
  // The server drops the employee number for roles without custody.read.
  [/^Shift login refused:\s*unknown or inactive operator$/i, (_m, t) => t('alerts.summaries.operatorUnknownHidden')],
  [
    /^Shift login refused:\s*device is not in shared-login mode$/i,
    (_m, t) => t('alerts.summaries.shiftNotSharedMode'),
  ],
  // License package alerts (licenseserver/reminders.go) keep the seat count and date.
  [
    /^Paket lisensi .+?, (\d+) seat, .+?\) dicabut pada /,
    (m, t) => t('alerts.summaries.licensePackageVoided', { seats: m[1] }),
  ],
  [
    /^Paket lisensi .+?, (\d+) seat, .+?\) akan berakhir .+?\(sisa (\d+) hari, berakhir (\d{4}-\d{2}-\d{2})/,
    (m, t) => t('alerts.summaries.licensePackageExpiring', { seats: m[1], days: m[2], date: m[3] }),
  ],
  [
    /^Paket lisensi .+?, (\d+) seat, .+?\) berakhir pada (\d{4}-\d{2}-\d{2})/,
    (m, t) => t('alerts.summaries.licensePackageExpired', { seats: m[1], date: m[2] }),
  ],
]

/**
 * Translates an API alert type into user-facing prose, falling back safely if unknown.
 */
export function formatAlertType(type: string, t: TFunction): string {
  if (KNOWN_ALERT_TYPE_KEYS.has(type)) {
    return t(`alerts.type.${type}`)
  }
  return t('alerts.type.unknown')
}

/**
 * Formats an API alert's summary using i18n patterns/types. A type this build does not know
 * shows the server's own message: hiding it leaves the admin with no idea what happened.
 */
export function formatAlertSummary(alert: { type: string; summary: string }, t: TFunction): string {
  const summary = alert.summary?.trim() ?? ''
  for (const [re, render] of ALERT_SUMMARY_MATCHERS) {
    const match = re.exec(summary)
    if (match) return render(match, t)
  }
  if (alert.type === 'license.server_unreachable') {
    return t('alerts.summaries.licenseServerUnreachable')
  }
  if (alert.type === 'backup.failed') {
    return t('alerts.summaries.backupFailed')
  }
  if (alert.type === 'license.v2_grace_forfeited') return t('alerts.summaries.licenseGraceForfeited')
  if (alert.type === 'license.set_conflict') return t('alerts.summaries.licenseSetConflict')
  if (KNOWN_ALERT_TYPE_KEYS.has(alert.type)) {
    return t(`alerts.type.${alert.type}`)
  }
  return summary || t('alerts.summaries.unknown')
}

/**
 * Translates a device command `failure_reason` without leaking raw server/agent internals.
 */
export function formatCommandFailureReason(reason: string | undefined, t: TFunction): string {
  const r = reason?.trim()
  if (!r) return ''
  // Wipe verdicts come first: the handset's own reason may contain any of the words below.
  if (r.startsWith('not confirmed: ')) return t('commands.failureReasons.wipeUnconfirmed')
  if (r.includes('the factory reset did not happen')) return t('commands.failureReasons.wipeSurvived')
  if (r.includes('INSTALL_FAILED_UPDATE_INCOMPATIBLE')) return t('device.policyRuleReasons.installUpdateIncompatible')
  if (r.includes('INSTALL_FAILED_OLDER_SDK')) return t('device.policyRuleReasons.installOlderSdk')
  if (r.includes('INSTALL_FAILED_NO_MATCHING_ABIS')) return t('device.policyRuleReasons.installNoMatchingAbis')
  if (r.includes('INSTALL_FAILED_VERSION_DOWNGRADE')) return t('device.policyRuleReasons.installVersionDowngrade')
  if (r.includes('INSTALL_FAILED_INVALID_APK')) return t('device.policyRuleReasons.installInvalidApk')
  if (r.includes('INSTALL_FAILED_INSUFFICIENT_STORAGE')) return t('device.policyRuleReasons.installInsufficientStorage')
  if (/device policy service unavailable/i.test(r)) return t('device.policyRuleReasons.dpmUnavailable')
  if (/device owner required/i.test(r)) return t('device.policyRuleReasons.deviceOwnerRequired')
  if (/timed? ?out/i.test(r)) return t('errors.network.timeout')
  if (/unsupported|not supported/i.test(r)) return t('commands.failureReasons.unsupported')
  if (/package.*not found|not installed/i.test(r)) return t('commands.failureReasons.packageNotFound')
  if (/permission|security/i.test(r)) return t('commands.failureReasons.permissionDenied')
  return t('commands.failureReasons.generic')
}

/**
 * Translates an invitation/password-reset email delivery failure without exposing raw SMTP errors.
 */
export function formatEmailError(reason: string | undefined, t: TFunction): string {
  const r = reason?.trim()
  if (!r) return ''
  if (/SMTP server.*not set|not configured/i.test(r)) return t('errors.reasons.smtpNotConfigured')
  if (/timed? ?out/i.test(r)) return t('errors.network.timeout')
  if (/auth|535|credentials/i.test(r)) return t('org.linkEmailAuthFailed')
  return t('org.linkEmailFailedGeneric')
}

/**
 * Translates server/updater failure or eligibility reasons without leaking raw server details.
 */
export function formatUpdateErrorReason(reason: string | undefined, t: TFunction): string {
  const r = reason?.trim()
  if (!r) return t('instance.updates.genericError')
  // The installer's own words follow the chain; they are shown, never matched.
  const installer = r.match(/^(.*?) \[installer: (.*)\]$/s)
  if (installer) {
    return `${formatUpdateErrorReason(installer[1], t)} ${t('instance.updates.installerCause', { cause: installer[2] })}`
  }
  // First: this chain also carries the words the rules below look for.
  if (/pre-update backup failed/i.test(r)) return t('instance.updates.reasonBackup')
  if (/health check/i.test(r)) return t('instance.updates.reasonHealthCheck')
  if (/signature|verify/i.test(r)) return t('instance.updates.reasonSignature')
  if (/checksum|sha256/i.test(r)) return t('instance.updates.reasonChecksum')
  if (/maintenance/i.test(r)) return t('instance.updates.reasonMaintenance')
  if (/license/i.test(r)) return t('instance.updates.reasonLicense')
  if (/downgrade|older/i.test(r)) return t('instance.updates.reasonDowngrade')
  if (/timed? ?out/i.test(r)) return t('errors.network.timeout')
  if (/unreachable|connection refused|dial/i.test(r)) return t('instance.updates.updaterDown')
  return t('instance.updates.genericError')
}
