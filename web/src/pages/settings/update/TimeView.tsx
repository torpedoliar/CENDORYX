import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ArrowLeft, Clock, Moon, Play, Zap } from 'lucide-react'
import { Button, Card, CardHead, cx, langOf, windowFrom, windowHours, type Lang } from './shared'
import type { ApiInstanceUpdatesResponse, ApiUpdateApproval } from '../../../lib/api'
import { clockSkewed } from '../../../lib/notifications'
import type { ApproveResult } from './useUpdateGuide'

/** "Pilih waktu dan setuju": tonight's window or now, the agreement, and the approve button. */
export function TimeView({ data, version, releaseId, bundleSha, source, changing, onBack, onApprove }: {
  data: ApiInstanceUpdatesResponse | null
  version: string
  releaseId?: string
  bundleSha?: string
  source: 'server' | 'file'
  changing?: boolean
  onBack: () => void
  onApprove: (when: 'now' | 'window', target: { version: string; release_id?: string; bundle_sha256?: string }) => Promise<ApproveResult>
}) {
  const { t, i18n } = useTranslation()
  const lang: Lang = langOf(i18n.language)
  const [when, setWhen] = useState<'window' | 'now'>('window')
  const [agree, setAgree] = useState(false)
  const [agreeErr, setAgreeErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [info, setInfo] = useState('')
  const agreeRef = useRef<HTMLInputElement>(null)
  const alive = useRef(true)
  useEffect(() => () => { alive.current = false }, [])

  const security = Boolean(data?.offer?.security) && (!releaseId || data?.offer?.release_id === releaseId)
  const skew = clockSkewed(data)
  const offlineSkew = skew && (source === 'file' || !!data?.offer?.reason_code)
  const win = data ? windowHours(data, lang) : { from: '01.00', to: '04.00', tz: 'WIB' }
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)

  const submit = async () => {
    if (busy) return
    if (!agree) { setAgreeErr(k('time.agreeError')); agreeRef.current?.focus(); return }
    if (when === 'window' && offlineSkew) { setErr(k('time.clockSkew')); return }
    setBusy(true); setErr(''); setInfo('')
    const r = await onApprove(when, { version, release_id: releaseId, bundle_sha256: bundleSha })
    if (!alive.current) return
    setBusy(false)
    if (r.ok) return
    if (r.kind === 'error') { setErr(k('common.approveFailed')); return }
    if (r.status === 'already_approved' && r.approval) {
      setInfo(k('common.alreadyApproved', { v: r.approval.version, who: r.approval.approved_by || '—' }))
      return
    }
    if (r.status === 'checks_failed') { setErr(k('common.checksFailed')); onBack(); return }
    if (r.status === 'version_changed') { setErr(k('common.versionChanged')); return }
    if (r.status === 'update_running') { setErr(k('common.updateRunning')); return }
    setErr(k('common.approveFailed'))
  }

  const opt = (id: 'window' | 'now', Icon: typeof Moon, title: string, text: string, badge: React.ReactNode) => (
    <label className={cx('flex cursor-pointer items-start gap-3 rounded-card border p-4', when === id ? 'border-graphite bg-sunken/60' : 'border-line-strong bg-surface')}>
      <input type="radio" name="upd-when" value={id} checked={when === id} onChange={() => setWhen(id)} className="mt-1 size-[18px] shrink-0 accent-[var(--graphite)]" />
      <span className="min-w-0 flex-1">
        <span className="flex flex-wrap items-center gap-2 text-[15px] font-bold"><Icon className="size-4 shrink-0" aria-hidden />{title}{badge}</span>
        <span className="mt-0.5 block text-[14px] text-ink-2">{text}</span>
      </span>
    </label>
  )

  return (
    <div className="space-y-4">
      {changing && <p className="text-[14px] font-semibold text-ink-2">{k('time.changing', { v: version })}</p>}
      <Card>
        <CardHead icon={Clock} tone="warn" title={k('time.title')} />
        <fieldset className="space-y-2 p-3 sm:p-4">
          <legend className="sr-only">{k('time.legend')}</legend>
          {opt('window', Moon, k('time.night', { from: win.from, to: win.to }), k('time.nightText', { tz: win.tz }),
            !security ? <span className="inline-flex h-6 items-center rounded-tile border border-current/15 bg-ok-soft px-2 text-[12px] font-semibold text-ok">{k('time.recommended')}</span> : null)}
          {opt('now', Zap, k('time.now'), k('time.nowText'),
            security ? <span className="inline-flex h-6 items-center rounded-tile border border-current/15 bg-danger-soft px-2 text-[12px] font-semibold text-danger">{k('time.recommendedSecurity')}</span> : null)}
        </fieldset>
        {offlineSkew && when === 'window' && <p role="alert" className="mx-3 mb-3 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[14px] text-safety-ink sm:mx-4">{k('time.clockSkew')}</p>}
        <div className="border-t border-line p-4 sm:p-5">
          <label className="flex cursor-pointer items-start gap-3 text-[14px]">
            <input ref={agreeRef} type="checkbox" checked={agree} aria-describedby={agreeErr ? 'upd-agree-err' : undefined}
              onChange={(e) => { setAgree(e.target.checked); setAgreeErr('') }} className="mt-0.5 size-[18px] shrink-0 accent-[var(--graphite)]" />
            <span><strong>{k('time.agreeBold', { v: version })}</strong>{k('time.agreeText')}</span>
          </label>
          {agreeErr && <p id="upd-agree-err" role="alert" className="mt-2 text-[14px] font-semibold text-danger">{agreeErr}</p>}
        </div>
      </Card>
      {info && <p role="status" className="rounded-ctl border border-info/30 bg-info-soft px-3 py-2 text-[14px] text-info">{info}</p>}
      {err && <p role="alert" className="rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2 text-[14px] text-danger">{err}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="safety" size="lg" disabled={busy} onClick={() => void submit()}>
          {when === 'window' ? <Clock className="size-4" aria-hidden /> : <Play className="size-4" aria-hidden />}
          {when === 'window' ? k('time.agreeSchedule') : k('time.agreeStart')}
        </Button>
        <Button type="button" size="lg" onClick={onBack}><ArrowLeft className="size-4" aria-hidden />{k('time.back')}</Button>
      </div>
      <p className="text-[13px] text-ink-3">{k('time.never')}</p>
    </div>
  )
}

/** "Sudah dijadwalkan": the schedule, who approved it, and cancel / change time. */
export function ScheduledView({ data, onHome, onChangeTime, onCancel }: {
  data: ApiInstanceUpdatesResponse | null
  onHome: () => void
  onChangeTime: () => Promise<void> | void
  onCancel: () => Promise<{ ok: boolean; status?: string }>
}) {
  const { t, i18n } = useTranslation()
  const lang: Lang = langOf(i18n.language)
  const a = data?.approval as ApiUpdateApproval | undefined
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')
  const [info, setInfo] = useState('')
  const alive = useRef(true)
  useEffect(() => () => { alive.current = false }, [])
  if (!a) return null
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const tz = a.timezone || 'Asia/Jakarta'
  const win = windowFrom(a.start_at, a.deadline_at, tz, lang)
  const cancel = async () => {
    setBusy('cancel'); setErr(''); setInfo('')
    const r = await onCancel()
    if (!alive.current) return
    setBusy('')
    if (r.ok) { setInfo(k('scheduled.cancelled')); return }
    setErr(r.status === 'already_started' ? k('scheduled.cancelStarted') : k('scheduled.cancelFailed'))
  }
  const change = async () => {
    setBusy('change'); setErr('')
    await onChangeTime()
    if (alive.current) setBusy('')
  }
  return (
    <div className="space-y-4">
      <div role="status" className="flex items-center gap-3 rounded-card border border-line bg-info-soft px-4 py-3">
        <Clock className="size-5 shrink-0 text-info" aria-hidden />
        <div className="min-w-0 flex-1">
          <p className="text-[15px] font-bold text-info">{k('scheduled.title', { from: win.from, to: win.to, tz: win.tz })}</p>
          <p className="text-[14px] text-ink">{k('scheduled.line', { v: a.version, who: a.approved_by || '—' })}</p>
        </div>
      </div>
      <Card>
        <div className="space-y-2 p-4 text-[14px] sm:p-5">
          <p>{k('scheduled.tomorrow')}</p>
          <p className="text-ink-2">{k('scheduled.recheck')}</p>
        </div>
      </Card>
      {info && <p role="status" className="rounded-ctl border border-ok/40 bg-ok-soft px-3 py-2 text-[14px] text-ok">{info}</p>}
      {err && <p role="alert" className="rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2 text-[14px] text-danger">{err}</p>}
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="primary" size="lg" onClick={onHome}>{k('scheduled.home')}</Button>
        <Button type="button" size="lg" disabled={busy !== ''} onClick={() => void change()}>{k('scheduled.changeTime')}</Button>
        <Button type="button" size="lg" disabled={busy !== ''} onClick={() => void cancel()}>
          {busy === 'cancel' ? k('scheduled.cancelling') : k('scheduled.cancel')}
        </Button>
      </div>
    </div>
  )
}
