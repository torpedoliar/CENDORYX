import { useCallback, useEffect, useRef, useState } from 'react'
import { AlertTriangle, Ban, RotateCcw } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '../../components/ui'
import { shortId } from '../../lib/api'

/**
 * Destructive action pattern (DESIGN.md): revoking a token happens in a hazard zone, needs the
 * token's short id typed back, then waits 5 seconds with Undo before anything reaches the server.
 */
export function useRevokeZone(revoke: (id: string) => Promise<void>) {
  const { t } = useTranslation()
  const [armed, setArmed] = useState<{ id: string; typed: string; countdown: number | null } | null>(null)
  const revokeRef = useRef(revoke)
  revokeRef.current = revoke
  useEffect(() => {
    if (!armed || armed.countdown === null) return
    if (armed.countdown <= 0) {
      const id = armed.id
      setArmed(null)
      void revokeRef.current(id)
      return
    }
    const timer = setTimeout(() => setArmed((a) => (a && a.countdown !== null ? { ...a, countdown: a.countdown - 1 } : a)), 1000)
    return () => clearTimeout(timer)
  }, [armed])

  const arm = useCallback((id: string) => setArmed({ id, typed: '', countdown: null }), [])
  const disarm = useCallback(() => setArmed(null), [])

  const zone = armed && (
    <div className="overflow-hidden rounded-ctl border border-danger/30 bg-danger-soft" data-testid="revoke-zone">
      <div className="hazard h-1.5" aria-hidden />
      <div className="px-3 py-2.5">
        <div className="flex items-start gap-1.5 text-[12px] font-semibold text-danger">
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" aria-hidden />{t('enrollLive.revokeConfirm')}
        </div>
        {armed.countdown === null ? (
          <div className="mt-2 flex flex-wrap items-end gap-2">
            <label className="flex min-w-[220px] flex-1 flex-col gap-1.5">
              <span className="label-mech text-danger">{t('enrollLive.revokeType', { id: shortId(armed.id) })}</span>
              <input
                value={armed.typed} autoFocus spellCheck={false} autoComplete="off"
                onChange={(e) => setArmed({ ...armed, typed: e.target.value })}
                className="h-10 w-full rounded-ctl border border-danger/40 bg-surface px-3 font-mono text-[13px] outline-none focus:border-danger"
              />
            </label>
            <Button size="sm" variant="danger" disabled={armed.typed.trim().toLowerCase() !== shortId(armed.id).toLowerCase()} onClick={() => setArmed({ ...armed, countdown: 5 })}>
              <Ban className="size-3.5" />{t('enrollLive.revoke')}
            </Button>
            <Button size="sm" variant="ghost" onClick={disarm}>{t('enrollLive.revokeCancel')}</Button>
          </div>
        ) : (
          <div className="mt-2" role="alert">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[13px] font-semibold text-danger">{t('enrollLive.revokeIn', { s: armed.countdown })}</span>
              <Button size="sm" variant="primary" onClick={disarm}><RotateCcw className="size-3.5" />{t('device.undo')}</Button>
            </div>
            <progress className="mt-2 h-1.5 w-full accent-[var(--danger)]" max={5} value={armed.countdown} />
          </div>
        )}
      </div>
    </div>
  )

  return { armedId: armed?.id ?? null, arm, disarm, zone }
}
