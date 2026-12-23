import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel } from '../../components/ui'
import { FormRow, Modal, inputCls } from '../../components/Modal'
import { QrCode } from '../../components/QrCode'
import { useToast } from '../../app/toast'
import { useSession } from '../../app/AuthSession'
import { formatUserError } from '../../lib/errors'
import {
  ApiError, beginTwoFactor, confirmTwoFactor, disableTwoFactor, fetchTwoFactor, resolveApiBase,
} from '../../lib/api'

/**
 * ADR 0051: two-factor authentication is opt-in. A signed-in administrator sees their own
 * state here and can enrol (generate + scan a QR + confirm one code) or turn it off, both
 * gated by the current password so a lone session cookie cannot change the posture.
 * Enabling/disabling revokes sessions server-side, so both routes end in a sign-out.
 */
export function SecurityCard() {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin, signOut } = useSession()
  const base = useMemo(resolveApiBase, [])
  const live = mode === 'api' && admin != null && base != null

  const [enabled, setEnabled] = useState<boolean | null>(null)
  const [failure, setFailure] = useState('')
  const [open, setOpen] = useState<'off' | 'on' | null>(null)
  const [password, setPassword] = useState('')
  const [secret, setSecret] = useState('')
  const [otpauth, setOtpauth] = useState('')
  const [code, setCode] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    if (!live) return
    const c = new AbortController()
    fetchTwoFactor(base, c.signal)
      .then((s) => { if (!c.signal.aborted) setEnabled(s.two_factor_enabled) })
      .catch((e: unknown) => { if (!c.signal.aborted) setFailure(formatUserError(e, t, 'security.failed')) })
    return () => c.abort()
  }, [live, base, t])

  if (!live) return null

  const reset = () => { setPassword(''); setSecret(''); setOtpauth(''); setCode(''); setError(''); setBusy(false) }
  const close = () => { setOpen(null); reset() }

  const begin = async () => {
    setError(''); setBusy(true)
    try {
      const r = await beginTwoFactor(base, password)
      setPassword(''); setSecret(r.secret); setOtpauth(r.otpauth_uri)
    } catch (err) {
      setError(err instanceof ApiError && err.status === 401 ? t('security.wrongPassword') : formatUserError(err, t, 'security.failed'))
    } finally {
      setBusy(false)
    }
  }

  const confirmEnable = async () => {
    setError(''); setBusy(true)
    try {
      await confirmTwoFactor(base, secret, code, password)
      toast({ tone: 'ok', title: t('security.enabled') })
      signOut()
    } catch (err) {
      setError(err instanceof ApiError && err.status === 400 ? t('security.badCode') : formatUserError(err, t, 'security.failed'))
      setBusy(false)
    }
  }

  const disable = async () => {
    setError(''); setBusy(true)
    try {
      await disableTwoFactor(base, password)
      toast({ tone: 'ok', title: t('security.disabled') })
      signOut()
    } catch (err) {
      setError(err instanceof ApiError && err.status === 401 ? t('security.wrongPassword') : formatUserError(err, t, 'security.failed'))
      setBusy(false)
    }
  }

  const askEnabled = enabled === null ? null : enabled

  return (
    <Card className="mt-0 p-5">
      <div className="flex flex-wrap items-center gap-2">
        <MechLabel>{t('security.title')}</MechLabel>
        {askEnabled === null && !failure && <Badge tone="neutral">{t('live.loading')}</Badge>}
        {askEnabled === true && <Badge tone="ok">{t('security.on')}</Badge>}
        {askEnabled === false && <Badge tone="neutral">{t('security.off')}</Badge>}
      </div>
      <p className="mt-1 text-[13px] text-ink-3">{t('security.hint')}</p>
      {failure && <p role="alert" className="mt-2 text-[13px] text-danger">{failure}</p>}
      {askEnabled !== null && (
        <div className="mt-3">
          {askEnabled
            ? <Button variant="secondary" onClick={() => setOpen('off')}>{t('security.disable')}</Button>
            : <Button onClick={() => setOpen('on')}>{t('security.enable')}</Button>}
        </div>
      )}

      <Modal open={open !== null} onClose={close} title={open === 'off' ? t('security.disableTitle') : t('security.enableTitle')} width={520}>
        <div className="space-y-4">
          {open === 'off' && (
            <>
              <p className="text-[13px] text-ink-2">{t('security.disableBody')}</p>
              <FormRow label={t('auth.password')}>
                <input type="password" autoComplete="current-password" className={inputCls} value={password} onChange={(e) => setPassword(e.target.value)} />
              </FormRow>
            </>
          )}

          {open === 'on' && !secret && (
            <FormRow label={t('auth.password')}>
              <input type="password" autoComplete="current-password" className={inputCls} value={password} onChange={(e) => setPassword(e.target.value)} placeholder={t('security.passwordToContinue')} />
            </FormRow>
          )}

          {open === 'on' && secret && (
            <>
              <p className="text-[13px] text-ink-2">{t('security.scanHint')}</p>
              <div className="flex items-center justify-center rounded-card border border-line bg-paper p-3">
                <QrCode value={otpauth} size={176} />
              </div>
              <div>
                <div className="label-mech">{t('security.manual')}</div>
                <p className="mt-1 break-all rounded-ctl border border-line bg-sunken px-3 py-2 font-mono text-[13px]">{secret}</p>
              </div>
              <FormRow label={t('auth.password')}>
                <input type="password" autoComplete="current-password" className={inputCls} value={password} onChange={(e) => setPassword(e.target.value)} />
              </FormRow>
              <FormRow label={t('auth.otp')}>
                <input inputMode="numeric" maxLength={6} autoComplete="one-time-code" className={inputCls + ' font-mono text-center text-[20px] tracking-[0.3em]'} value={code} onChange={(e) => setCode(e.target.value.replace(/\D/g, ''))} />
              </FormRow>
            </>
          )}

          {error && <p role="alert" className="text-[13px] text-danger">{error}</p>}

          <div className="flex items-center justify-end gap-2">
            <Button variant="ghost" onClick={close}>{t('common.cancel')}</Button>
            {open === 'off' && <Button variant="danger" disabled={busy || !password} onClick={() => void disable()}>{t('security.disable')}</Button>}
            {open === 'on' && !secret && <Button disabled={busy || !password} onClick={() => void begin()}>{t('common.next')}</Button>}
            {open === 'on' && secret && <Button variant="primary" disabled={busy || !password || code.length !== 6} onClick={() => void confirmEnable()}>{t('security.enable')}</Button>}
          </div>
        </div>
      </Modal>
    </Card>
  )
}