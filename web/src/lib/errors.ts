import type { TFunction } from 'i18next'
import { ApiError } from './api'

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
  'license_unavailable',
  'license_error',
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
])

const REASON_PATTERNS: ReadonlyArray<readonly [RegExp, string]> = [
  [/not a valid domain name/i, 'domainNameInvalid'],
  [/setup code is not valid/i, 'setupCodeInvalid'],
  [/not signed with APK Signature/i, 'apkNotSigned'],
  [/not a readable APK/i, 'apkNotReadable'],
  [/not the Cendoryx agent/i, 'apkWrongPackage'],
  [/last active owner|last owner/i, 'lastOwner'],
  [/still in use|in use|devices still|operators still/i, 'inUse'],
  [/invalid credentials/i, 'invalidCreds'],
  [/license expired/i, 'licenseExpiredReadOnly'],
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

function withSupportSuffix(text: string, requestId: string | undefined, t: TFunction, forceInclude: boolean): string {
  if (!requestId || !forceInclude) return text
  return `${text} (${t('errors.supportRef', { id: requestId })})`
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

/**
 * Formats any caught error into a translated, user-safe message.
 * Never passes raw server/JS exception strings (`err.message`) to the DOM.
 */
export function formatUserError(err: unknown, t: TFunction, contextKey?: string): string {
  if (err instanceof LocalValidationError) {
    return t(err.key)
  }
  if (err instanceof DOMException && err.name === 'AbortError') {
    return t('errors.network.timeout')
  }
  if (err instanceof TypeError) {
    return t('errors.network.offline')
  }
  if (err instanceof ApiError) {
    const isServerError = err.status >= 500 || err.code === 'error' || err.code === 'unavailable'

    const reasonKey = err.reason ? matchReasonKey(err.reason) : null
    if (reasonKey) {
      return withSupportSuffix(t(`errors.reasons.${reasonKey}`), err.requestId, t, isServerError)
    }

    if (err.code && KNOWN_ERROR_CODES.has(err.code)) {
      const msg = t(`errors.codes.${err.code}`, { seconds: err.retryAfterSeconds ?? 60 })
      return withSupportSuffix(msg, err.requestId, t, isServerError)
    }

    const statusKey = httpBucketKey(err.status)
    if (statusKey) {
      const msg = t(`errors.http.${statusKey}`)
      return withSupportSuffix(msg, err.requestId, t, isServerError)
    }

    if (contextKey) {
      return withSupportSuffix(t(contextKey), err.requestId, t, Boolean(err.requestId))
    }

    return err.requestId
      ? t('errors.fallbackWithSupport', { id: err.requestId })
      : t('errors.fallbackNoId', { id: clientErrorId() })
  }

  if (contextKey) {
    return t(contextKey)
  }
  return t('errors.fallbackNoId', { id: clientErrorId() })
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
  if (reason === 'rejected: platform refused the status bar lock') return t('device.policyRuleReasons.statusBarRefused')
  if (reason.startsWith('refused to block ') || reason.startsWith('platform refused ')) {
    return t('device.policyRuleReasons.appsRefused')
  }
  if (reason.startsWith('rejected:')) return t('device.policyRuleReasons.rejected')

  return t('device.policyRuleReasons.generic')
}
