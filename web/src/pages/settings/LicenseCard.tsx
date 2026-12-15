import { useEffect, useMemo, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { KeyRound } from 'lucide-react'
import { Badge, Card, MechLabel } from '../../components/ui'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import {
  ApiError,
  fetchLicense,
  formatAuthorityFingerprint,
  normalizeAuthorityFingerprint,
  resolveApiBase,
  updateLicense,
  type ApiLicense,
} from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { useSession } from '../../app/AuthSession'

/**
 * The live license card (roadmap Fase 3, ADR 0008): what the tenant is entitled to and
 * how much of it is used. Shown only for authenticated API sessions; the sample settings
 * form below keeps its clear local-only label. "Unlicensed" is an honest state, not an
 * error — dev and pilot installs run without a license.
 */
export function LicenseCard() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const [license, setLicense] = useState<ApiLicense | null>(null)
  const [failed, setFailed] = useState(false)
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [regURL, setRegURL] = useState('')
  const [regCode, setRegCode] = useState('')
  const [regFingerprint, setRegFingerprint] = useState('')
  const [regConsent, setRegConsent] = useState(false)
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()
  async function apply(body: Parameters<typeof updateLicense>[1]) {
    if (!base) return
    setBusy(true)
    setMessage('')
    try {
      try {
        await updateLicense(base, body)
      } catch (error) {
        if (error instanceof ApiError && error.code === 'offline_confirmation_required' && !body.confirm_offline) {
          const ok = await askConfirm(t('settings.license.confirmOfflineFallback'), {
            title: t('settings.license.confirmOfflineTitle'),
            danger: true,
          })
          if (!ok) return
          await updateLicense(base, { ...body, confirm_offline: true })
        } else {
          throw error
        }
      }
      setLicense(await fetchLicense(base, { credentials: 'include' }))
      setFailed(false)
      setMessage(t('settings.license.saved'))
    } catch (error) {
      // The two trust refusals get their own explicit, actionable message instead of a
      // generic "license error": one means the pasted value was wrong, the other means the
      // authority is not part of the built-in roots (an official package is required).
      if (error instanceof ApiError && error.code === 'authority_fingerprint_mismatch') {
        setMessage(t('settings.license.registerFingerprintMismatch'))
      } else if (error instanceof ApiError && error.code === 'untrusted_authority') {
        setMessage(t('settings.license.registerUntrustedAuthority'))
      } else {
        setMessage(formatUserError(error, t, 'settings.license.unavailable'))
      }
    } finally { setBusy(false) }
  }

  const normalizedFingerprint = normalizeAuthorityFingerprint(regFingerprint)
  const canRegister = Boolean(base) && !busy && regConsent && normalizedFingerprint !== '' &&
    regURL.trim() !== '' && regCode.trim() !== ''

  async function registerCentral(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (!base || !canRegister) return
    await apply({
      action: 'register',
      url: regURL.trim(),
      code: regCode.trim(),
      expected_authority_fingerprint: normalizedFingerprint,
    })
    setRegCode('')
  }

  useEffect(() => {
    if (!base || mode !== 'api') return
    const c = new AbortController()
    fetchLicense(base, { credentials: 'include', signal: c.signal })
      .then((v) => {
        if (!c.signal.aborted) {
          setLicense(v)
          setFailed(false)
        }
      })
      .catch(() => { if (!c.signal.aborted) setFailed(true) })
    return () => c.abort()
  }, [base, mode])

  if (!base || mode !== 'api') return null
  const canManage = license?.managed ?? Boolean(admin?.instance_admin)
  const serverUrl = license?.server_url ?? ''
  const tone = failed || license?.state === 'expired' || license?.state === 'revoked' || license?.state === 'invalid'
    ? 'danger'
    : license?.state === 'valid'
      ? 'ok'
      : license?.state === 'grace' || license?.state === 'unavailable'
        ? 'warn'
        : 'neutral'
  return (
    <div className="mx-auto max-w-[1180px] px-4 pt-5 sm:px-6">
      <Card className="overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
          <KeyRound className="size-4 text-ink-2" />
          <MechLabel>{t('settings.license.title')}</MechLabel>
          {license
            ? <Badge tone={tone}>{t('settings.license.state.' + license.state, { defaultValue: license.state })}</Badge>
            : failed && <Badge tone="danger">{t('settings.license.state.unavailable')}</Badge>}
        </div>
        {!license || license.state === 'unavailable'
          ? (
            <>
              <p className="px-5 py-3 text-[13px] text-ink-3">{t('settings.license.unavailable')}</p>
              {(serverUrl || license?.last_check_in) && (
                <div className="grid gap-x-6 gap-y-2 border-t border-line px-5 py-3 text-[13px] sm:grid-cols-2 lg:grid-cols-3">
                  {serverUrl && <span className="break-all">{t('settings.license.server')}: {serverUrl}</span>}
                  {license?.last_check_in && <span>{t('settings.license.lastCheckIn')}: {new Date(license.last_check_in).toLocaleString()}</span>}
                </div>
              )}
            </>
          )
          : license.state === 'invalid'
            ? (serverUrl || license.last_check_in) && (
              <div className="grid gap-x-6 gap-y-2 px-5 py-3 text-[13px] sm:grid-cols-2 lg:grid-cols-3">
                {serverUrl && <span className="break-all">{t('settings.license.server')}: {serverUrl}</span>}
                {license.last_check_in && <span>{t('settings.license.lastCheckIn')}: {new Date(license.last_check_in).toLocaleString()}</span>}
              </div>
            )
            : <div className="grid gap-x-6 gap-y-2 px-5 py-3 text-[13px] sm:grid-cols-2 lg:grid-cols-3">
                <span>{t('settings.license.seats')}: <span className="font-mono">{license.devices_used}/{license.seats ?? '—'}</span></span>
                <span>{t('settings.license.edition')}: <span className="font-mono">{license.edition ?? t('settings.license.none')}</span></span>
                <span>{t('settings.license.term')}: <span className="font-mono">{license.term ?? t('settings.license.none')}</span></span>
                {license.expires_at && <span>{t('settings.license.expires')}: <span className="font-mono">{license.expires_at.slice(0, 10)}</span></span>}
                {license.maintenance_until && <span>{t('settings.license.maintenance')}: <span className="font-mono">{license.maintenance_until.slice(0, 10)}</span></span>}
                {serverUrl && <span className="break-all">{t('settings.license.server')}: {serverUrl}</span>}
                {license.last_check_in && <span>{t('settings.license.lastCheckIn')}: {new Date(license.last_check_in).toLocaleString()}</span>}
              </div>}
        {license?.override_ignored && (
          <p role="alert" className="border-t border-line bg-safety-soft px-5 py-3 text-sm text-safety-ink">
            {t('settings.license.overrideIgnored')}
          </p>
        )}
        {license?.legacy_v1 && (
          <p role="alert" className="border-t border-line bg-safety-soft px-5 py-3 text-sm text-safety-ink">
            {t('settings.license.legacyV1Warning')}
          </p>
        )}
        {license?.state === 'invalid' && (
          <p role="alert" className="border-t border-line bg-danger-soft px-5 py-3 text-sm text-danger">
            {t('settings.license.invalidReason.' + (license.error_reason ?? 'verification_failed'), {
              defaultValue: t('settings.license.invalidReason.verification_failed'),
            })}
          </p>
        )}
        {license?.server_warning && <p role="alert" className="border-t border-line px-5 py-3 text-sm">{t('settings.license.warning')}</p>}
        {canManage && <div className="space-y-4 border-t border-line px-5 py-4 text-sm">
          <form className="grid gap-3" onSubmit={registerCentral} data-testid="central-registration-form">
            <div>
              <MechLabel>{t('settings.license.registerTitle')}</MechLabel>
              <p className="mt-1 text-[13px] text-ink-3">{t('settings.license.registerHint')}</p>
            </div>
            <label className="grid gap-1">{t('settings.license.registerUrl')}
              <input className="rounded border border-line bg-transparent px-2 py-1" type="url" required placeholder="https://"
                value={regURL} onChange={(e) => setRegURL(e.currentTarget.value)} autoComplete="off" />
            </label>
            <label className="grid gap-1">{t('settings.license.registerCode')}
              <input className="rounded border border-line bg-transparent px-2 py-1 font-mono" type="password" required autoComplete="off" maxLength={64}
                value={regCode} onChange={(e) => setRegCode(e.currentTarget.value)} />
            </label>
            <label className="grid gap-1">{t('settings.license.registerFingerprint')}
              <input className="rounded border border-line bg-transparent px-2 py-1 font-mono" type="text" required autoComplete="off" maxLength={64}
                spellCheck={false} value={regFingerprint} onChange={(e) => setRegFingerprint(e.currentTarget.value)}
                placeholder={t('settings.license.registerFingerprintPlaceholder')} />
            </label>
            {regFingerprint.trim() !== '' && normalizedFingerprint === '' && (
              <p role="alert" className="text-danger">{t('settings.license.registerFingerprintInvalid')}</p>
            )}
            {normalizedFingerprint !== '' && (
              <p className="font-mono text-[12px] break-all text-ink-3" data-testid="normalized-authority-fingerprint">
                {formatAuthorityFingerprint(normalizedFingerprint)}
              </p>
            )}
            <label className="flex items-start gap-2">
              <input type="checkbox" required checked={regConsent} onChange={(e) => setRegConsent(e.currentTarget.checked)} />
              <span>{t('settings.license.registerConsent')}</span>
            </label>
            <div>
              <button className="rounded border border-line px-3 py-1 disabled:opacity-50" disabled={!canRegister}>
                {t('settings.license.registerSubmit')}
              </button>
            </div>
          </form>
          <form className="flex flex-wrap items-end gap-3" onSubmit={(e) => {
            e.preventDefault()
            const data = new FormData(e.currentTarget)
            const code = String(data.get('code') ?? '').trim()
            const input = e.currentTarget.elements.namedItem('code')
            if (input instanceof HTMLInputElement) input.value = ''
            void apply({ action: code ? 'activate' : 'switch', url: String(data.get('url')), code })
          }}>
            <label className="grid gap-1">{t('settings.license.server')}<input className="rounded border border-line bg-transparent px-2 py-1" name="url" type="url" required defaultValue={serverUrl} placeholder="https://" /></label>
            <label className="grid gap-1">{t('settings.license.code')}<input className="rounded border border-line bg-transparent px-2 py-1" name="code" type="password" autoComplete="off" maxLength={256} required={!serverUrl} /></label>
            <button className="rounded border border-line px-3 py-1 disabled:opacity-50" disabled={busy}>{t(serverUrl ? 'settings.license.switch' : 'settings.license.activate')}</button>
          </form>
          <div className="flex flex-wrap items-center gap-3">
            <a className="underline" href={`${base}/v1/instance/license/request`} download>{t('settings.license.export')}</a>
            <label className="grid gap-1">{t('settings.license.import')}<input type="file" accept=".json,application/json" disabled={busy} onChange={async (e) => {
              const input = e.currentTarget
              const file = input.files?.[0]
              input.value = ''
              if (!file) return
              let parsed: unknown
              try {
                if (file.size > 120 * 1024) throw new Error()
                parsed = JSON.parse(await file.text())
              } catch {
                setMessage(t('settings.license.invalidFile'))
                return
              }
              if (serverUrl) {
                const ok = await askConfirm(t('settings.license.confirmOfflineBody', { url: serverUrl }), {
                  title: t('settings.license.confirmOfflineTitle'),
                  danger: true,
                })
                if (!ok) return
                await apply({ action: 'import', file: parsed, confirm_offline: true })
                return
              }
              await apply({ action: 'import', file: parsed })
            }} /></label>
          </div>
          <p role="status">{message}</p>
        </div>}
      </Card>
      {confirmDialog}
    </div>
  )
}
