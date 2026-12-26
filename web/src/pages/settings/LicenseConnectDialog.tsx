import { useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, Link2 } from 'lucide-react'
import { Button } from '../../components/ui'
import { FormRow, Modal, inputCls } from '../../components/Modal'
import { formatAuthorityFingerprint, normalizeAuthorityFingerprint } from '../../lib/api'
import { validateLicenseServerUrl } from '../../lib/connectionCode'

export type ConnectMode = 'register' | 'activate' | 'switch'

type Props = {
  open: boolean
  busy: boolean
  /** Server message for the last failed attempt (trust refusals included). */
  error: string
  installId: string
  serverUrl?: string
  initialMode?: ConnectMode
  onClose: () => void
  /** Resolves true when the action was saved. The caller owns the apply/confirm logic. */
  onRegister: (body: { url: string; code: string; fingerprint: string }) => Promise<boolean>
  onActivate: (body: { url: string; code: string }) => Promise<boolean>
  onSwitch: (body: { url: string }) => Promise<boolean>
  onOffline: () => void
}

/**
 * "Connect to License Server" dialog (mockup M2 + legacy activate/switch parity).
 * Registration keeps the 3-step URL, one-time code, 64-hex fingerprint & consent contract;
 * "activate" redeems a one-time activation code; "switch" points a connected MDM at a new URL.
 */
