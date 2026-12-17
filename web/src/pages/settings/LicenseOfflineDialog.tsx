import { useTranslation } from 'react-i18next'
import { Download } from 'lucide-react'
import { Button } from '../../components/ui'
import { Modal } from '../../components/Modal'

type Props = {
  open: boolean
  busy: boolean
  base: string
  /** Current License Server URL when connected; uploading then disconnects (confirmed by the caller). */
  serverUrl: string
  message: string
  onClose: () => void
  onFile: (file: File) => void
}

/** Offline mode (mockup M2 offline): the existing request download + signed-file upload. */
export function LicenseOfflineDialog({ open, busy, base, serverUrl, message, onClose, onFile }: Props) {
  const { t } = useTranslation()
  return (
    <Modal open={open} onClose={onClose} closeDisabled={busy} width={560} title={t('settings.license.ui.offline.title')}
      footer={<Button type="button" onClick={onClose} disabled={busy}>{t('settings.license.ui.offline.close')}</Button>}>
      <div className="grid gap-4 text-[13px]">
        <p className="text-ink-2">{t('settings.license.ui.offline.desc')}</p>
        {serverUrl && <p className="rounded-ctl bg-safety-soft px-3 py-2 text-safety-ink">{t('settings.license.ui.offline.disconnectNote', { url: serverUrl })}</p>}
        <a className="inline-flex items-center gap-2 underline" href={`${base}/v1/instance/license/request`} download>
          <Download className="size-4" />{t('settings.license.export')}
        </a>
        <label className="grid gap-1.5"><span className="label-mech">{t('settings.license.import')}</span>
          <input type="file" accept=".json,application/json" disabled={busy} onChange={(e) => {
            const input = e.currentTarget
            const file = input.files?.[0]
            input.value = ''
            if (file) onFile(file)
          }} />
        </label>
        {message && <p role="status" className="text-ink-2">{message}</p>}
      </div>
    </Modal>
  )
}
