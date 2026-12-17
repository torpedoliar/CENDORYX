import { useEffect, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, Link2 } from 'lucide-react'
import { Button } from '../../components/ui'
import { FormRow, Modal, inputCls } from '../../components/Modal'
import { formatAuthorityFingerprint, normalizeAuthorityFingerprint } from '../../lib/api'

type Props = {
  open: boolean
  busy: boolean
  /** Server message for the last failed attempt (trust refusals included). */
  error: string
  installId: string
  onClose: () => void
  /** Resolves true when the registration was saved. The caller owns the apply/confirm logic. */
  onRegister: (body: { url: string; code: string; fingerprint: string }) => Promise<boolean>
  onOffline: () => void
}

/**
 * "Connect to License Server" wizard (mockup M2). The security contract of the old inline
 * form is unchanged: a registration needs a URL, the one-time code, a 64-hex authority
 * fingerprint the admin compared out of band, and an explicit consent.
 */
export function LicenseConnectDialog({ open, busy, error, installId, onClose, onRegister, onOffline }: Props) {
  const { t } = useTranslation()
  const [step, setStep] = useState(1)
  const [url, setUrl] = useState('')
  const [code, setCode] = useState('')
  const [fingerprint, setFingerprint] = useState('')
  const [consent, setConsent] = useState(false)
  useEffect(() => {
    if (open) return
    setStep(1); setUrl(''); setCode(''); setFingerprint(''); setConsent(false)
  }, [open])

  const normalized = normalizeAuthorityFingerprint(fingerprint)
  const stepOk = step === 1 ? url.trim() !== '' : step === 2 ? code.trim() !== '' : normalized !== '' && consent
  const steps = [t('settings.license.ui.connect.step1'), t('settings.license.ui.connect.step2'), t('settings.license.ui.connect.step3')]

  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (!stepOk || busy) return
    if (step < 3) { setStep(step + 1); return }
    const ok = await onRegister({ url: url.trim(), code: code.trim(), fingerprint: normalized })
    // The code is single-use: drop it after any attempt, keep the rest for a retry.
    setCode('')
    if (!ok) setStep(3)
  }

  let host = url.trim()
  try { host = new URL(host).host } catch { /* show what was typed */ }

  return (
    <Modal open={open} onClose={onClose} closeDisabled={busy} width={720} title={
      <span className="flex items-center gap-2.5"><Link2 className="size-4 text-info" />{t('settings.license.ui.connect.title')}</span>
    } footer={
      <>
        <button type="button" className="mr-auto text-[13px] text-info underline" onClick={onOffline} disabled={busy}>
          {t('settings.license.ui.connect.offlineLink')}
        </button>
        {step > 1 && <Button type="button" disabled={busy} onClick={() => setStep(step - 1)}>{t('settings.license.ui.connect.back')}</Button>}
        <Button type="submit" form="license-connect-form" variant="primary" disabled={!stepOk || busy}>
          {step < 3 ? t('settings.license.ui.connect.next') : <><Link2 className="size-4" />{t('settings.license.ui.connect.submit')}</>}
        </Button>
      </>
    }>
      <form id="license-connect-form" className="grid gap-4" onSubmit={submit} data-testid="central-registration-form">
        <p className="text-[13px] text-ink-3">{t('settings.license.ui.connect.subtitle')}</p>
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
        {step === 2 && (
          <FormRow label={t('settings.license.registerCode')} hint={t('settings.license.ui.connect.registerCodeHint')}>
            <input className={inputCls + ' font-mono'} type="password" required autoComplete="off" maxLength={64} autoFocus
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
        {error && <p role="alert" className="rounded-ctl bg-danger-soft px-3 py-2 text-[13px] text-danger">{error}</p>}
      </form>
    </Modal>
  )
}
