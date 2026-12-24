import { useRef, useState, type FormEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { CheckCircle2 } from 'lucide-react'
import { Button, Card, LogoMark, MechLabel } from '../../components/ui'
import { LanguageToggle } from '../../components/LanguageToggle'
import { inputCls } from '../../components/Modal'
import { QrCode } from '../../components/QrCode'
import { beginSetupTOTP, completeSetup, verifySetupCode, type ApiSetupInput } from '../../lib/api'
import { formatUserError } from '../../lib/errors'

type Step = 'code' | 'org' | 'admin' | 'network' | 'review' | 'done'
const STEPS: Step[] = ['code', 'org', 'admin', 'network', 'review']

function extractHostPart(raw: string): string {
  const s = raw.trim()
  if (!s) return ''
  if (s.startsWith('[')) {
    const end = s.indexOf(']')
    if (end > 0) return s.slice(1, end)
  }
  const colonCount = (s.match(/:/g) ?? []).length
  if (colonCount === 1) return s.slice(0, s.lastIndexOf(':'))
  return s
}

function isLocalOrUnspecifiedHost(raw: string): boolean {
  const host = extractHostPart(raw).replace(/\.+$/, '').toLowerCase()
  if (!host) return false
  if (host === 'localhost' || host.endsWith('.localhost')) return true
  if (/^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(host)) return true
  return host === '::1' || host === '0:0:0:0:0:0:0:1' || host === '0.0.0.0' || host === '::' || host === '0:0:0:0:0:0:0:0'
}

const ZONES: string[] = (() => {
  const intl = Intl as unknown as { supportedValuesOf?: (k: string) => string[] }
  return intl.supportedValuesOf?.('timeZone') ?? ['Asia/Jakarta', 'Asia/Makassar', 'Asia/Jayapura', 'Asia/Singapore', 'UTC']
})()

/** The IANA spelling of a typed zone name, or null: the server refuses anything else at the last step. */
function knownZone(raw: string): string | null {
  const z = raw.trim()
  try {
    const canonical = new Intl.DateTimeFormat('en', { timeZone: z }).resolvedOptions().timeZone
    if (/^[+-]/.test(z)) return null
    return canonical.toLowerCase() === z.toLowerCase() ? canonical : z
  } catch {
    return null
  }
}

function defaultZone(): string {
  const z = Intl.DateTimeFormat().resolvedOptions().timeZone
  return z && z !== 'UTC' ? z : 'Asia/Jakarta'
}

/**
 * First-run setup (pilot plan Task 5). A fresh installation has no admin; the server prints
 * a one-time code in its log and in setup-code.txt. The wizard proves the code, then creates
 * the organization, the first site and group, and the first owner (instance admin), and
 * saves the dashboard URL, device address and optional mail settings. Afterwards the server
 * closes setup for good and the admin signs in normally.
 */
export function SetupPage({ base, onDone }: { base: string; onDone: (email: string) => void }) {
  const { t } = useTranslation()
  const [step, setStep] = useState<Step>('code')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const agentHostEditedRef = useRef(false)
  const [f, setF] = useState({
    code: '', organization: '', site_name: '', time_zone: defaultZone(), group_name: '',
    admin_name: '', admin_email: '', password: '', password2: '',
    use2fa: false, totp_secret: '', totp_uri: '', totp_code: '',
    dashboard_url: window.location.origin, agent_host: '', smtp_addr: '', smtp_from: '',
  })
  const set = (k: keyof typeof f, v: string | boolean) => {
    if (k === 'agent_host') agentHostEditedRef.current = true
    setF((x) => ({ ...x, [k]: v }))
    setError('')
  }

  const fail = (e: unknown) => setError(formatUserError(e, t, 'setup.error'))

  const next = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    setError('')
    if (step === 'code') {
      setBusy(true)
      try {
        const res = await verifySetupCode(base, f.code)
        if (res.suggested_agent_host && !agentHostEditedRef.current) {
          setF((x) => (x.agent_host === '' ? { ...x, agent_host: res.suggested_agent_host! } : x))
        }
        setStep('org')
      } catch (err) { fail(err) } finally { setBusy(false) }
      return
    }
    if (step === 'org') {
      if (!f.organization.trim() || !f.site_name.trim() || !f.group_name.trim()) { setError(t('setup.required')); return }
      const zone = knownZone(f.time_zone)
      if (!zone) { setError(t('setup.timeZoneUnknown')); return }
      setF((x) => ({ ...x, time_zone: zone }))
      setStep('admin'); return
    }
    if (step === 'admin') {
      if (!f.admin_name.trim() || !f.admin_email.trim()) { setError(t('setup.required')); return }
      if (f.password.length < 12) { setError(t('setup.passwordShort')); return }
      if (f.password !== f.password2) { setError(t('setup.passwordMismatch')); return }
      if (f.use2fa && !/^\d{6}$/.test(f.totp_code)) { setError(t('setup.totpNeeded')); return }
      setStep('network'); return
    }
    if (step === 'network') {
      if (f.agent_host.trim() && isLocalOrUnspecifiedHost(f.agent_host)) {
        setError(t('setup.agentHostLocalhost'))
        return
      }
      setStep('review'); return
    }
    if (step === 'review') {
      setBusy(true)
      const input: ApiSetupInput = {
        code: f.code, organization: f.organization.trim(), site_name: f.site_name.trim(), time_zone: f.time_zone,
        group_name: f.group_name.trim(), device_mode: 'dedicated', admin_name: f.admin_name.trim(),
        admin_email: f.admin_email.trim(), password: f.password,
        ...(f.use2fa ? { totp_secret: f.totp_secret, totp_code: f.totp_code } : {}),
        ...(f.dashboard_url.trim() ? { dashboard_url: f.dashboard_url.trim() } : {}),
        ...(f.agent_host.trim() ? { agent_host: f.agent_host.trim() } : {}),
        ...(f.smtp_addr.trim() ? { smtp_addr: f.smtp_addr.trim() } : {}),
        ...(f.smtp_from.trim() ? { smtp_from: f.smtp_from.trim() } : {}),
      }
      try {
        await completeSetup(base, input)
        setStep('done')
      } catch (err) { fail(err) } finally { setBusy(false) }
    }
  }

  const start2fa = async (on: boolean) => {
    set('use2fa', on)
    if (!on || f.totp_secret) return
    try {
      const r = await beginSetupTOTP(base, f.code, f.admin_email)
      setF((x) => ({ ...x, use2fa: true, totp_secret: r.secret, totp_uri: r.otpauth_uri }))
    } catch (err) { fail(err); set('use2fa', false) }
  }

  const field = (k: keyof typeof f, label: string, opts: { type?: string; placeholder?: string; hint?: string; list?: string; auto?: string } = {}) => (
    <label className="block">
      <span className="label-mech">{label}</span>
      <input className={inputCls + ' mt-1.5'} type={opts.type ?? 'text'} value={String(f[k])} placeholder={opts.placeholder}
        list={opts.list} autoComplete={opts.auto ?? 'off'} spellCheck={false} aria-label={label}
        onChange={(e) => set(k, e.target.value)} />
      {opts.hint && <span className="mt-1 block text-[12px] text-ink-3">{opts.hint}</span>}
    </label>
  )

  const idx = STEPS.indexOf(step)
  let body: ReactNode = null
  if (step === 'code') body = <>
    <p className="text-[14px] text-ink-2">{t('setup.codeIntro')}</p>
    {field('code', t('setup.code'), { placeholder: 'XXXXX-XXXXX-XXXXX-XXXXX', hint: t('setup.codeHint') })}
  </>
  if (step === 'org') body = <>
    {field('organization', t('setup.organization'), { placeholder: 'PT Contoh Logistik' })}
    {field('site_name', t('setup.site'), { placeholder: t('setup.sitePlaceholder') })}
    {field('time_zone', t('setup.timeZone'), { list: 'setup-zones', hint: t('setup.timeZoneHint') })}
    <datalist id="setup-zones">{ZONES.map((z) => <option key={z} value={z} />)}</datalist>
    {field('group_name', t('setup.group'), { placeholder: t('setup.groupPlaceholder'), hint: t('setup.groupHint') })}
  </>
  if (step === 'admin') body = <>
    {field('admin_name', t('setup.adminName'), { auto: 'name' })}
    {field('admin_email', t('setup.adminEmail'), { type: 'email', auto: 'username' })}
    {field('password', t('setup.password'), { type: 'password', auto: 'new-password', hint: t('setup.passwordHint') })}
    {field('password2', t('setup.password2'), { type: 'password', auto: 'new-password' })}
    <label className="flex items-center gap-2 text-[13px] text-ink-2">
      <input type="checkbox" checked={f.use2fa} disabled={!f.admin_email.trim()} onChange={(e) => void start2fa(e.target.checked)} />
      {t('setup.use2fa')}
    </label>
    {f.use2fa && f.totp_uri && (
      <div className="flex flex-wrap gap-4 rounded-ctl border border-line bg-sunken p-3">
        <div className="rounded-[6px] border border-line bg-white p-1.5"><QrCode value={f.totp_uri} size={148} /></div>
        <div className="min-w-0 flex-1 space-y-2 text-[12px] text-ink-2">
          <p>{t('setup.totpScan')}</p>
          <p className="break-all font-mono" data-testid="setup-totp-secret">{f.totp_secret}</p>
          {field('totp_code', t('setup.totpCode'), { auto: 'one-time-code' })}
        </div>
      </div>
    )}
  </>
  if (step === 'network') body = <>
    <p className="text-[13px] text-ink-2">{t('setup.networkIntro')}</p>
    {field('dashboard_url', t('setup.dashboardUrl'), { hint: t('setup.dashboardUrlHint') })}
    {field('agent_host', t('setup.agentHost'), { placeholder: '192.168.1.50:8443', hint: t('setup.agentHostHint') })}
    {field('smtp_addr', t('setup.smtpAddr'), { placeholder: 'smtp.example.com:587', hint: t('setup.optional') })}
    {field('smtp_from', t('setup.smtpFrom'), { placeholder: 'cendoryx@example.com', hint: t('setup.optional') })}
  </>
  if (step === 'review') body = (
    <dl className="grid gap-x-4 gap-y-1.5 text-[13px] sm:grid-cols-[max-content_1fr]">
      <dt className="text-ink-3">{t('setup.organization')}</dt><dd>{f.organization}</dd>
      <dt className="text-ink-3">{t('setup.site')}</dt><dd>{f.site_name} · {f.time_zone}</dd>
      <dt className="text-ink-3">{t('setup.group')}</dt><dd>{f.group_name}</dd>
      <dt className="text-ink-3">{t('setup.adminEmail')}</dt><dd>{f.admin_email} {f.use2fa ? `· ${t('setup.with2fa')}` : ''}</dd>
      <dt className="text-ink-3">{t('setup.dashboardUrl')}</dt><dd className="break-all font-mono text-[12px]">{f.dashboard_url || '—'}</dd>
      <dt className="text-ink-3">{t('setup.agentHost')}</dt><dd className="break-all font-mono text-[12px]">{f.agent_host || '—'}</dd>
      <dt className="text-ink-3">{t('setup.smtpAddr')}</dt><dd className="font-mono text-[12px]">{f.smtp_addr || '—'}</dd>
    </dl>
  )
  if (step === 'done') body = <>
    <p className="flex items-start gap-2 text-[14px] text-ink-2"><CheckCircle2 className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden />{t('setup.done')}</p>
  </>

  return <div className="flex min-h-screen items-center justify-center bg-paper px-4 py-10">
    <div className="w-full max-w-[560px]">
      <div className="mb-7 flex items-center gap-3">
        <LogoMark size={34} />
        <span>
          <span className="block font-display text-[26px] leading-none font-semibold tracking-[0.12em]">CENDORYX</span>
          <span className="mt-1 block text-[12px] tracking-[0.02em] text-ink-3">{t('app.tagline')}</span>
        </span>
        <div className="ml-auto"><LanguageToggle /></div>
      </div>
      <Card className="overflow-hidden"><div className="h-1 bg-safety" aria-hidden="true" /><div className="p-7 sm:p-8">
        <MechLabel>{t('setup.kicker')}</MechLabel>
        <h1 className="mt-1 font-display text-[34px] leading-none font-semibold uppercase">{t('setup.title.' + step)}</h1>
        {step !== 'done' && (
          <div className="mt-5 flex items-center gap-2 text-[12px] text-ink-2">
            {STEPS.map((s, i) => <span key={s} className={i < idx ? 'h-1.5 flex-1 bg-ok' : i === idx ? 'h-1.5 flex-1 bg-safety' : 'h-1.5 flex-1 bg-sunken'} />)}
            <span className="font-mono">{String(idx + 1).padStart(2, '0')} / {String(STEPS.length).padStart(2, '0')}</span>
          </div>
        )}
        <form onSubmit={(e) => void next(e)} className="mt-6 space-y-4" noValidate>
          {body}
          {error && <p role="alert" className="text-[13px] text-danger">{error}</p>}
          {step === 'done'
            ? <Button type="button" variant="primary" className="w-full" onClick={() => onDone(f.admin_email.trim().toLowerCase())}>{t('setup.signIn')}</Button>
            : <div className="flex gap-2">
              {idx > 0 && <Button type="button" disabled={busy} onClick={() => { setError(''); setStep(STEPS[idx - 1]) }}>{t('setup.back')}</Button>}
              <Button type="submit" variant="primary" className="flex-1" disabled={busy}>
                {busy ? t('setup.working') : step === 'review' ? t('setup.finish') : t('setup.next')}
              </Button>
            </div>}
        </form>
      </div></Card>
    </div>
  </div>
}