export function LicenseConnectDialog({
  open, busy, error, installId, serverUrl = '', initialMode,
  onClose, onRegister, onActivate, onSwitch, onOffline,
}: Props) {
  const { t } = useTranslation()
  const [mode, setMode] = useState<ConnectMode>(initialMode ?? (serverUrl ? 'switch' : 'register'))
  const [step, setStep] = useState(1)
  const [url, setUrl] = useState(serverUrl)
  const [code, setCode] = useState('')
  const [fingerprint, setFingerprint] = useState('')
  const [consent, setConsent] = useState(false)
  const [prevOpen, setPrevOpen] = useState(false)
  if (open && !prevOpen) {
    setPrevOpen(true)
    setMode(initialMode ?? (serverUrl ? 'switch' : 'register'))
    setUrl(serverUrl)
    setStep(1)
    setCode('')
    setFingerprint('')
    setConsent(false)
  } else if (!open && prevOpen) {
    setPrevOpen(false)
  }

  const normalized = normalizeAuthorityFingerprint(fingerprint)
  const validUrl = validateLicenseServerUrl(url) !== null
  // The submit button stays disabled for a bad address, so say why instead of doing nothing.
  const urlProblem = url.trim() !== '' && !validUrl
    && <p role="alert" className="text-[13px] text-danger">{t('settings.license.ui.connect.urlInvalid')}</p>
  const registerStepOk = step === 1 ? validUrl : step === 2 ? code.trim() !== '' : normalized !== '' && consent
  const directOk = mode === 'activate'
    ? validUrl && code.trim() !== ''
    : validUrl
  const canSubmit = mode === 'register' ? registerStepOk : directOk
  const steps = [t('settings.license.ui.connect.step1'), t('settings.license.ui.connect.step2'), t('settings.license.ui.connect.step3')]

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (!canSubmit || busy) return
    if (mode === 'register') {
      if (step < 3) { setStep(step + 1); return }
      const ok = await onRegister({ url: url.trim(), code: code.trim(), fingerprint: normalized })
      // The code is single-use: drop it after any attempt, keep the rest for a retry.
      setCode('')
      if (!ok) setStep(3)
      return
    }
    const trimmedCode = code.trim()
    setCode('')
    if (mode === 'activate' || trimmedCode !== '') {
      await onActivate({ url: url.trim(), code: trimmedCode })
      return
    }
    await onSwitch({ url: url.trim() })
  }

  let host = url.trim()
  try { host = new URL(host).host } catch { /* show what was typed */ }

  const modes: { id: ConnectMode; label: string }[] = [
    { id: 'register', label: t('settings.license.ui.connect.modeRegister') },
    { id: 'activate', label: t('settings.license.ui.connect.modeActivate') },
    ...(serverUrl ? [{ id: 'switch' as const, label: t('settings.license.ui.connect.modeSwitch') }] : []),
  ]
  const submitLabel = mode === 'register'
    ? (step < 3 ? t('settings.license.ui.connect.next') : <><Link2 className="size-4" />{t('settings.license.ui.connect.submit')}</>)
    : mode === 'activate' || code.trim() !== ''
      ? t('settings.license.activate')
      : t('settings.license.switch')

  return (
    <Modal open={open} onClose={onClose} closeDisabled={busy} width={720} title={
      <span className="flex items-center gap-2.5"><Link2 className="size-4 text-info" />{t('settings.license.ui.connect.title')}</span>
    } footer={
      <>
        <button type="button" className="mr-auto text-[13px] text-info underline" onClick={onOffline} disabled={busy}>
          {t('settings.license.ui.connect.offlineLink')}
        </button>
        {mode === 'register' && step > 1 && <Button type="button" disabled={busy} onClick={() => setStep(step - 1)}>{t('settings.license.ui.connect.back')}</Button>}
        <Button type="submit" form="license-connect-form" variant="primary" disabled={!canSubmit || busy}>
          {submitLabel}
        </Button>
      </>
    }>
      <form id="license-connect-form" className="grid gap-4" onSubmit={submit} data-testid="central-registration-form">
        <p className="text-[13px] text-ink-3">{t('settings.license.ui.connect.subtitle')}</p>
        <div role="tablist" aria-label={t('settings.license.ui.connect.title')} className="flex flex-wrap gap-1.5 border-b border-line pb-3">
          {modes.map((m) => (
            <button key={m.id} type="button" role="tab" aria-selected={mode === m.id} disabled={busy}
              onClick={() => { setMode(m.id); setStep(1); setCode('') }}
              className={'rounded-ctl px-3 py-1.5 text-[13px] font-semibold transition-colors ' + (mode === m.id ? 'bg-graphite text-on-graphite' : 'bg-sunken text-ink-2 hover:text-ink')}>
              {m.label}
            </button>
          ))}
        </div>
        {mode === 'register' ? (
          <>
            <ol className="grid grid-cols-3 overflow-hidden rounded-card border border-line text-[13px]">
              {steps.map((label, i) => (
                <li key={label} aria-current={step === i + 1 ? 'step' : undefined}
                  className={'flex items-center gap-2 px-3 py-2.5 ' + (step === i + 1 ? 'bg-sunken font-semibold' : 'text-ink-2')}>
                  <span className={'flex size-5 shrink-0 items-center justify-center rounded-full text-[11px] font-bold ' + (step > i + 1 ? 'bg-ok text-on-danger' : step === i + 1 ? 'bg-graphite text-on-graphite' : 'border border-line-strong')}>
                    {step > i + 1 ? <Check className="size-3" /> : i + 1}
                  </span>
                  <span className="truncate">{label}</span>
                </li>
              ))}
            </ol>
            {step === 1 && (
              <FormRow label={t('settings.license.registerUrl')} hint={t('settings.license.registerHint')}>
                <input className={inputCls} type="url" required placeholder="https://" autoComplete="off" autoFocus
                  value={url} onChange={(e) => setUrl(e.currentTarget.value)} />
              </FormRow>
            )}
            {step === 1 && urlProblem}
            {step === 2 && (
              <FormRow label={t('settings.license.registerCode')} hint={t('settings.license.ui.connect.registerCodeHint')}>
                <input className={inputCls + ' font-mono'} type="text" required autoComplete="off" spellCheck={false} maxLength={64} autoFocus
                  value={code} onChange={(e) => setCode(e.currentTarget.value)} />
              </FormRow>
            )}
            {step === 3 && (
              <>
                <FormRow label={t('settings.license.ui.connect.fingerprintLabel')} hint={t('settings.license.ui.connect.fingerprintHint')}>
                  <input className={inputCls + ' font-mono'} type="text" required autoComplete="off" maxLength={64} spellCheck={false} autoFocus
                    value={fingerprint} onChange={(e) => setFingerprint(e.currentTarget.value)}
                    placeholder={t('settings.license.registerFingerprintPlaceholder')} />
                </FormRow>
                {fingerprint.trim() !== '' && normalized === '' && (
                  <p role="alert" className="text-[13px] text-danger">{t('settings.license.registerFingerprintInvalid')}</p>
                )}
                {normalized !== '' && (
                  <p className="break-all font-mono text-[12px] text-ink-2" data-testid="normalized-authority-fingerprint">
                    {formatAuthorityFingerprint(normalized)}
                  </p>
                )}
                <dl className="grid grid-cols-[120px_1fr] gap-y-1.5 text-[13px]">
                  <dt className="text-ink-3">{t('settings.license.ui.server')}</dt><dd className="break-all font-mono">{host}</dd>
                  {installId && <><dt className="text-ink-3">{t('settings.license.ui.installId')}</dt><dd className="break-all font-mono">{installId}</dd></>}
                </dl>
                <label className="flex items-start gap-2 text-[13px]">
                  <input type="checkbox" className="mt-0.5" required checked={consent} onChange={(e) => setConsent(e.currentTarget.checked)} />
                  <span>{t('settings.license.registerConsent')}</span>
                </label>
              </>
            )}
          </>
        ) : (
          <div className="grid gap-4">
            <FormRow label={t('settings.license.server')} hint={mode === 'switch' ? t('settings.license.ui.connect.switchHint') : t('settings.license.ui.connect.activateHint')}>
              <input className={inputCls} type="url" required placeholder="https://" autoComplete="off" autoFocus
                value={url} onChange={(e) => setUrl(e.currentTarget.value)} />
            </FormRow>
            {urlProblem}
            <FormRow label={t('settings.license.code')} hint={mode === 'switch' ? t('settings.license.ui.connect.switchCodeHint') : t('settings.license.ui.connect.activateCodeHint')}>
              <input className={inputCls + ' font-mono'} type="text" required={mode === 'activate'} autoComplete="off" spellCheck={false} maxLength={256}
                value={code} onChange={(e) => setCode(e.currentTarget.value)} />
            </FormRow>
          </div>
        )}
        {error && <p role="alert" className="rounded-ctl bg-danger-soft px-3 py-2 text-[13px] text-danger">{error}</p>}
      </form>
    </Modal>
  )
}
