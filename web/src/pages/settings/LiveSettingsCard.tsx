import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { fmtDateTime } from '../../lib/format'
import { Button, Card, Led, Segmented } from '../../components/ui'
import { FormRow, inputCls } from '../../components/Modal'
import { fetchSettings, resolveApiBase, saveSettings, type ApiSettings } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { useSession } from '../../app/AuthSession'

/** One alert channel: deployment default, a tenant override, or explicitly off (T13). */
type Channel = { mode: 'default' | 'custom' | 'off'; value: string }

function channelOf(value: string | null): Channel {
  if (value == null) return { mode: 'default', value: '' }
  if (value === '') return { mode: 'off', value: '' }
  return { mode: 'custom', value }
}

function channelValue(c: Channel): string | null {
  if (c.mode === 'default') return null
  if (c.mode === 'off') return ''
  return c.value.trim()
}

/**
 * The server-backed settings (T13): the offline window and the alert destinations. The
 * SMTP/Telegram transport credentials stay deployment configuration; this card only decides
 * where a tenant's alerts go. Owner-only writes (settings.write), everyone else reads.
 */
export function LiveSettingsCard() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const canWrite = mode === 'api' && admin != null && admin.role === 'owner'
  const [loaded, setLoaded] = useState<ApiSettings | null>(null)
  const [threshold, setThreshold] = useState('')
  const [email, setEmail] = useState<Channel>({ mode: 'default', value: '' })
  const [telegram, setTelegram] = useState<Channel>({ mode: 'default', value: '' })
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [failure, setFailure] = useState('')

  const apply = useCallback((s: ApiSettings) => {
    setLoaded(s)
    setThreshold(s.offline_threshold_minutes == null ? '' : String(s.offline_threshold_minutes))
    setEmail(channelOf(s.alert_email_to))
    setTelegram(channelOf(s.alert_telegram_chat_id))
  }, [])

  useEffect(() => {
    if (!base || admin == null) return
    const c = new AbortController()
    fetchSettings(base, { signal: c.signal, credentials: 'include' })
      .then((s) => { if (!c.signal.aborted) apply(s) })
      .catch((e: unknown) => { if (!c.signal.aborted) setFailure(formatUserError(e, t, 'settings.live.loadError')) })
    return () => c.abort()
  }, [apply, base, admin, t])

  if (!base || admin == null) return null

  const save = async () => {
    if (!canWrite || busy) return
    setBusy(true)
    setMessage('')
    setFailure('')
    try {
      const n = threshold.trim() === '' ? null : Number(threshold)
      if (n != null && (!Number.isInteger(n) || n < 5 || n > 1440)) {
        setFailure(t('settings.live.thresholdRange'))
        return
      }
      const saved = await saveSettings(base, {
        offline_threshold_minutes: n,
        alert_email_to: channelValue(email),
        alert_telegram_chat_id: channelValue(telegram),
      }, 'include')
      apply(saved)
      setMessage(t('settings.live.saved'))
    } catch (e) {
      setFailure(formatUserError(e, t, 'settings.live.saveError'))
    } finally {
      setBusy(false)
    }
  }

  const ChannelEditor = ({ value, onChange, label, placeholder }: { value: Channel; onChange: (c: Channel) => void; label: string; placeholder: string }) => (
    <div className="space-y-2">
      <Segmented label={label} value={value.mode} onChange={(m) => onChange({ mode: m as Channel['mode'], value: value.value })}
        options={[
          { value: 'default', label: t('settings.live.channelDefault') },
          { value: 'custom', label: t('settings.live.channelCustom') },
          { value: 'off', label: t('settings.live.channelOff') },
        ]} />
      {value.mode === 'default' && loaded?.default_recipients_apply === false && (
        <p className="flex items-start gap-2 text-[13px] text-ink-2">
          <Led tone="warning" size={7} />{t('settings.live.noRecipient')}
        </p>
      )}
      {value.mode === 'custom' && (
        <input className={inputCls} value={value.value} placeholder={placeholder} disabled={!canWrite}
          onChange={(e) => onChange({ mode: 'custom', value: e.target.value })} aria-label={label} />
      )}
    </div>
  )

  return (
    <div className="mx-auto max-w-[1180px] px-4 pb-5 sm:px-6">
      <Card className="p-5 sm:p-6">
        <div className="flex flex-wrap items-center gap-2">
          <h2 className="title-card">{t('settings.live.title')}</h2>
          {loaded?.updated_at && (
            <span className="ml-auto text-[12px] text-ink-3">
              {t('settings.live.updated', { who: loaded.updated_by || '—', when: fmtDateTime(Date.parse(loaded.updated_at)) })}
            </span>
          )}
        </div>
        <p className="mt-1 text-[13px] text-ink-3">{t('settings.live.hint')}</p>
        {failure && <p role="alert" className="mt-3 text-[13px] text-danger">{failure}</p>}
        {loaded == null && !failure && <p className="mt-3 text-[13px] text-ink-3">{t('settings.live.loading')}</p>}
        {loaded != null && (
          <div className="mt-4 grid gap-5 lg:grid-cols-3">
            <FormRow label={t('settings.live.threshold')} hint={t('settings.live.thresholdHint', { n: loaded.default_offline_threshold_minutes })}>
              <input className={inputCls} type="number" min={5} max={1440} value={threshold} disabled={!canWrite}
                placeholder={String(loaded.default_offline_threshold_minutes)}
                onChange={(e) => { setThreshold(e.target.value); setMessage('') }} aria-label={t('settings.live.threshold')} />
            </FormRow>
            <FormRow label={t('settings.live.email')}>
              <ChannelEditor value={email} onChange={(c) => { setEmail(c); setMessage('') }} label={t('settings.live.email')} placeholder="ops@example.com" />
            </FormRow>
            <FormRow label={t('settings.live.telegram')}>
              <ChannelEditor value={telegram} onChange={(c) => { setTelegram(c); setMessage('') }} label={t('settings.live.telegram')} placeholder="-100123456789" />
            </FormRow>
          </div>
        )}
        <div className="mt-4 flex flex-wrap items-center gap-3 border-t border-line pt-3">
          <p className="text-[13px] text-ink-3">{canWrite ? t('settings.live.ownerNote') : t('settings.live.readOnly')}</p>
          <span className="ml-auto text-[13px] text-ink-2" role="status" aria-live="polite">{message}</span>
          <Button variant="primary" onClick={() => void save()} disabled={!canWrite || busy || loaded == null}>{t('settings.live.saveButton')}</Button>
        </div>
      </Card>
    </div>
  )
}
