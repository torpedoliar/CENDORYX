import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  ArrowLeft, ArrowRight, DatabaseBackup, HardDrive, KeyRound, ListChecks, Wifi, Wrench, type LucideIcon,
} from 'lucide-react'
import { Button, Card, CardHead, HelpContact, StatusBadge, Tile, diskPlace, fmtBytes, langOf, runBackupAndWait, whenText, type Lang } from './shared'
import { deleteOldBackups, fetchOldBackups, type ApiOldBackups, type ApiUpdateCheck } from '../../../lib/api'
import { fmtDate } from '../../../lib/format'
import { formatUserError } from '../../../lib/errors'

const ORDER = ['disk', 'backup', 'license', 'connection', 'updater'] as const
type CheckId = (typeof ORDER)[number]
const ICON: Record<CheckId, LucideIcon> = { disk: HardDrive, backup: DatabaseBackup, license: KeyRound, connection: Wifi, updater: Wrench }

type Row = { id: CheckId; status: 'ready' | 'blocked' | 'not_needed' | 'waiting' | 'checking' }

/** License first when it is not ready: with the license ended every POST is refused (contract 1.2). */
function order(items: ApiUpdateCheck[] | null): CheckId[] {
  const lic = items?.find((i) => i.id === 'license')
  const base = [...ORDER]
  if (lic && lic.status === 'blocked') return ['license', ...base.filter((x) => x !== 'license')]
  return base
}

