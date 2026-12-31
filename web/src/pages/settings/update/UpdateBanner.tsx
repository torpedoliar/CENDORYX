import { useEffect, useState } from 'react'
import { useNavigate } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import {
  ArrowRight, CircleAlert, CircleArrowUp, CircleCheck, Clock, LoaderCircle, ShieldAlert, TriangleAlert,
} from 'lucide-react'
import { Button, cx } from '../../../components/ui'
import { fetchInstanceUpdates, type ApiInstanceUpdatesResponse } from '../../../lib/api'
import { updateBanner, updateBannerPolls } from '../../../lib/notifications'
import { contactText, langOf, windowHours } from './shared'

/** Poll only while something is moving: a scheduled or running update changes without a reload. */
/**
 * The update line at the top of Beranda (contract 0.6.0, sample "1. Beranda"): one thing to do,
 * one button. Only a server admin sees it, because only they can approve an update.
 */
export function UpdateBanner({ base, instanceAdmin }: { base: string | null; instanceAdmin: boolean }) {
  const { t, i18n } = useTranslation()
  const navigate = useNavigate()
  const [data, setData] = useState<ApiInstanceUpdatesResponse | null>(null)

  useEffect(() => {
    if (!base || !instanceAdmin) { setData(null); return }
    let stopped = false
    let polling = true
    let timer = 0
    let ac = new AbortController()
    const load = async () => {
      ac.abort()
      ac = new AbortController()
      try {
        const res = await fetchInstanceUpdates(base, { credentials: 'include', signal: ac.signal })
        if (stopped) return
        setData(res)
        polling = updateBannerPolls(updateBanner(res))
        if (!polling) return
      } catch { /* keep what is on screen; the next tick retries */ }
      if (!stopped) timer = window.setTimeout(() => { if (!document.hidden) void load() }, 8000)
    }
    // A timer that fired in a hidden tab did not reschedule; coming back asks again at once.
    const onVisible = () => { if (!document.hidden && polling) void load() }
    document.addEventListener('visibilitychange', onVisible)
    void load()
    return () => { stopped = true; ac.abort(); window.clearTimeout(timer); document.removeEventListener('visibilitychange', onVisible) }
  }, [base, instanceAdmin])

  const b = updateBanner(data)
  if (!b || !instanceAdmin) return null
  const lang = langOf(i18n.language)
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.banner.' + key, args)
  const go = () => navigate({ to: '/settings', search: { tab: 'server', panel: 'updates' } })

  let tone: 'info' | 'danger' | 'warn' | 'ok' = 'info'
  let Icon = CircleArrowUp
  let title = ''
  let text = ''
  let extra = ''
  let label = ''
  let toneClass = 'border-line bg-info-soft'
  let textClass = 'text-info'
  if (b.kind === 'offer') {
    if (b.security) {
      tone = 'danger'; Icon = ShieldAlert; title = k('offerSecurity', { v: b.version }); text = k('offerSecurityText', { v: b.version })
      toneClass = 'border-danger/30 bg-danger-soft'; textClass = 'text-danger'
    } else if (!b.supported) {
      tone = 'danger'; Icon = TriangleAlert; title = k('offerUnsupported', { v: b.version }); text = k('offerUnsupportedText', { v: b.version })
      toneClass = 'border-danger/30 bg-danger-soft'; textClass = 'text-danger'
    } else if (b.level === 'danger') {
      tone = 'danger'; Icon = TriangleAlert; title = k('offerDanger', { v: b.version, n: b.days || 60 }); text = k('offerDangerText', { v: b.version })
      toneClass = 'border-danger/30 bg-danger-soft'; textClass = 'text-danger'
    } else if (b.level === 'warn') {
      tone = 'warn'; Icon = Clock; title = k('offerWarn', { v: b.version, n: b.days || 30 }); text = k('offerWarnText', { v: b.version })
      toneClass = 'border-safety/50 bg-safety-soft'; textClass = 'text-safety-ink'
    } else {
      Icon = CircleArrowUp; title = k('offerInfo', { v: b.version }); text = k('offerInfoText', { v: b.version })
    }
    label = k('see')
  } else if (b.kind === 'scheduled') {
    const win = windowHours(data!, lang)
    Icon = Clock; title = k('scheduled', { from: win.from, to: win.to }); text = k('scheduledText', { v: b.version }); label = k('seeSchedule')
  } else if (b.kind === 'running') {
    Icon = LoaderCircle; title = k('running'); text = k('runningText'); label = k('seeProgress')
  } else {
    const r = b.result
    if (r.kind === 'ok') {
      tone = 'ok'; Icon = CircleCheck; title = k('done', { v: r.to_version }); text = k('doneText'); label = k('seeResult')
      toneClass = 'border-line bg-ok-soft'; textClass = 'text-ok'
    } else if (r.kind === 'not_started') {
      tone = 'warn'; Icon = TriangleAlert; title = k('notStarted'); text = k('notStartedText'); label = k('seeResult')
      toneClass = 'border-safety/50 bg-safety-soft'; textClass = 'text-safety-ink'
    } else {
      tone = 'warn'; Icon = r.kind === 'help' ? TriangleAlert : CircleAlert; title = k('failed')
      text = r.kind === 'help' ? k('failedHelpText') : r.kind === 'restored' ? k('failedRestoredText', { from: r.from_version || data?.current_version || '?' }) : k('failedCheckText', { from: r.from_version || data?.current_version || '?' })
      if (r.kind === 'help') extra = contactText(data?.support, t)
      label = k('seeResult')
      if (r.kind === 'help') { toneClass = 'border-danger/30 bg-danger-soft'; textClass = 'text-danger'; tone = 'danger' }
      else { toneClass = 'border-safety/50 bg-safety-soft'; textClass = 'text-safety-ink' }
    }
  }
  return (
    <div role="status" data-testid="update-banner" data-kind={b.kind} className={cx('flex flex-wrap items-center gap-3 rounded-card border px-4 py-3', toneClass)}>
      <Icon className={cx('size-5 shrink-0', textClass, b.kind === 'running' && 'animate-spin')} aria-hidden />
      <div className="min-w-0 flex-1 basis-[220px]">
        <p className={cx('text-[15px] font-bold', textClass)}>{title}</p>
        <p className="text-[14px] text-ink">{text}</p>
        {extra && <p className="text-[14px] font-semibold text-ink">{extra}</p>}
      </div>
      <Button type="button" size="md" variant={tone === 'info' ? 'secondary' : 'primary'} onClick={go} data-testid="update-banner-go">
        {label}<ArrowRight className="size-3.5" aria-hidden />
      </Button>
    </div>
  )
}

