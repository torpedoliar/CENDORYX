import { useState } from 'react'
import { Archive, Loader2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button, Card, MechLabel } from '../../components/ui'
import { retireDevice, type ApiDeviceDetail } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { useSession } from '../../app/AuthSession'
import { useToast } from '../../app/toast'
import { fmtDateTime } from '../../lib/format'

/**
 * Retire a device (DELETE /v1/devices/{id}, migration 0038). Retiring revokes the device's
 * credentials, frees its license seat, closes an open shift and cancels queued commands; the
 * history stays. The handset is not touched, so the card says how to bring it back.
 * Shown to owner and admin only (devices.retire); the server enforces the same rule.
 */
export function LiveRetirePanel({ base, device, onRetired }: { base: string; device: ApiDeviceDetail; onRetired: () => void }) {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  const credentials: RequestCredentials = mode === 'api' ? 'include' : 'omit'

  if (device.retired_at) {
    return (
      <div role="status" className="mx-6 mb-4 space-y-2 rounded-card border border-line bg-sunken px-4 py-3 text-[13px] text-ink-2">
        <div className="flex items-center gap-2 font-semibold text-ink"><Archive className="size-4" aria-hidden />{t('device.retiredTitle')}</div>
        <p>{t('device.retiredBody', { time: fmtDateTime(Date.parse(device.retired_at)) })}</p>
        <p className="rounded-ctl border border-line bg-surface px-3 py-2 text-[12px] text-ink-2" data-testid="retired-reprovision-hint">
          {t('device.retiredReprovisionHint')}
        </p>
      </div>
    )
  }
  if (mode !== 'api' || !admin || (admin.role !== 'owner' && admin.role !== 'admin')) return null

  const expected = device.serial_number ?? device.id
  const retire = async () => {
    setBusy(true)
    try {
      const out = await retireDevice(base, device.id, { credentials })
      toast({ tone: 'ok', title: t('device.retireDone', { commands: out.commands_cancelled, shifts: out.shifts_closed }) })
      setTyped('')
      onRetired()
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t, 'device.retireError') })
    } finally {
      setBusy(false)
    }
  }

  return (
    <Card className="mx-6 mb-4 overflow-hidden">
      <div className="flex items-center gap-2 border-b border-line bg-sunken px-5 py-2.5">
        <Archive className="size-4 text-ink-3" aria-hidden />
        <MechLabel>{t('device.liveRetireTitle')}</MechLabel>
      </div>
      <div className="space-y-3 p-5 text-[13px] text-ink-2">
        <p>{t('device.liveRetireBody')}</p>
        <p className="rounded-ctl border border-line bg-sunken px-3 py-2 text-[12px] text-ink-2" data-testid="retire-reprovision-guidance">
          {t('device.retiredReprovisionHint')}
        </p>
        <label htmlFor="retire-confirm" className="block">
          {t('device.retireConfirm')} <span className="font-mono font-medium text-ink">{expected}</span>
        </label>
        <input id="retire-confirm" value={typed} onChange={(e) => setTyped(e.target.value)} spellCheck={false} autoComplete="off"
          placeholder={expected}
          className="h-9 w-full max-w-md rounded-ctl border border-line bg-surface px-3 font-mono text-[13px] text-ink outline-none focus:border-ink-3" />
        <div>
          <Button variant="danger" disabled={busy || typed.trim() !== expected} onClick={() => void retire()}>
            {busy ? <Loader2 className="size-4 animate-spin" /> : <Archive className="size-4" />}{t('device.liveRetireBtn')}
          </Button>
        </div>
      </div>
    </Card>
  )
}
