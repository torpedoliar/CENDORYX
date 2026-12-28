import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { CheckCircle2, Upload } from 'lucide-react'
import { Button, MechLabel } from '../../components/ui'
import { fetchAgentAPK, uploadAgentAPK, type ApiAgentAPK } from '../../lib/api'
import { fmtDateTime } from '../../lib/format'
import { formatUserError } from '../../lib/errors'

type Channel = 'none' | 'pilot' | 'stable'

/**
 * The provisioning agent APK (pilot plan Task 4). The server reads the version and the
 * signing certificate itself, so new QR codes carry the download URL and the checksum the
 * setup wizard of a factory-reset device needs; nobody computes a checksum by hand.
 */
export function AgentApkPanel({ base }: { base: string }) {
  const { t } = useTranslation()
  const [apk, setApk] = useState<ApiAgentAPK | null>(null)
  const [file, setFile] = useState<File | null>(null)
  const [channel, setChannel] = useState<Channel>('stable')
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [failure, setFailure] = useState('')
  const input = useRef<HTMLInputElement>(null)

  useEffect(() => {
    const c = new AbortController()
    fetchAgentAPK(base, { signal: c.signal, credentials: 'include' })
      .then((a) => { if (!c.signal.aborted) setApk(a) })
      .catch((e: unknown) => { if (!c.signal.aborted) setFailure(formatUserError(e, t, 'instance.agent.loadError')) })
    return () => c.abort()
  }, [base, t])

  const upload = async () => {
    if (!file || busy) return
    setBusy(true); setMessage(''); setFailure('')
    try {
      const a = await uploadAgentAPK(base, file, channel, 'include')
      setApk(a)
      setFile(null)
      if (input.current) input.current.value = ''
      setMessage(a.catalog_release_id ? t('instance.agent.uploadedPublished', { channel: t(channel === 'pilot' ? 'releases.live.channelPilot' : 'releases.live.channelStable') })
        : a.catalog_note ? t('instance.agent.uploadedNote', { note: a.catalog_note }) : t('instance.agent.uploaded'))
    } catch (e) {
      setFailure(formatUserError(e, t, 'instance.agent.uploadError'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="mt-4 grid gap-6 lg:grid-cols-2">
      <div className="space-y-3">
        <MechLabel>{t('instance.agent.current')}</MechLabel>
        {apk == null && !failure && <p className="text-[13px] text-ink-3">{t('instance.loading')}</p>}
        {apk && !apk.present && <p className="text-[13px] text-ink-2" data-testid="agent-apk-none">{t('instance.agent.none')}</p>}
        {apk?.present && (
          <>
            <p className="flex items-start gap-1.5 rounded-ctl border border-line bg-sunken px-3 py-2 text-[12px] text-ink-2">
              <CheckCircle2 className="mt-[1px] size-3.5 shrink-0" aria-hidden />{t('instance.agent.ready')}
            </p>
            <dl className="grid gap-x-4 gap-y-1 text-[12px] sm:grid-cols-[max-content_1fr]">
              <dt className="text-ink-3">{t('instance.agent.version')}</dt>
              <dd className="font-mono" data-testid="agent-apk-version">{apk.version_name} ({apk.version_code})</dd>
              <dt className="text-ink-3">{t('instance.agent.package')}</dt>
              <dd className="font-mono">{apk.package}</dd>
              <dt className="text-ink-3">{t('instance.agent.checksum')}</dt>
              <dd className="break-all font-mono" data-testid="agent-apk-checksum">{apk.signature_checksum}</dd>
              <dt className="text-ink-3">{t('instance.agent.url')}</dt>
              <dd className="break-all font-mono" data-testid="agent-apk-url">{apk.download_url}</dd>
              <dt className="text-ink-3">{t('instance.agent.size')}</dt>
              <dd>{((apk.size_bytes ?? 0) / 1048576).toFixed(1)} MiB · v{apk.signature_scheme}</dd>
              <dt className="text-ink-3">{t('instance.agent.uploadedAt')}</dt>
              <dd>{apk.uploaded_at ? fmtDateTime(Date.parse(apk.uploaded_at)) : '—'} · {apk.uploaded_by}</dd>
            </dl>
          </>
        )}
      </div>
      <div className="space-y-3">
        <MechLabel>{t('instance.agent.uploadTitle')}</MechLabel>
        <input ref={input} type="file" accept=".apk,application/vnd.android.package-archive" aria-label={t('instance.agent.file')}
          className="block w-full text-[13px]" onChange={(e) => { setFile(e.target.files?.[0] ?? null); setMessage(''); setFailure('') }} />
        <label className="flex flex-col gap-1.5">
          <span className="label-mech">{t('instance.agent.channel')}</span>
          <select value={channel} onChange={(e) => setChannel(e.target.value as Channel)} aria-label={t('instance.agent.channel')}
            className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink">
            <option value="stable">{t('instance.agent.channelStable')}</option>
            <option value="pilot">{t('instance.agent.channelPilot')}</option>
            <option value="none">{t('instance.agent.channelNone')}</option>
          </select>
        </label>
        <p className="text-[12px] text-ink-3">{t('instance.agent.note')}</p>
        <Button type="button" variant="primary" disabled={!file || busy} onClick={() => void upload()}>
          <Upload className="size-4" />{busy ? t('instance.agent.uploading') : t('instance.agent.upload')}
        </Button>
        <p className="text-[13px] text-ink-2" role="status" aria-live="polite">{message}</p>
        {failure && <p role="alert" className="text-[13px] text-danger">{failure}</p>}
      </div>
    </div>
  )
}
