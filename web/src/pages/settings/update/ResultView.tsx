import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  CircleCheck, CircleX, DatabaseBackup, Download, ListChecks, RefreshCw, Server, TriangleAlert, CircleAlert,
} from 'lucide-react'
import { Banner, Button, Card, CardHead, HelpContact, StatusBadge, capFirst, contactText, diskPlace, restoredDataProven, runBackupAndWait, whenText } from './shared'
import { fetchUpdateReport, type ApiInstanceUpdatesResponse, type ApiUpdateResult } from '../../../lib/api'
import { formatUserError } from '../../../lib/errors'
import { resultCanContinue } from '../../../lib/notifications'

const REASON_KEYS = ['disk_low', 'backup_failed', 'bundle_invalid', 'license_denied', 'service_stop_failed', 'install_failed', 'migration_failed', 'not_healthy', 'interrupted', 'unknown']

function Fact({ ok, children }: { ok: boolean; children: React.ReactNode }) {
  return (
    <li className="flex gap-2.5">
      {ok
        ? <CircleCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden />
        : <CircleX className="mt-0.5 size-4 shrink-0 text-danger" aria-hidden />}
      <span>{children}</span>
    </li>
  )
}

/** The way out of a finished result that is safe to continue from: the offer still waiting (if any) and
 * "Server tidak punya internet?" to choose a new file. Nothing here starts an install or repeats a failed
 * run by itself; both buttons only open a screen that still asks before anything is done. */
function NextStep({ offerVersion, onOffer, onUpload }: { offerVersion: string; onOffer: () => void; onUpload: () => void }) {
  const { t } = useTranslation()
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const offer = Boolean(offerVersion)
  return (
    <Card>
      <CardHead icon={Server} tone={offer ? 'info' : 'neutral'} title={k(offer ? 'result.nextTitle' : 'result.nextOtherTitle')} />
      <div className="p-4 text-[14px] sm:p-5">
        <p>{offer ? k('result.nextText', { v: offerVersion }) : k('result.nextOtherText')}</p>
        <div className="mt-3 flex flex-wrap gap-2">
          {offer && <Button type="button" variant="primary" onClick={onOffer}>{k('result.nextOffer', { v: offerVersion })}</Button>}
          <Button type="button" variant={offer ? 'ghost' : 'primary'} onClick={onUpload}>{k('result.nextOffline')}</Button>
        </div>
      </div>
    </Card>
  )
}

/** The end of the update: ok, not_started, restored, check or help (contract 1.6). */
export function ResultView({ base, data, result, finishedAt, onHome, onOffer, onUpload, onRecheck }: {
  base: string
  data: ApiInstanceUpdatesResponse
  result: ApiUpdateResult
  finishedAt?: string | null
  onHome: () => void
  onOffer: () => void
  onUpload: () => void
  onRecheck: () => void
}) {
  const { t } = useTranslation()
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const kind = result.kind
  const facts = result.facts ?? {}
  const from = result.from_version || data.current_version || '?'
  const to = result.to_version || '?'
  const code = result.reason_code || ''
  const place = code === 'disk_low' ? diskPlace(facts.disk_folder) : null
  const reason = place
    ? k('result.r_disk_low_' + place)
    : k('result.r_' + (REASON_KEYS.includes(code) ? code : 'unknown'))
  const backupWhen = facts.backup_at ? whenText(facts.backup_at, t) : ''
  // After help the screen only tells the admin to wait for the provider: no offer, no upload, no retry.
  const canContinue = resultCanContinue({ last_result: result, approval: data.approval, run: data.run })
  const offerVersion = canContinue ? (data.offer?.version || '') : ''
  const next = kind === 'help' ? null : canContinue
    ? <NextStep offerVersion={offerVersion} onOffer={onOffer} onUpload={onUpload} />
    : null

  return (
    <div className="space-y-4">
      {kind === 'ok' && <OkResult v={to} finishedAt={finishedAt || result.finished_at} onHome={onHome} />}
      {kind === 'not_started' && (
        <>
          <Banner tone="warn" icon={CircleAlert} title={k('result.nsTitle')}>
            <p><strong>{k('result.nsBold')}</strong> {k('result.nsText')}</p>
            <p className="mt-1 text-ink-2">{k('result.cause')}: {reason}</p>
          </Banner>
          <div className="flex flex-wrap gap-2">
            <Button type="button" variant="primary" size="lg" onClick={onRecheck}>{k('result.nsAgain')}</Button>
            <Button type="button" size="lg" onClick={onHome}>{k('result.home')}</Button>
          </div>
        </>
      )}
      {kind === 'restored' && (restoredDataProven(facts) ? (
        <>
          <Banner tone="warn" icon={RefreshCw} title={k('result.restoredTitle')}>
            <p>{k('result.restoredText')}</p>
          </Banner>
          <Card>
            <div className="p-4 sm:p-5">
              <ul className="space-y-2 text-[14px]">
                <Fact ok>{k('result.restored1', { from })}</Fact>
                <Fact ok>{k('result.restored2')}</Fact>
                <Fact ok>{k('result.restored3', { to })}</Fact>
              </ul>
              <p className="mt-3 text-[14px] text-ink-2">{k('result.cause')}: {reason}</p>
            </div>
          </Card>
          <div className="flex flex-wrap gap-2">
            <Button type="button" variant="primary" size="lg" onClick={onHome}>{k('result.home')}</Button>
          </div>
        </>
      ) : (
        // The old version answers again, but the data is not proven back: the same words as check.
        <CheckResult base={base} from={from} to={to} reason={reason} backupWhen={backupWhen} support={data.support} installCode={data.install_code || ''} onHome={onHome} />
      ))}
      {kind === 'check' && <CheckResult base={base} from={from} to={to} reason={reason} backupWhen={backupWhen} support={data.support} installCode={data.install_code || ''} onHome={onHome} />}
      {kind === 'help' && <HelpResult from={from} backupWhen={backupWhen} support={data.support} installCode={data.install_code || ''} onHome={onHome} />}
      {result.report && (kind === 'restored' || kind === 'check' || kind === 'help') && <ReportCard base={base} result={result} support={data.support} />}
      {next}
    </div>
  )
}

