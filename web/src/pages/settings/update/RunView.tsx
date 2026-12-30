import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Check, Clock, Info, LoaderCircle } from 'lucide-react'
import { Button, Card, CardHead, StatusBadge, Tile, copyText } from './shared'
import { Wordmark } from '../../../components/ui'
import { UPDATE_STEPS, WAIT_LONG_MS } from '../../../lib/notifications'
import { fmtNum } from '../../../lib/format'

type StepRow = { key: string; state: 'done' | 'run' | 'wait' }

/** The five steps of a run, as the screen shows them. On Windows the last readable step is
 * 'install' until the result is known; the three remaining are only marked done by success (contract 1.5). */
export function stepRows(step: string, osKnown = false): StepRow[] {
  const at = Math.max(0, UPDATE_STEPS.indexOf(step))
  return UPDATE_STEPS.map((key, i): StepRow => ({
    key,
    state: i < at ? 'done' : i === at ? 'run' : 'wait',
  })).map((r, i) => (osKnown && step === 'install' && i > 1 ? { ...r, state: 'wait' as const } : r))
}

export function RunView({ to, step, onHome }: { to: string; step: string; onHome: () => void }) {
  const { t } = useTranslation()
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const idx = Math.max(0, UPDATE_STEPS.indexOf(step))
  const rows = stepRows(step)
  const done = rows.filter((r) => r.state === 'done').length
  return (
    <div className="space-y-4">
      <Card>
        <CardHead
          icon={LoaderCircle} tone="warn" title={k('run.title', { v: to || '?' })}
          extra={<span className="text-[13px] font-semibold text-ink-2 tnum">{k('run.stepOf', { n: idx + 1 })}</span>}
        />
        <div className="p-4 sm:p-5">
          <div role="progressbar" aria-label={k('run.progress')} aria-valuemin={0} aria-valuemax={5} aria-valuenow={idx}
            className="h-2 overflow-hidden rounded-full bg-sunken">
            <div className="h-full rounded-full bg-safety transition-[width]" style={{ width: (idx + 0.5) * 20 + '%' }} />
          </div>
          <ul className="mt-2 divide-y divide-line">
            {rows.map((r) => {
              const tone = r.state === 'done' ? 'ok' : r.state === 'run' ? 'warn' : 'neutral'
              const Icon = r.state === 'done' ? Check : r.state === 'run' ? LoaderCircle : Clock
              const word = r.state === 'done' ? k('run.done') : r.state === 'run' ? k('run.running') : k('run.waiting')
              return (
                <li key={r.key} data-step={r.key} data-state={r.state} className="flex items-start gap-3 py-3">
                  <Tile tone={tone} icon={Icon} sm />
                  <div className="min-w-0 flex-1">
                    <p className={'text-[14px] ' + (r.state === 'run' ? 'font-bold' : 'font-semibold')}>{k('run.' + r.key + 'Title')}</p>
                    <p className="text-[13px] text-ink-2">{k('run.' + r.key + 'Text')}</p>
                  </div>
                  <StatusBadge tone={tone} busy={r.state === 'run'}>{word}</StatusBadge>
                </li>
              )
            })}
          </ul>
          <span className="sr-only" aria-live="polite">{k('run.' + (UPDATE_STEPS[idx] || 'verify') + 'Title')}</span>
          <span className="sr-only">{done}</span>
        </div>
      </Card>
      <div role="status" className="flex flex-wrap items-center gap-3 rounded-card border border-line bg-info-soft px-4 py-3">
        <Info className="size-5 shrink-0 text-info" aria-hidden />
        <div className="min-w-0 flex-1 basis-[220px]">
          <p className="text-[15px] font-bold text-info">{k('run.closeTitle')}</p>
          <p className="text-[14px] text-ink">{k('run.closeText')}</p>
        </div>
      </div>
      <div className="flex flex-wrap gap-2">
        <Button type="button" size="lg" onClick={onHome}>{k('run.home')}</Button>
      </div>
    </div>
  )
}

/** The standalone page while the server is reinstalled: no shell, because the server is down. */
export function WaitingPage({ since, installCode, onRetry }: { since: number; installCode: string; onRetry: () => void }) {
  const { t } = useTranslation()
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const [now, setNow] = useState(() => Date.now())
  const [copyMsg, setCopyMsg] = useState('')
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(id)
  }, [])
  const ms = Math.max(0, now - since)
  const long = ms >= WAIT_LONG_MS
  const mins = Math.floor(ms / 60_000)
  const secs = Math.floor(ms / 1000)
  const copy = async () => {
    const ok = await copyText(installCode)
    setCopyMsg(ok ? k('common.copied') : k('common.copyFailed', { code: installCode }))
  }
  return (
    <div ref={(el) => { if (el && !el.dataset.f) { el.dataset.f = '1'; el.focus({ preventScroll: true }) } }} role="dialog" aria-modal="true" aria-label={k(long ? 'waiting.titleLong' : 'waiting.title')} tabIndex={-1} className="fixed inset-0 z-50 flex items-center justify-center overflow-y-auto bg-paper px-4 py-10 outline-none">
      <div className="w-full max-w-[520px] rounded-dialog border border-line bg-surface p-6 text-center shadow-pop sm:p-8">
        <div className="flex justify-center"><Wordmark /></div>
        <h1 className="title-page mt-6" tabIndex={-1}>{k(long ? 'waiting.titleLong' : 'waiting.title')}</h1>
        <p className="mt-2 text-[15px] text-ink-2">{k(long ? 'waiting.textLong' : 'waiting.text')}</p>
        <p className="mt-4"><StatusBadge tone="warn" busy>{k(long ? 'waiting.badgeLong' : 'waiting.badge')}</StatusBadge></p>
        <p className="mt-2 text-[13px] text-ink-3 tnum">{long || mins >= 1 ? k('waiting.minutes', { n: fmtNum(mins) }) : k('waiting.seconds', { n: fmtNum(secs) })}</p>
        {long ? (
          <div className="mt-5 rounded-ctl bg-sunken p-4 text-left">
            <p className="text-[14px] font-bold">{k('waiting.todoTitle')}</p>
            <ol className="mt-1 list-decimal space-y-1 pl-5 text-[14px]">
              <li>{k('waiting.todo1')}</li>
              <li>{k('waiting.todo2')}</li>
              <li>{t('instance.updates.g.waiting.todo3', { code: installCode || k('common.noCode') })}</li>
            </ol>
          </div>
        ) : <p className="mt-4 text-[13px] text-ink-2">{k('waiting.phones')}</p>}
        <div className="mt-5 flex flex-wrap justify-center gap-2">
          <Button type="button" variant={long ? 'primary' : 'secondary'} onClick={onRetry}>{k('waiting.retry')}</Button>
          {long && <Button type="button" onClick={() => void copy()}>{k('common.copyCode')}</Button>}
        </div>
        {copyMsg && <p role="status" className="mt-2 text-[13px] text-ink-2">{copyMsg}</p>}
      </div>
    </div>
  )
}

