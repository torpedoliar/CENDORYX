import { useState } from 'react'
import { Eye, EyeOff, KeyRound, LockKeyhole, ShieldCheck } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button, IconTile, LogoMark, MechLabel } from '../../components/ui'
import { LanguageToggle } from '../../components/LanguageToggle'
import { inputCls } from '../../components/Modal'
import { useToast } from '../../app/toast'
import { useSession } from '../../app/AuthSession'
import { ApiError } from '../../lib/api'
import { formatUserError } from '../../lib/errors'

type Step = 'credentials' | 'code'

const DEMO_CODE = '123456'

export function LoginPage({ initialEmail = '' }: { initialEmail?: string } = {}) {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, signIn } = useSession()
  const live = mode === 'api'
  const [step, setStep] = useState<Step>('credentials')
  const [email, setEmail] = useState(initialEmail)
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const [show, setShow] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (busy) return
    if (step === 'credentials') {
      if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email) || password.length < 8) { setError(t('auth.invalid')); return }
      // Demo mode has no server to ask; its local code step follows. In live mode the
      // password is tried first so the code step only appears when the account actually
      // holds a second factor (ADR 0051).
      if (!live) { setStep('code'); setError(''); return }
      setError(''); setBusy(true)
      try {
        await signIn({ email, password })
      } catch (err) {
        if (err instanceof ApiError) {
          if (err.status === 429) setError(t('auth.throttled', { seconds: err.retryAfterSeconds ?? 60 }))
          else if (err.code === 'totp_required') { setStep('code'); setError('') }
          else if (err.status === 401) setError(t('auth.badCredentials'))
          else setError(formatUserError(err, t, 'auth.failed'))
        } else {
          setError(formatUserError(err, t, 'auth.failed'))
        }
      } finally {
        setBusy(false)
      }
      return
    }
    if (!live && code !== DEMO_CODE) { setError(t('auth.invalidOtp')); return }
    setError('')
    setBusy(true)
    try {
      await signIn({ email, password, totp: code })
      if (!live) toast({ tone: 'ok', title: t('auth.signed'), body: t('auth.notice') })
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.status === 429) setError(t('auth.throttled', { seconds: err.retryAfterSeconds ?? 60 }))
        else if (err.status === 401) setError(t('auth.badCredentials'))
        else setError(formatUserError(err, t, 'auth.failed'))
      } else {
        setError(formatUserError(err, t, 'auth.failed'))
      }
    } finally {
      setBusy(false)
    }
  }

  return <div className="flex min-h-screen items-center justify-center bg-paper px-4 py-10">
    <div className="w-full max-w-[450px]">
      <div className="mb-7 flex items-center gap-3">
        <LogoMark size={34}/>
        <span>
          <span className="block font-display text-[26px] leading-none font-semibold tracking-[0.12em]">CENDORYX</span>
          <span className="mt-1 block text-[12px] tracking-[0.02em] text-ink-3">{t('app.tagline')}</span>
        </span>
        <div className="ml-auto"><LanguageToggle /></div>
      </div>
      <div className="overflow-hidden rounded-dialog border border-line bg-surface shadow-raised"><div className="h-1 bg-safety" aria-hidden="true"/><div className="p-6 sm:p-8">
        <div className="flex items-center gap-3">
          <IconTile tone="warn"><LockKeyhole className="size-5" /></IconTile>
          <div className="min-w-0">
            <MechLabel>{t('auth.secure')}</MechLabel>
            <h1 className="title-page">{t('auth.title')}</h1>
          </div>
        </div>
        <p className="mt-3 text-[14px] text-ink-2">{t('auth.subtitle')}</p>
        <div className="mt-5 flex items-center gap-2 text-[12px] text-ink-2"><span className={step==='credentials'?'h-1.5 flex-1 rounded-full bg-safety':'h-1.5 flex-1 rounded-full bg-ok'}/><span className={step==='code'?'h-1.5 flex-1 rounded-full bg-safety':'h-1.5 flex-1 rounded-full bg-sunken'}/><span className="font-mono">{step==='credentials'?'01 / 02':'02 / 02'}</span></div>
        <form onSubmit={submit} className="mt-6 space-y-4" noValidate>
          {step==='credentials' ? <>
            <label className="block"><span className="label-mech">{t('auth.email')}</span><input type="email" autoComplete="username" value={email} onChange={e=>setEmail(e.target.value)} className={inputCls+' mt-1.5'} /></label>
            <label className="block"><span className="label-mech">{t('auth.password')}</span><span className="relative mt-1.5 block"><input type={show?'text':'password'} autoComplete="current-password" value={password} onChange={e=>setPassword(e.target.value)} className={inputCls+' pr-11'} /><button type="button" aria-label={t(show?'auth.hide':'auth.show')} onClick={()=>setShow(!show)} className="absolute inset-y-0 right-0 flex w-10 items-center justify-center text-ink-3 hover:text-ink">{show?<EyeOff className="size-4"/>:<Eye className="size-4"/>}</button></span></label>
          </> : <>
            <div className="flex items-center gap-2 rounded-ctl border border-line bg-sunken px-3 py-2 text-[13px] text-ink-2"><LockKeyhole className="size-4"/><span className="truncate">{email}</span></div>
            <label className="block"><span className="label-mech">{t('auth.otp')}</span><input inputMode="numeric" pattern="[0-9]*" autoComplete="one-time-code" maxLength={6} value={code} onChange={e=>setCode(e.target.value.replace(/\D/g,''))} className={inputCls+' mt-1.5 font-mono text-center text-[22px] tracking-[0.4em]'} /></label>
            <p className="text-[13px] text-ink-3">{t('auth.otpHelp')}</p>
            {!live && <label className="flex items-center gap-2 text-[13px] text-ink-2"><input type="checkbox"/>{t('auth.remember')}</label>}
          </>}
          {error && <p role="alert" className="text-[13px] text-danger">{error}</p>}
          <Button type="submit" variant="primary" size="lg" className="w-full" disabled={busy}>{busy ? t('auth.signingIn') : step==='credentials'?t('auth.continue'):t('auth.verify')}</Button>
          {step==='code' && <button type="button" onClick={()=>{setStep('credentials');setCode('');setError('')}} className="w-full text-[13px] text-ink-2 underline-offset-2 hover:text-ink hover:underline">{t('auth.back')}</button>}
        </form>
      </div></div>
      <div className="mt-4 flex items-start gap-2 rounded-card border border-safety/50 bg-safety-soft p-3.5 text-[13px] text-safety-ink"><KeyRound className="mt-0.5 size-4 shrink-0"/><p>{live ? t('auth.liveNotice') : t('auth.demo')}</p></div>
      {!live && <div className="mt-6 flex items-center gap-2 text-[12px] text-ink-3"><ShieldCheck className="size-4"/>{t('auth.role')}</div>}
    </div>
  </div>
}