function OkResult({ v, finishedAt, onHome }: { v: string; finishedAt?: string | null; onHome: () => void }) {
  const { t } = useTranslation()
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const when = whenText(finishedAt, t)
  const lines = ['changed1', 'changed2', 'changed3', 'changed4'].map((x) => k('result.' + x))
  return (
    <>
      <Banner tone="ok" icon={CircleCheck} title={k('result.okTitle', { v })}>
        <p>{k('result.okText')}{when ? ' ' + capFirst(when) + '.' : ''}</p>
      </Banner>
      <Card>
        <CardHead icon={ListChecks} tone="ok" title={k('result.changedTitle')} />
        <ul className="space-y-2 p-4 text-[14px] sm:p-5">
          {lines.map((line, i) => (
            <li key={i} className="flex gap-2.5"><CircleCheck className="mt-0.5 size-4 shrink-0 text-ok" aria-hidden /><span>{line}</span></li>
          ))}
        </ul>
      </Card>
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="primary" size="lg" onClick={onHome}>{k('result.home')}</Button>
      </div>
    </>
  )
}

/** check: the data is NOT proven back (contract 1.6). Never says "Data aman". */
function CheckResult({ base, from, to, reason, backupWhen, support, installCode, onHome }: {
  base: string; from: string; to: string; reason: string; backupWhen: string
  support?: { name?: string; phone?: string } | null; installCode: string; onHome: () => void
}) {
  const { t } = useTranslation()
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const [state, setState] = useState<'idle' | 'busy' | 'ok' | 'fail'>('idle')
  const [err, setErr] = useState('')
  const alive = useRef(true)
  const acRef = useRef<AbortController | null>(null)
  useEffect(() => () => { alive.current = false; acRef.current?.abort() }, [])
  const run = async () => {
    if (state === 'busy') return
    const ac = new AbortController()
    acRef.current = ac
    setState('busy'); setErr('')
    try {
      const out = await runBackupAndWait(base, ac.signal)
      if (alive.current) setState(out)
    } catch (e) {
      if (alive.current && !ac.signal.aborted) { setState('fail'); setErr(formatUserError(e, t)) }
    }
  }
  const fixed = state === 'ok'
  return (
    <>
      <Banner tone={fixed ? 'ok' : 'warn'} icon={fixed ? CircleCheck : TriangleAlert} title={fixed ? k('result.checkFixed') : k('result.checkTitleOne')}>
        <p>{fixed ? k('result.checkFixedText') : k('result.checkText')}</p>
      </Banner>
      <Card>
        <div className="p-4 sm:p-5">
          <ul className="space-y-2 text-[14px]">
            <Fact ok>{k('result.checkDataLine', { from })}</Fact>
            <Fact ok={!!backupWhen}>{backupWhen ? k('result.checkBackupKept', { when: backupWhen }) : k('result.checkBackupUnknown')}</Fact>
            <Fact ok>{k('result.restored3', { to })}</Fact>
          </ul>
          <p className="mt-3 text-[14px] text-ink-2">{k('result.cause')}: {reason}</p>
          <HelpContact support={support} installCode={installCode} className="mt-3" />
        </div>
      </Card>
      <Card>
        <CardHead
          icon={DatabaseBackup} tone={fixed ? 'ok' : 'warn'} title={k('result.checkBackupCard')}
          extra={<StatusBadge tone={fixed ? 'ok' : 'warn'}>{fixed ? k('result.checkBackupDoneWord') : k('result.checkBackupWord')}</StatusBadge>}
        />
        <div className="p-4 text-[14px] sm:p-5">
          {fixed ? <p>{k('result.checkBackupDone')}</p>
            : state === 'busy' ? <p role="status" className="font-semibold">{k('result.checkBackupBusy')}</p>
              : (
                <>
                  <p>{k('result.checkBackupHint')}</p>
                  <div className="mt-3">
                    <Button type="button" variant="primary" onClick={() => void run()}>{k('result.checkBackupBtn')}</Button>
                  </div>
                </>
              )}
          {state === 'fail' && <p role="alert" className="mt-2 font-semibold text-danger">{k('result.checkBackupFailed')}</p>}
          {err && <p role="alert" className="mt-2 text-danger">{err}</p>}
        </div>
      </Card>
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="primary" size="lg" onClick={onHome}>{k('result.home')}</Button>
      </div>
    </>
  )
}

