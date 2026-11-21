import { useCallback, useEffect, useMemo, useState } from 'react'
import { UploadCloud } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel } from '../../components/ui'
import { dispatchDeviceCommand, fetchDevices, fetchGroups, listApkReleases, resolveApiBase, uploadApk, type ApiAppRelease, type ApiGroup } from '../../lib/api'
import { DEVICES_COMMAND_ROLES, DEVICES_MANAGE_ROLES } from '../../lib/roles'
import { useSession } from '../../app/AuthSession'
import { useToast } from '../../app/toast'
import { newIdempotencyKey } from '../devices/LiveCommandsPanel'

const APK_UUID_RE = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/
const sizeLabel = (n: number) => (n / 1_000_000).toFixed(1) + ' MB'

/**
 * The live APK catalog (Fase 2). Any signed-in API user may read it; uploading rides on
 * devices.manage and installing on devices.command (rbac.go). Demo mode fetches nothing and
 * the mockup below stays clearly labelled as sample data.
 */
export function LiveAppsPanel() {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const signedIn = mode === 'api' && admin != null
  const canUpload = signedIn && admin != null && DEVICES_MANAGE_ROLES.has(admin.role)
  // Dispatch (install) is devices.command, not devices.read: a viewer must not be offered
  // a button the server would refuse.
  const canCommand = signedIn && admin != null && DEVICES_COMMAND_ROLES.has(admin.role)
  const [releases, setReleases] = useState<ApiAppRelease[] | null>(null)
  const [failure, setFailure] = useState('')
  const [busy, setBusy] = useState(false)
  const [deviceId, setDeviceId] = useState('')
  const [targetKind, setTargetKind] = useState<'device' | 'group'>('device')
  const [groupId, setGroupId] = useState('')
  const [groups, setGroups] = useState<ApiGroup[]>([])
  const [pkg, setPkg] = useState('')
  const [versionName, setVersionName] = useState('')
  const [versionCode, setVersionCode] = useState('')
  const [file, setFile] = useState<File | null>(null)

  const load = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    try {
      const r = await listApkReleases(base, { signal, credentials: 'include' })
      setReleases(r.releases)
      setFailure('')
    } catch {
      if (!signal?.aborted) setFailure(t('releases.live.error'))
    }
  }, [base, t])

  useEffect(() => {
    if (!base || !signedIn) return
    const c = new AbortController()
    void load(c.signal)
    void fetchGroups(base, c.signal).then((r) => setGroups(r.groups)).catch(() => { /* device targeting still works */ })
    return () => c.abort()
  }, [load, base, signedIn])

  if (!base || !signedIn) return null

  const submitUpload = async () => {
    if (busy || !file) return
    const code = Number(versionCode)
    if (!pkg.trim() || !Number.isInteger(code) || code < 1) {
      setFailure(t('releases.live.invalid'))
      return
    }
    setBusy(true)
    setFailure('')
    try {
      await uploadApk(base, file, { package: pkg.trim(), versionName: versionName.trim(), versionCode: code }, 'include')
      setPkg('')
      setVersionName('')
      setVersionCode('')
      setFile(null)
      toast({ tone: 'ok', title: t('releases.live.uploaded') })
      await load()
    } catch (e) {
      setFailure(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  // The target is one device (UUID) or every device of a group. A group dispatch is one
  // command per device, each with its own idempotency key and audit row, so a partial
  // failure is visible per device in its command list instead of hidden in a batch.
  const targets = async (): Promise<string[] | null> => {
    if (targetKind === 'device') {
      const device = deviceId.trim()
      if (!APK_UUID_RE.test(device)) {
        setFailure(t('releases.live.invalidDevice'))
        return null
      }
      return [device]
    }
    if (!groupId) {
      setFailure(t('releases.live.pickGroup'))
      return null
    }
    const ids: string[] = []
    for (let token = '', guard = 0; guard < 50; guard++) {
      const page = await fetchDevices(base, { groupId, pageSize: 100, pageToken: token || undefined, credentials: 'include' })
      ids.push(...page.devices.map((d) => d.id))
      if (!page.next_page_token) break
      token = page.next_page_token
    }
    if (ids.length === 0) {
      setFailure(t('releases.live.groupEmpty'))
      return null
    }
    return ids
  }
  const dispatchTo = async (release: ApiAppRelease, kind: 'install_app' | 'uninstall_app') => {
    setBusy(true)
    setFailure('')
    try {
      const ids = await targets()
      if (!ids) return
      let queued = 0
      let failed = 0
      for (const id of ids) {
        try {
          const input = kind === 'install_app'
            ? { type: kind, releaseId: release.id } as const
            : { type: kind, package: release.package } as const
          await dispatchDeviceCommand(base, id, input, newIdempotencyKey(), { credentials: 'include' })
          queued++
        } catch {
          failed++
        }
      }
      const title = kind === 'install_app'
        ? t('releases.live.dispatched', { pkg: release.package })
        : t('releases.live.uninstallDispatched', { pkg: release.package })
      toast({ tone: failed ? 'info' : 'ok', title, body: ids.length > 1 ? t('releases.live.groupResult', { queued, total: ids.length, failed }) : undefined })
      if (failed && ids.length === 1) setFailure(t('releases.live.dispatchFailed'))
    } catch (e) {
      setFailure(e instanceof Error ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }
  const install = (release: ApiAppRelease) => dispatchTo(release, 'install_app')
  const uninstall = (release: ApiAppRelease) => dispatchTo(release, 'uninstall_app')
  return (
    <div className="px-6 pb-4">
      <Card className="overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
          <MechLabel>{t('releases.live.title')}</MechLabel>
          <Badge tone="ok">{t('shell.live')}</Badge>
          <Button size="sm" className="ml-auto" onClick={() => void load()}>{t('live.reload')}</Button>
        </div>
        {failure && <p role="alert" className="px-5 py-2 text-[13px] text-danger">{failure}</p>}
        {releases && releases.length === 0 && <p className="px-5 py-3 text-[13px] text-ink-3">{t('releases.live.empty')}</p>}
        {releases && releases.length > 0 && (
          <div className="px-5 py-3">
            <table className="w-full max-w-[720px] text-left text-[13px]">
              <thead>
                <tr className="border-b border-line text-[12px] text-ink-3">
                  <th className="py-1.5 pr-4 font-medium">{t('releases.live.package')}</th>
                  <th className="py-1.5 pr-4 font-medium">{t('releases.live.version')}</th>
                  <th className="py-1.5 pr-4 font-medium">{t('releases.live.channel')}</th>
                  <th className="py-1.5 pr-4 font-medium">{t('releases.live.size')}</th>
                  <th className="py-1.5 font-medium" />
                </tr>
              </thead>
              <tbody>
                {releases.map((r) => (
                  <tr key={r.id} className="border-b border-line last:border-0">
                    <td className="py-1.5 pr-4 font-mono text-[12px]">{r.package}</td>
                    <td className="py-1.5 pr-4 font-mono text-[12px]">{r.version_name || '—'} ({r.version_code})</td>
                    <td className="py-1.5 pr-4">{r.channel === 'pilot'
                      ? <Badge tone="warn">{t('releases.live.channelPilot')}</Badge>
                      : <Badge>{t('releases.live.channelStable')}</Badge>}</td>
                    <td className="py-1.5 pr-4 font-mono text-[12px]">{sizeLabel(r.size_bytes)}</td>
                    <td className="py-1.5 text-right">
                      <span className="flex items-center justify-end gap-1.5">
                        <Button size="sm" disabled={busy || !canCommand} onClick={() => void install(r)}>{t('releases.live.install')}</Button>
                        <Button size="sm" variant="ghost" disabled={busy || !canCommand} onClick={() => void uninstall(r)}>{t('releases.live.uninstall')}</Button>
                      </span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <div className="grid gap-3 border-t border-line p-5 lg:grid-cols-2">
          <div className="space-y-2 text-[12px] text-ink-3">
            <div className="flex gap-3" role="radiogroup" aria-label={t('releases.live.target')}>
              <label className="flex items-center gap-1.5"><input type="radio" checked={targetKind === 'device'} onChange={() => setTargetKind('device')} />{t('releases.live.targetOneDevice')}</label>
              <label className="flex items-center gap-1.5"><input type="radio" checked={targetKind === 'group'} onChange={() => setTargetKind('group')} />{t('releases.live.targetGroup')}</label>
            </div>
            {targetKind === 'device' ? (
              <label className="block">
                {t('releases.live.targetDevice')}
                <input value={deviceId} onChange={(e) => setDeviceId(e.target.value)} placeholder="00000000-0000-0000-0000-000000000000" spellCheck={false}
                  className="mt-1 h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[12px] outline-none focus:border-ink" />
              </label>
            ) : (
              <label className="block">
                {t('releases.live.targetGroup')}
                <select value={groupId} onChange={(e) => setGroupId(e.target.value)} aria-label={t('releases.live.targetGroup')}
                  className="mt-1 h-9 w-full rounded-ctl border border-line-strong bg-surface px-2 text-[13px] text-ink outline-none focus:border-ink">
                  <option value="">{t('releases.live.pickGroup')}</option>
                  {groups.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
                </select>
                <span className="mt-1 block">{t('releases.live.groupHint')}</span>
              </label>
            )}
          </div>
          {canUpload ? (
            <form className="space-y-2" onSubmit={(e) => { e.preventDefault(); void submitUpload() }}>
              <div className="text-[12px] text-ink-3">{t('releases.live.upload')}</div>
              <input value={pkg} onChange={(e) => setPkg(e.target.value)} placeholder={t('releases.live.package')} spellCheck={false}
                className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[12px] outline-none focus:border-ink" />
              <div className="flex gap-2">
                <input value={versionName} onChange={(e) => setVersionName(e.target.value)} placeholder={t('releases.live.versionName')} spellCheck={false}
                  className="h-9 flex-1 rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[12px] outline-none focus:border-ink" />
                <input value={versionCode} onChange={(e) => setVersionCode(e.target.value)} placeholder={t('releases.live.versionCode')} inputMode="numeric"
                  className="h-9 w-32 rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[12px] outline-none focus:border-ink" />
              </div>
              <input type="file" accept=".apk" onChange={(e) => setFile(e.target.files?.[0] ?? null)}
                className="block w-full text-[12px] text-ink-3 file:mr-3 file:rounded-ctl file:border file:border-line-strong file:bg-sunken file:px-3 file:py-1.5 file:text-[12px]" />
              <Button type="submit" size="sm" variant="primary" disabled={busy || !file}><UploadCloud className="size-4" />{t('releases.live.upload')}</Button>
            </form>
          ) : (
            <p className="text-[12px] text-ink-3">{t('releases.live.readOnly')}</p>
          )}
        </div>
      </Card>
    </div>
  )
}
