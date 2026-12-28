import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { HardDriveDownload, Play } from 'lucide-react'
import { Badge, Button } from '../../components/ui'
import { FormRow, inputCls } from '../../components/Modal'
import {
  fetchInstanceBackups, runInstanceBackup,
  type ApiBackupRun, type ApiBackupsList, type ApiInstanceSettings,
} from '../../lib/api'
import { backupOutcome } from '../../lib/backupOutcome'
import { fmtDateTime } from '../../lib/format'
import { formatUserError } from '../../lib/errors'
import { psQuote, shQuote } from '../../lib/windowsEnrollment'

export type BackupDraftFields = {
  backup_enabled: boolean
  backup_time: string
  backup_dir: string
  backup_retention_count: number
  backup_passphrase: string
  clear_backup_passphrase: boolean
}

type Props = {
  base: string
  loaded: ApiInstanceSettings
  draft: BackupDraftFields
  dirty: boolean
  onUpdate: (patch: Partial<BackupDraftFields>) => void
}

function fmtBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  let i = 0
  let v = bytes
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v >= 10 || i === 0 ? v.toFixed(0) : v.toFixed(1)} ${units[i]}`
}

function runTone(status: string): 'ok' | 'danger' | 'warn' {
  if (status === 'succeeded') return 'ok'
  if (status === 'failed') return 'danger'
  return 'warn'
}

const command = 'font-mono text-[11px] break-all whitespace-pre-wrap'

function RestoreGuide({ list }: { list: ApiBackupsList | null }) {
  const { t } = useTranslation()
  const info = list?.restore
  const kind = info?.install_kind
  const last = list?.runs.find((r) => r.status === 'succeeded' && r.file_name)
  const archive = last?.file_name ?? t('instance.backup.archivePlaceholder')
  // The backup folder is the server's own, in its own path style; the fallbacks are the defaults.
  const dir = last?.destination || list?.default_dir
    || (kind === 'windows' ? 'C:\\ProgramData\\Cendoryx\\data\\backups' : kind === 'linux' ? '/var/lib/cendoryx/backups' : '/var/lib/cendoryx/data/backups')
  // A Linux folder name may itself hold a backslash, so a leading slash decides first.
  const sep = !dir.startsWith('/') && dir.includes('\\') ? '\\' : '/'
  const folder = dir.replace(sep === '/' ? /\/+$/ : /[\\/]+$/, '')
  const archivePath = `${folder}${sep}${archive}`
  return (
    <>
      <p className="font-semibold">{t('instance.backup.restoreTitle')}</p>
      {info && !info.bootstrap_included && (
        <p role="alert" className="rounded-ctl border border-danger/40 bg-danger-soft px-2.5 py-2 font-semibold text-danger">
          {t(kind === 'docker' ? 'instance.backup.noKeyDocker' : 'instance.backup.noKeyNative')}
        </p>
      )}
      {info?.bootstrap_included && <p>{t('instance.backup.keyIncluded')}</p>}
      {info && !info.maps_included && <p>{t('instance.backup.mapsExcluded')}</p>}
      <p className="font-semibold">{t('instance.backup.restoreWarning')}</p>
      {kind === 'docker' ? (
        <ol className="list-decimal space-y-1 pl-4">
          <li>{t('instance.backup.dockerCopy')}
            <p className={command}>docker compose --env-file .env -f compose.prod.yml cp {shQuote(`api:${archivePath}`)} .</p>
          </li>
          <li>{t('instance.backup.dockerInstall')}</li>
          <li>{t('instance.backup.dockerRestore')}
            <p className={command}>bash restore.sh {shQuote(archive)}</p>
          </li>
        </ol>
      ) : (
        <>
          {kind !== 'windows' && (
            <>
              <p>{t('instance.backup.nativeRestore')}</p>
              <p className={command}>sudo bash install.sh restore {shQuote(archivePath)}</p>
            </>
          )}
          {kind !== 'linux' && (
            <>
              <p>{t('instance.backup.windowsRestore')}</p>
              <p className={command}>powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode restore -Backup {psQuote(archivePath)} -Passphrase &lt;{t('instance.backup.passphrasePlaceholder')}&gt;</p>
            </>
          )}
        </>
      )}
    </>
  )
}

export function BackupPanel({ base, loaded, draft, dirty, onUpdate }: Props) {
  const { t } = useTranslation()
  const [list, setList] = useState<ApiBackupsList | null>(null)
  const [running, setRunning] = useState(false)
  const [msg, setMsg] = useState('')
  const [err, setErr] = useState('')
  // Set after a 202: the run ids that existed before the click, to tell our run apart.
  const [awaiting, setAwaiting] = useState<Set<string> | null>(null)

  const reload = useCallback(async (signal?: AbortSignal) => {
    try {
      const data = await fetchInstanceBackups(base, { signal, credentials: 'include' })
      if (!signal?.aborted) setList(data)
    } catch (e) {
      if (!signal?.aborted) setErr(formatUserError(e, t, 'instance.backup.loadError'))
    }
  }, [base, t])

  // A saved passphrase changes what a backup carries, so the restore notes are read again.
  useEffect(() => {
    const c = new AbortController()
    void reload(c.signal)
    return () => c.abort()
  }, [reload, loaded.backup_passphrase_set])

  // Also covers a page opened while a backup is already going.
  const busy = Boolean(list?.running)
  useEffect(() => {
    if (!busy) return
    const c = new AbortController()
    const id = setInterval(() => void reload(c.signal), 3000)
    return () => { clearInterval(id); c.abort() }
  }, [busy, reload])

  useEffect(() => {
    if (!awaiting || !list) return
    const outcome = backupOutcome(list, awaiting)
    if (outcome.state === 'waiting') return
    setAwaiting(null)
    if (outcome.state === 'failed') {
      setErr(t('instance.backup.runError'))
      return
    }
    setErr('')
    setMsg(outcome.state === 'succeeded'
      ? t('instance.backup.runSuccess', { file: outcome.file || 'archive' })
      : t('instance.backup.runUnknown'))
  }, [awaiting, list, t])

  const triggerNow = async () => {
    if (dirty || running) return
    setRunning(true); setMsg(''); setErr('')
    try {
      const before = await fetchInstanceBackups(base, { credentials: 'include' })
      const res = await runInstanceBackup(base, 'include')
      if (res.run) {
        setMsg(t('instance.backup.runSuccess', { file: res.run.file_name || 'archive' }))
        await reload()
      } else {
        setList({ ...before, running: true })
        setAwaiting(new Set(before.runs.map((r) => r.id)))
      }
    } catch (e) {
      setErr(formatUserError(e, t, 'instance.backup.runError'))
      await reload()
    } finally {
      setRunning(false)
    }
  }

  return (
    <div className="mt-4 space-y-5">
      <div className="grid gap-6 lg:grid-cols-2">
        <fieldset className="min-w-0 space-y-3">
          <legend className="mb-2 flex items-center gap-2 font-semibold">
            <HardDriveDownload className="size-4" aria-hidden />{t('instance.backup.scheduleTitle')}
          </legend>
          <label className="flex items-center gap-2 text-[13px] font-medium">
            <input type="checkbox" checked={draft.backup_enabled} aria-label={t('instance.field.backup_enabled')}
              onChange={(e) => onUpdate({ backup_enabled: e.target.checked })} />
            {t('instance.field.backup_enabled')}
          </label>
          <div className="grid gap-3 sm:grid-cols-2">
            <FormRow label={t('instance.field.backup_time')} hint={t('instance.fieldHint.backup_time')}>
              <input className={inputCls} value={draft.backup_time} placeholder="02:00" spellCheck={false}
                aria-label={t('instance.field.backup_time')}
                onChange={(e) => onUpdate({ backup_time: e.target.value })} />
            </FormRow>
            <FormRow label={t('instance.field.backup_retention_count')} hint={t('instance.fieldHint.backup_retention_count', { min: 1, max: 365 })}>
              <input className={inputCls} type="number" min={1} max={365} value={draft.backup_retention_count}
                aria-label={t('instance.field.backup_retention_count')}
                onChange={(e) => onUpdate({ backup_retention_count: Number(e.target.value) })} />
            </FormRow>
          </div>
          <FormRow label={t('instance.field.backup_dir')} hint={t('instance.fieldHint.backup_dir')}>
            <input className={inputCls} value={draft.backup_dir} placeholder={list?.default_dir || '/var/lib/cendoryx/backups'} spellCheck={false}
              aria-label={t('instance.field.backup_dir')}
              onChange={(e) => onUpdate({ backup_dir: e.target.value })} />
          </FormRow>
          <FormRow label={t('instance.field.backup_passphrase')} hint={loaded.backup_passphrase_set ? t('instance.secretSet') : t('instance.fieldHint.backup_passphrase')}>
            <input className={inputCls} type="password" autoComplete="new-password" value={draft.backup_passphrase}
              aria-label={t('instance.field.backup_passphrase')}
              disabled={!loaded.secrets_writable || draft.clear_backup_passphrase}
              placeholder={loaded.backup_passphrase_set ? '••••••••' : ''}
              onChange={(e) => onUpdate({ backup_passphrase: e.target.value })} />
            {loaded.backup_passphrase_set && (
              <label className="mt-1 flex items-center gap-2 text-[12px] text-ink-2">
                <input type="checkbox" checked={draft.clear_backup_passphrase}
                  onChange={(e) => onUpdate({ clear_backup_passphrase: e.target.checked })} />
                {t('instance.clearSecret')}
              </label>
            )}
          </FormRow>
        </fieldset>

        <div className="space-y-3">
          <h2 className="title-card">{t('instance.backup.manualTitle')}</h2>
          <p className="text-[12px] text-ink-3">{t('instance.backup.contentsNote')}</p>
          <div className="flex flex-wrap items-center gap-3">
            <Button type="button" variant="primary" disabled={dirty || running || list?.running}
              data-testid="backup-run-now" onClick={() => void triggerNow()}>
              <Play className="size-4" />{running || list?.running ? t('instance.backup.running') : t('instance.backup.runNow')}
            </Button>
            {dirty && <span className="text-[12px] text-ink-3">{t('instance.backup.saveFirst')}</span>}
          </div>
          {msg && <p role="status" aria-live="polite" className="text-[13px] text-ink-2">{msg}</p>}
          {err && <p role="alert" className="text-[13px] text-danger">{err}</p>}
          <div className="rounded-ctl border border-line bg-sunken px-3 py-2 text-[12px] text-ink-2 space-y-1">
            <RestoreGuide list={list} />
          </div>
        </div>
      </div>

      <div className="space-y-2 border-t border-line pt-4">
        <h2 className="title-card">{t('instance.backup.historyTitle')}</h2>
        {list == null && !err && <p className="text-[13px] text-ink-3">{t('instance.loading')}</p>}
        {list && list.runs.length === 0 && <p className="text-[13px] text-ink-3">{t('instance.backup.emptyHistory')}</p>}
        {list && list.runs.length > 0 && (
          <div className="overflow-x-auto rounded-ctl border border-line">
            <table className="w-full min-w-[620px] text-left text-[12px]" data-testid="backup-history-table">
              <thead className="border-b border-line bg-sunken text-ink-3">
                <tr>
                  <th className="px-3 py-2 font-medium">{t('instance.backup.col.time')}</th>
                  <th className="px-3 py-2 font-medium">{t('instance.backup.col.trigger')}</th>
                  <th className="px-3 py-2 font-medium">{t('instance.backup.col.status')}</th>
                  <th className="px-3 py-2 font-medium">{t('instance.backup.col.detail')}</th>
                  <th className="px-3 py-2 font-medium text-right">{t('instance.backup.col.size')}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {list.runs.map((r: ApiBackupRun) => (
                  <tr key={r.id}>
                    <td className="whitespace-nowrap px-3 py-2 tnum">{fmtDateTime(Date.parse(r.started_at))}</td>
                    <td className="px-3 py-2">{t('instance.backup.triggerLabel.' + r.trigger, { defaultValue: r.trigger })}</td>
                    <td className="px-3 py-2"><Badge tone={runTone(r.status)}>{t('instance.backup.statusLabel.' + r.status, { defaultValue: r.status })}</Badge></td>
                    <td className="px-3 py-2 font-mono break-all">
                      {r.status === 'failed' ? t('instance.backup.runFailed') : (r.file_name || r.destination)}
                    </td>
                    <td className="whitespace-nowrap px-3 py-2 text-right tnum">{r.size_bytes > 0 ? fmtBytes(r.size_bytes) : '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  )
}