function HelpResult({ from, backupWhen, support, installCode, onHome }: { from: string; backupWhen: string; support?: { name?: string; phone?: string } | null; installCode: string; onHome: () => void }) {
  const { t } = useTranslation()
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  return (
    <>
      <Banner tone="danger" icon={TriangleAlert} title={k('result.helpTitle')}>
        <p>{k('result.helpText')}</p>
      </Banner>
      <Card>
        <div className="space-y-3 p-4 sm:p-5">
          <ul className="space-y-2 text-[14px]">
            <Fact ok={false}>{k('result.help1')}</Fact>
            {backupWhen && <Fact ok>{k('result.help2', { when: backupWhen })}</Fact>}
            <Fact ok>{k('result.help3')}</Fact>
          </ul>
          <div className="rounded-ctl bg-sunken p-4">
            <p className="text-[14px] font-bold">{k('result.helpTodoTitle')}</p>
            <ol className="mt-1 list-decimal space-y-1 pl-5 text-[14px]">
              <li>{k('result.helpTodo1')}</li>
              <li>{k('result.helpTodo2')}</li>
              <li>{k('result.helpTodo3')}</li>
            </ol>
            <HelpContact support={support} installCode={installCode} copy className="mt-3 bg-surface" />
          </div>
          <p className="text-[13px] text-ink-3">{from}</p>
        </div>
      </Card>
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="primary" size="lg" onClick={onHome}>{k('result.home')}</Button>
      </div>
    </>
  )
}

/** The failure report: sent / pending / stopped, and the plain-text download (contract 1.8). */
function ReportCard({ base, result, support }: { base: string; result: ApiUpdateResult; support?: { name?: string; phone?: string } | null }) {
  const { t } = useTranslation()
  const k = (key: string, args?: Record<string, unknown>) => t('instance.updates.g.' + key, args)
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState('')
  const rep = result.report
  const status = rep?.status || ''
  const text = status === 'sent' ? k('report.sent')
    : status === 'stopped' ? k('report.stopped')
      : status === 'pending' ? k('report.pending') : ''
  const download = async () => {
    if (busy) return
    setBusy(true); setMsg('')
    try {
      const body = await fetchUpdateReport(base, result.run_id, 'include')
      if (body == null) { setMsg(k('report.missing')); return }
      const blob = new Blob([body], { type: 'text/plain;charset=utf-8' })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = `laporan-pembaruan-${result.to_version || 'update'}.txt`
      document.body.appendChild(a)
      a.click()
      a.remove()
      URL.revokeObjectURL(url)
      setMsg(k('report.downloaded'))
    } catch (e) {
      setMsg(formatUserError(e, t))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Card>
      <CardHead icon={Server} tone="neutral" title={k('report.title')} />
      <div className="p-4 text-[14px] sm:p-5">
        <p><strong>{text}</strong></p>
        {status === 'stopped' && contactText(support, t) && <p className="mt-1 text-ink-2">{contactText(support, t)}</p>}
        <div className="mt-3 flex flex-wrap items-center gap-2">
          <Button type="button" disabled={busy || !rep} onClick={() => void download()}>
            <Download className="size-4" aria-hidden />{k('report.download')}
          </Button>
        </div>
        {msg && <p role="status" className="mt-2 text-[13px] text-ink-2">{msg}</p>}
      </div>
    </Card>
  )
}