export function CheckView({ base, items, loading, error, version, installCode, support, onBack, onContinue, onRecheck, onOffline }: {
  base: string
  items: ApiUpdateCheck[] | null
  loading: boolean
  error: unknown
  version: string
  installCode: string
  support?: { name?: string; phone?: string } | null
  onBack: () => void
  onContinue: () => void
  onRecheck: () => void
  onOffline: () => void
}) {
  const { t, i18n } = useTranslation()
  const lang: Lang = langOf(i18n.language)
  const [open, setOpen] = useState<CheckId | ''>('')
  const [busy, setBusy] = useState<CheckId | ''>('')
  const [fixErr, setFixErr] = useState('')
  const [old, setOld] = useState<ApiOldBackups | null>(null)
  const [oldBusy, setOldBusy] = useState(false)
  const [oldErr, setOldErr] = useState('')
  const alive = useRef(true)
  const acRef = useRef<AbortController | null>(null)
  useEffect(() => () => { alive.current = false; acRef.current?.abort() }, [])

  const byId = (id: CheckId) => items?.find((i) => i.id === id)
  const rows: Row[] = order(items).map((id) => {
    if (loading || !items) return { id, status: id === 'disk' ? 'checking' : 'waiting' }
    const it = byId(id)
    const s = it?.status === 'ready' ? 'ready' : it?.status === 'not_needed' ? 'not_needed' : 'blocked'
    return { id, status: s }
  })
  const blocked = rows.filter((r) => r.status === 'blocked').length
  const allReady = !loading && !!items && blocked === 0
  const summary = loading || !items
    ? t('instance.updates.g.check.summaryRunning')
    : blocked > 0 ? t('instance.updates.g.check.summarySome', { n: blocked }) : t('instance.updates.g.check.summaryAll')

  const tKey = (k: string, args?: Record<string, unknown>) => t('instance.updates.g.' + k, args)

  function textOf(id: CheckId, it: ApiUpdateCheck | undefined): string {
    const v = it?.values ?? {}
    const code = it?.reason_code || ''
    if (id === 'disk') {
      if (code === 'disk_low') {
        const place = diskPlace(v.folder)
        return place
          ? tKey('check.disk.place' + place[0].toUpperCase() + place.slice(1), { free: fmtBytes(v.free_bytes, lang), need: fmtBytes(v.need_bytes, lang) })
          : tKey('check.disk.blocked', { free: fmtBytes(v.free_bytes, lang), need: fmtBytes(v.need_bytes, lang) })
      }
      return tKey('check.disk.good', { free: fmtBytes(v.free_bytes, lang) })
    }
    if (id === 'backup') {
      if (code === 'backup_failed') return tKey('check.backup.failed')
      if (code === 'backup_old') return tKey('check.backup.old')
      if (code === 'backup_none') return tKey('check.backup.none')
      const when = typeof v.at === 'string' && v.at ? ' ' + whenText(v.at, t) : ''
      return tKey('check.backup.good', { when })
    }
    if (id === 'license') {
      if (code === 'maintenance_ended') {
        const until = typeof v.until === 'string' ? Date.parse(v.until) : NaN
        return tKey('check.license.ended', { date: Number.isFinite(until) ? fmtDate(until) : '—' })
      }
      if (code === 'license_expired') return tKey('check.license.expired')
      if (code === 'license_missing') return tKey('check.license.missing')
      if (code === 'version_pinned') return tKey('check.license.pinned')
      return tKey('check.license.good')
    }
    if (id === 'connection') {
      if (code === 'clock_wrong') return tKey('check.connection.clock')
      if (code === 'unreachable') return tKey('check.connection.unreachable')
      return tKey('check.connection.good')
    }
    if (code === 'updater_down') return tKey('check.updater.down')
    if (code === 'updater_busy') return tKey('check.updater.busy')
    if (code === 'updater_outdated') return tKey('check.updater.outdated')
    if (code === 'updater_missing') return tKey('check.updater.missing')
    return tKey('check.updater.good')
  }

  const wordOf = (r: Row) => {
    if (r.status === 'ready') return tKey('words.ready')
    if (r.status === 'not_needed') return tKey('words.notNeeded')
    if (r.status === 'checking') return tKey('words.checking')
    if (r.status === 'waiting') return tKey('words.waiting')
    return tKey('words.blocked')
  }
  const toneOf = (r: Row): 'ok' | 'danger' | 'warn' | 'neutral' =>
    r.status === 'ready' || r.status === 'not_needed' ? 'ok' : r.status === 'blocked' ? 'danger' : r.status === 'checking' ? 'warn' : 'neutral'

  const doRecheck = async () => {
    setBusy('__recheck' as CheckId)
    setFixErr(''); setOldErr('')
    await onRecheck()
    if (alive.current) setBusy('')
  }

  const fixBackup = async () => {
    const ac = new AbortController()
    acRef.current = ac
    setBusy('backup'); setFixErr('')
    try {
      const out = await runBackupAndWait(base, ac.signal)
      if (!alive.current) return
      if (out === 'ok') { setOpen(''); await onRecheck() } else setFixErr(tKey('fix.backupFailed'))
    } catch (e) {
      if (alive.current && !ac.signal.aborted) setFixErr(formatUserError(e, t))
    } finally {
      if (alive.current) setBusy('')
    }
  }

  const loadOld = async () => {
    setOpen('disk'); setOldBusy(true); setOldErr('')
    try {
      const res = await fetchOldBackups(base, { credentials: 'include' })
      if (alive.current) setOld(res)
    } catch (e) {
      if (alive.current) setOldErr(formatUserError(e, t))
    } finally {
      if (alive.current) setOldBusy(false)
    }
  }

  const deleteOld = async () => {
    if (!old || !old.deletable.length) return
    setOldBusy(true); setFixErr('')
    try {
      await deleteOldBackups(base, old.deletable.map((d) => d.name), 'include')
      if (!alive.current) return
      setOld(null)
      setOpen('')
      await onRecheck()
    } catch (e) {
      if (alive.current) setOldErr(formatUserError(e, t))
    } finally {
      if (alive.current) setOldBusy(false)
    }
  }

  const steps = (list: string[], extra?: React.ReactNode) => (
    <div className="mt-3 rounded-ctl bg-sunken p-3">
      <ol className="list-decimal space-y-1 pl-5 text-[14px]">
        {list.map((x, i) => <li key={i}>{x}</li>)}
      </ol>
      {extra && <div className="mt-3 flex flex-wrap gap-2">{extra}</div>}
    </div>
  )

  const fixArea = (row: Row) => {
    if (row.status !== 'blocked') return null
    const it = byId(row.id)
    const code = it?.reason_code || ''
    const sm = { size: 'sm' as const }
    const howBtn = (label: string) => (
      <Button type="button" {...sm} onClick={() => setOpen(open === row.id ? '' : row.id)}>{open === row.id ? tKey('fix.hide') : label}</Button>
    )
    const again = (id: CheckId, label: string) => (
      <Button type="button" {...sm} disabled={busy !== ''} onClick={() => { setBusy(id); setFixErr(''); void Promise.resolve(onRecheck()).then(() => { if (alive.current) setBusy('') }) }}>{busy === id ? tKey('check.busy') : label}</Button>
    )
    if (row.id === 'disk') {
      return (
        <>
          <div className="mt-2 flex flex-wrap gap-2">
            <Button type="button" {...sm} disabled={oldBusy} onClick={() => void loadOld()}>{tKey('fix.diskOld')}</Button>
            {again('disk', tKey('fix.diskAgain'))}
          </div>
          {open === 'disk' && (
            <div className="mt-3 rounded-ctl bg-sunken p-3">
              {oldBusy && !old ? <p role="status" className="text-[14px] font-semibold text-ink-2">{tKey('fix.diskBusy')}</p>
                : oldErr ? <p role="alert" className="text-[14px] text-danger">{oldErr}</p>
                  : old && old.deletable.length === 0 ? <p className="text-[14px]">{tKey('fix.diskNone')}</p>
                    : old && (
                      <>
                        <p className="text-[14px]">
                          {tKey('fix.diskSummary', { n: old.deletable.length, size: fmtBytes(old.deletable.reduce((s, d) => s + (d.bytes || 0), 0), lang) })}
                        </p>
                        <div className="mt-3 flex flex-wrap gap-2">
                          <Button type="button" {...sm} variant="primary" disabled={oldBusy} onClick={() => void deleteOld()}>{tKey('fix.diskConfirm', { n: old.deletable.length })}</Button>
                          <Button type="button" {...sm} variant="ghost" onClick={() => { setOpen(''); setOld(null); setOldErr('') }}>{tKey('fix.cancel')}</Button>
                        </div>
                      </>
                    )}
            </div>
          )}
        </>
      )
    }
    if (row.id === 'backup') {
      return (
        <div className="mt-2 space-y-2">
          <Button type="button" {...sm} variant="primary" disabled={busy !== ''} onClick={() => void fixBackup()}>
            <DatabaseBackup className="size-4" aria-hidden />{busy === 'backup' ? tKey('fix.backupBusy') : tKey('fix.backupNow')}
          </Button>
          {fixErr === tKey('fix.backupFailed') && <HelpContact support={support} installCode={installCode} />}
        </div>
      )
    }
    if (row.id === 'license') {
      return (
        <>
          <div className="mt-2 flex flex-wrap gap-2">
            {howBtn(tKey('new.howRenew'))}
            {again('license', tKey('check.again'))}
          </div>
          {open === 'license' && steps([
            tKey('fix.license1'),
            tKey('fix.license3'),
          ])}
          {open === 'license' && <HelpContact support={support} installCode={installCode} copy className="mt-3" />}
        </>
      )
    }
    if (row.id === 'connection') {
      if (code === 'clock_wrong') {
        return (
          <div className="mt-2 flex flex-wrap gap-2">
            {again('connection', tKey('check.again'))}
          </div>
        )
      }
      return (
        <>
          <div className="mt-2 flex flex-wrap gap-2">
            {howBtn(tKey('fix.netHow'))}
            {again('connection', tKey('fix.netTry'))}
          </div>
          {open === 'connection' && steps([tKey('fix.net1'), tKey('fix.net2'), tKey('fix.net3')],
            <Button type="button" {...sm} onClick={onOffline}>{tKey('fix.netFile')}</Button>)}
        </>
      )
    }
    if (row.id === 'updater') {
      return (
        <>
          <div className="mt-2 flex flex-wrap gap-2">
            {howBtn(tKey('fix.updHow'))}
            {again('updater', tKey('check.again'))}
          </div>
          {open === 'updater' && steps([tKey('fix.upd1'), tKey('fix.upd2'), tKey('fix.upd3'), ...(code === 'updater_outdated' ? [] : [tKey('fix.upd4')])], <HelpContact support={support} installCode={installCode} />)}
        </>
      )
    }
    return null
  }

  return (
    <div className="space-y-4">
      <Card>
        <CardHead
          icon={ListChecks}
          tone={loading || !items ? 'warn' : blocked ? 'danger' : 'ok'}
          title={tKey('check.title')}
          extra={<span className="text-[13px] font-semibold text-ink-2">{version}</span>}
        />
        <div className="p-3 sm:p-4">
          <p role="status" className="mb-3 px-1 text-[15px] font-semibold">{summary}</p>
          {error != null && !loading && !items && (
            <div role="alert" className="mb-3 rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2 text-[14px] text-danger">
              <p>{t('instance.updates.g.common.loadFailed')}</p>
              <p className="mt-0.5 text-ink-2">{t('instance.updates.g.common.loadFailedHint')}</p>
              <Button type="button" size="sm" className="mt-2" onClick={() => void doRecheck()}>{t('instance.updates.g.common.retry')}</Button>
            </div>
          )}
          <ul className="space-y-2">
            {rows.map((row) => {
              const it = byId(row.id)
              const tone = toneOf(row)
              const showText = row.status !== 'waiting' && row.status !== 'checking' && it
              return (
                <li key={row.id} data-check={row.id} data-status={row.status} className={'flex items-start gap-3 rounded-card border p-3 sm:p-3.5 ' + (row.status === 'blocked' ? 'border-danger/30' : 'border-line')}>
                  <Tile tone={tone} icon={ICON[row.id]} />
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <h4 className="text-[14px] font-bold">{tKey('check.' + row.id + '.name')}</h4>
                      <StatusBadge tone={tone} busy={row.status === 'checking' || row.status === 'waiting'}>{wordOf(row)}</StatusBadge>
                    </div>
                    {row.id === 'connection' && row.status === 'not_needed'
                      ? <p className="mt-0.5 text-[14px] text-ink-2">{tKey('check.connection.file')}</p>
                      : showText ? <p className="mt-0.5 text-[14px] text-ink-2">{textOf(row.id, it)}</p> : null}
                    {fixArea(row)}
                  </div>
                </li>
              )
            })}
          </ul>
          {fixErr && <p role="alert" className="mt-3 text-[14px] font-semibold text-danger">{fixErr}</p>}
        </div>
      </Card>
      <div className="flex flex-wrap items-center gap-2">
        {allReady && (
          <Button type="button" variant="safety" size="lg" onClick={onContinue}>
            {tKey('check.continue')}<ArrowRight className="size-4" aria-hidden />
          </Button>
        )}
        <Button type="button" size="lg" onClick={onBack}><ArrowLeft className="size-4" aria-hidden />{tKey('check.back')}</Button>
        {!allReady && !loading && items && <p className="text-[13px] text-ink-3">{tKey('check.summaryHint')}</p>}
      </div>
    </div>
  )
}
