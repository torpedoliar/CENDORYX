import { useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { CheckCircle2, KeyRound } from 'lucide-react'
import { AuthFrame } from '../../components/AuthFrame'
import { Button } from '../../components/ui'
import { inputCls } from '../../components/Modal'
import { setPasswordFromLink } from '../../lib/api'
import { formatUserError } from '../../lib/errors'

/** The token from #/reset-password?token=… (the link an owner hands out, pilot Task 6). */
export function resetTokenFromHash(hash: string): string | null {
  if (!hash.startsWith('#/reset-password')) return null
  const q = hash.indexOf('?')
  return q < 0 ? '' : new URLSearchParams(hash.slice(q + 1)).get('token') ?? ''
}

/**
 * Sets a password from a one-time link. No session is involved: the token is the
 * credential, the server spends it, revokes the admin's sessions and clears any sign-in
 * lock. Afterwards the admin signs in normally.
 */
export function ResetPasswordPage({ base, token, onDone }: { base: string; token: string; onDone: (email: string) => void }) {
  const { t } = useTranslation()
  const [pw, setPw] = useState('')
  const [pw2, setPw2] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [done, setDone] = useState('')
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    if (pw.length < 12) { setError(t('reset.short')); return }
    if (pw !== pw2) { setError(t('reset.mismatch')); return }
    setBusy(true); setError('')
    try { setDone((await setPasswordFromLink(base, token, pw)).email) } catch (err) { setError(formatUserError(err, t, 'reset.error')) } finally { setBusy(false) }
  }
  return <AuthFrame icon={KeyRound} kicker={t('reset.kicker')} title={t('reset.title')}>
        {done ? <div className="mt-6 space-y-4">
          <p className="flex items-start gap-2 text-[14px] text-ink-2"><CheckCircle2 className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden />{t('reset.done', { email: done })}</p>
          <Button variant="primary" className="w-full" onClick={() => onDone(done)}>{t('reset.signIn')}</Button>
        </div> : <form onSubmit={(e) => void submit(e)} className="mt-6 space-y-4" noValidate>
          {!token && <p role="alert" className="text-[13px] text-danger">{t('reset.noToken')}</p>}
          <label className="block"><span className="label-mech">{t('reset.password')}</span><input type="password" autoComplete="new-password" aria-label={t('reset.password')} value={pw} onChange={(e) => setPw(e.target.value)} className={inputCls + ' mt-1.5'} /></label>
          <label className="block"><span className="label-mech">{t('reset.password2')}</span><input type="password" autoComplete="new-password" aria-label={t('reset.password2')} value={pw2} onChange={(e) => setPw2(e.target.value)} className={inputCls + ' mt-1.5'} /></label>
          {error && <p role="alert" className="text-[13px] text-danger">{error}</p>}
          <Button type="submit" variant="primary" className="w-full" disabled={busy || !token}>{busy ? t('reset.working') : t('reset.submit')}</Button>
        </form>}
  </AuthFrame>
}
