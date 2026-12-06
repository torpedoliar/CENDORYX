import { useEffect, useRef, useState } from 'react'
import { AlertTriangle, Archive, Loader2, Lock, RotateCcw, Trash2, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button, Card, MechLabel, cx } from '../../components/ui'
import { dispatchDeviceCommand, retireDevice, type ApiDeviceDetail } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { useToast } from '../../app/toast'
import { newIdempotencyKey } from './LiveCommandsPanel'

type ReleaseOption = 'retire' | 'wipe' | 'lock'

export function ReleaseDeviceModal({
  base,
  device,
  credentials,
  canRetire,
  canCommand,
  initialOption,
  onClose,
  onRetired,
  onCommandDispatched,
}: {
  base: string
  device: ApiDeviceDetail
  credentials: RequestCredentials
  canRetire: boolean
  canCommand: boolean
  initialOption?: ReleaseOption
  onClose: () => void
  onRetired: () => void
  onCommandDispatched: (kind: 'wipe' | 'lock') => void
}) {
  const { t } = useTranslation()
  const toast = useToast()

  const defaultOption: ReleaseOption = initialOption ?? (canRetire ? 'retire' : 'lock')
  const [option, setOption] = useState<ReleaseOption>(defaultOption)
  const [typed, setTyped] = useState('')
  const [wipeCountdown, setWipeCountdown] = useState<number | null>(null)
  const [busy, setBusy] = useState(false)
  const [errorMsg, setErrorMsg] = useState<string | null>(null)

  const expected = (device.serial_number ?? '').trim() || device.id
  const confirmMatched = typed.trim() === expected

  const executeWipeRef = useRef<() => Promise<void>>(async () => {})
  executeWipeRef.current = async () => {
    setBusy(true)
    setErrorMsg(null)
    try {
      await dispatchDeviceCommand(
        base,
        device.id,
        { type: 'wipe', confirm: expected, retireOnWipe: true },
        newIdempotencyKey(),
        { credentials },
      )
      toast({ tone: 'ok', title: t('device.releaseModal.wipeQueued') })
      onCommandDispatched('wipe')
      onClose()
    } catch (e) {
      setErrorMsg(formatUserError(e, t, 'device.releaseModal.wipeDispatchError'))
    } finally {
      setBusy(false)
    }
  }

  useEffect(() => {
    if (wipeCountdown === null) return
    if (wipeCountdown <= 0) {
      setWipeCountdown(null)
      void executeWipeRef.current()
      return
    }
    const id = setTimeout(() => setWipeCountdown((n) => (n === null ? null : n - 1)), 1000)
    return () => clearTimeout(id)
  }, [wipeCountdown])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !busy && wipeCountdown === null) onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [busy, wipeCountdown, onClose])

  const selectOption = (next: ReleaseOption) => {
    if (busy || wipeCountdown !== null) return
    setOption(next)
    setTyped('')
    setErrorMsg(null)
  }

  const submitRetire = async () => {
    if (!canRetire || !confirmMatched || busy) return
    setBusy(true)
    setErrorMsg(null)
    try {
      const out = await retireDevice(base, device.id, { credentials })
      toast({ tone: 'ok', title: t('device.retireDone', { commands: out.commands_cancelled, shifts: out.shifts_closed }) })
      onRetired()
      onClose()
    } catch (e) {
      setErrorMsg(formatUserError(e, t, 'device.retireError'))
    } finally {
      setBusy(false)
    }
  }

  const submitLock = async () => {
    if (!canCommand || busy) return
    setBusy(true)
    setErrorMsg(null)
    try {
      await dispatchDeviceCommand(base, device.id, { type: 'lock' }, newIdempotencyKey(), { credentials })
      toast({ tone: 'ok', title: t('device.releaseModal.lockQueued') })
      onCommandDispatched('lock')
      onClose()
    } catch (e) {
      setErrorMsg(formatUserError(e, t, 'device.releaseModal.lockError'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
      role="dialog"
      aria-modal="true"
      aria-labelledby="release-device-title"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy && wipeCountdown === null) onClose()
      }}
    >
      <Card className="w-full max-w-xl overflow-hidden shadow-lg">
        <div className="flex items-center gap-2 border-b border-line bg-sunken px-5 py-3">
          <Archive className="size-4 text-ink-3" aria-hidden />
          <span id="release-device-title"><MechLabel>{t('device.releaseModal.title')}</MechLabel></span>
          <button
            type="button"
            disabled={busy || wipeCountdown !== null}
            onClick={onClose}
            aria-label={t('confirm.cancel')}
            className="ml-auto rounded-ctl p-1 text-ink-3 hover:bg-surface hover:text-ink"
          >
            <X className="size-4" />
          </button>
        </div>

        <div className="space-y-4 p-5 text-[13px]">
          <p className="text-ink-2">{t('device.releaseModal.subtitle')}</p>

          <div role="radiogroup" aria-label={t('device.releaseModal.title')} className="space-y-2">
            {(
              [
                {
                  id: 'retire' as const,
                  enabled: canRetire,
                  icon: <Archive className="size-4 text-ink-2" />,
                  title: t('device.releaseModal.optionRetireTitle'),
                  desc: t('device.releaseModal.optionRetireDesc'),
                },
                {
                  id: 'wipe' as const,
                  enabled: canRetire && canCommand,
                  icon: <Trash2 className="size-4 text-danger" />,
                  title: t('device.releaseModal.optionWipeTitle'),
                  desc: t('device.releaseModal.optionWipeDesc'),
                },
                {
                  id: 'lock' as const,
                  enabled: canCommand,
                  icon: <Lock className="size-4 text-ink-2" />,
                  title: t('device.releaseModal.optionLockTitle'),
                  desc: t('device.releaseModal.optionLockDesc'),
                },
              ] as const
            ).map((choice) => {
              const selected = option === choice.id
              return (
                <button
                  key={choice.id}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  disabled={!choice.enabled || busy || wipeCountdown !== null}
                  onClick={() => selectOption(choice.id)}
                  className={cx(
                    'flex w-full items-start gap-3 rounded-ctl border p-3 text-left transition-colors',
                    !choice.enabled && 'cursor-not-allowed opacity-50',
                    selected
                      ? choice.id === 'wipe'
                        ? 'border-danger bg-danger-soft/40'
                        : 'border-graphite bg-sunken'
                      : 'border-line bg-surface hover:border-line-strong',
                  )}
                >
                  <span className="mt-0.5 shrink-0">{choice.icon}</span>
                  <span className="min-w-0 flex-1">
                    <span className={cx('block font-semibold', choice.id === 'wipe' ? 'text-danger' : 'text-ink')}>
                      {choice.title}
                    </span>
                    <span className="mt-0.5 block text-[12px] text-ink-2">{choice.desc}</span>
                  </span>
                </button>
              )
            })}
          </div>

          {!canRetire && (option === 'retire' || option === 'wipe') && (
            <p className="text-[12px] text-ink-3">{t('device.releaseModal.noRetirePerm')}</p>
          )}

          {option === 'retire' && canRetire && (
            <div className="space-y-3 rounded-ctl border border-line bg-sunken p-3.5">
              <p className="text-[12px] text-ink-2">{t('device.liveRetireBody')}</p>
              <p
                className="rounded-ctl border border-line bg-surface px-3 py-2 text-[12px] text-ink-2"
                data-testid="modal-retire-reprovision-guidance"
              >
                {t('device.retiredReprovisionHint')}
              </p>
              <label className="block space-y-1.5">
                <span className="block text-[12px] text-ink-2">
                  {t('device.releaseModal.confirmSerialLabel', { expected })}
                </span>
                <input
                  value={typed}
                  onChange={(e) => setTyped(e.target.value)}
                  disabled={busy}
                  spellCheck={false}
                  autoComplete="off"
                  placeholder={expected}
                  className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[13px] text-ink outline-none focus:border-ink"
                />
              </label>
            </div>
          )}

          {option === 'wipe' && canRetire && canCommand && (
            <div className="overflow-hidden rounded-ctl border border-danger/30 bg-danger-soft">
              <div className="hazard h-1.5" aria-hidden />
              <div className="space-y-3 p-3.5">
                <div className="flex items-start gap-2 text-[12px] font-semibold text-danger">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden />
                  <span>{t('device.wipeBody')}</span>
                </div>
                <label className="block space-y-1.5">
                  <span className="block text-[12px] text-danger">
                    {t('device.releaseModal.confirmSerialLabel', { expected })}
                  </span>
                  <input
                    value={typed}
                    onChange={(e) => setTyped(e.target.value)}
                    disabled={busy || wipeCountdown !== null}
                    spellCheck={false}
                    autoComplete="off"
                    placeholder={expected}
                    className="h-9 w-full rounded-ctl border border-danger/40 bg-surface px-3 font-mono text-[13px] text-ink outline-none focus:border-danger"
                  />
                </label>

                {wipeCountdown !== null && (
                  <div className="rounded-ctl border border-danger/40 bg-surface px-3 py-2.5" role="alert">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[13px] font-semibold text-danger">
                        {t('device.wipeIn', { s: wipeCountdown })}
                      </span>
                      <Button size="sm" variant="primary" onClick={() => setWipeCountdown(null)}>
                        <RotateCcw className="size-3.5" />
                        {t('device.undo')}
                      </Button>
                    </div>
                    <progress className="mt-2 h-1.5 w-full accent-[var(--danger)]" max={5} value={wipeCountdown} />
                  </div>
                )}
              </div>
            </div>
          )}

          {option === 'lock' && (
            <div className="rounded-ctl border border-line bg-sunken px-3 py-2.5 text-[12px] text-ink-2">
              {t('device.releaseModal.lockNote')}
            </div>
          )}

          {errorMsg && (
            <div role="alert" className="rounded-ctl border border-danger/30 bg-danger-soft px-3 py-2 text-[12px] text-danger">
              {errorMsg}
            </div>
          )}

          <div className="flex items-center justify-end gap-2 border-t border-line pt-4">
            <Button size="sm" disabled={busy || wipeCountdown !== null} onClick={onClose}>
              {t('confirm.cancel')}
            </Button>
            {option === 'retire' && (
              <Button size="sm" variant="danger" disabled={busy || !canRetire || !confirmMatched} onClick={() => void submitRetire()}>
                {busy ? <Loader2 className="size-3.5 animate-spin" /> : <Archive className="size-3.5" />}
                {t('device.releaseModal.retireSubmit')}
              </Button>
            )}
            {option === 'wipe' && (
              <Button
                size="sm"
                variant="danger"
                disabled={busy || !canRetire || !canCommand || !confirmMatched || wipeCountdown !== null}
                onClick={() => setWipeCountdown(5)}
              >
                {busy ? <Loader2 className="size-3.5 animate-spin" /> : <Trash2 className="size-3.5" />}
                {t('device.releaseModal.wipeSubmit')}
              </Button>
            )}
            {option === 'lock' && (
              <Button size="sm" variant="primary" disabled={busy || !canCommand} onClick={() => void submitLock()}>
                {busy ? <Loader2 className="size-3.5 animate-spin" /> : <Lock className="size-3.5" />}
                {t('device.releaseModal.lockSubmit')}
              </Button>
            )}
          </div>
        </div>
      </Card>
    </div>
  )
}
