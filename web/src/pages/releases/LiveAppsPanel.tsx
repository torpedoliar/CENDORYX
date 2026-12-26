import { useCallback, useEffect, useMemo, useState } from 'react'
import { Download, Info, UploadCloud } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, Segmented } from '../../components/ui'
import {
  adminApkDownloadUrl, dispatchDeviceCommand, fetchDevices, fetchGroups, listApkReleases, resolveApiBase, setApkReleaseKioskApproval, shortId, uploadApk,
  type ApiAppRelease, type ApiDevice, type ApiGroup,
} from '../../lib/api'
import { DEVICES_COMMAND_ROLES, DEVICES_MANAGE_ROLES, POLICY_WRITE_ROLES } from '../../lib/roles'
import { useSession } from '../../app/AuthSession'
import { useToast } from '../../app/toast'
import { newIdempotencyKey } from '../devices/LiveCommandsPanel'
import { formatUserError } from '../../lib/errors'
import { EmptyState } from '../../components/EmptyState'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import { EditionNotice, useLocked } from '../../components/EditionNotice'

const sizeLabel = (n: number) => (n / 1_000_000).toFixed(1) + ' MB'
const AGENT_PKG = 'id.cendoryx.agent'
const PROTECTED_KIOSK_PKGS = new Set(['id.cendoryx.agent', 'android', 'com.android.systemui'])

async function allDevices(base: string, opts: { groupId?: string; signal?: AbortSignal }): Promise<ApiDevice[]> {
  const all: ApiDevice[] = []
  for (let token = '', guard = 0; guard < 50; guard++) {
    const page = await fetchDevices(base, { ...opts, pageSize: 100, pageToken: token || undefined, credentials: 'include' })
    all.push(...page.devices)
    if (!page.next_page_token) break
    token = page.next_page_token
  }
  return all
}

/**
 * The live APK catalog (Fase 2). Any signed-in API user may read and download APKs;
 * uploading rides on devices.manage and installing on devices.command (rbac.go).
 */
export function LiveAppsPanel() {
  const catalogLocked = useLocked('app_catalog')
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const signedIn = mode === 'api' && admin != null
  const canUpload = signedIn && admin != null && DEVICES_MANAGE_ROLES.has(admin.role)
  const canCommand = signedIn && admin != null && DEVICES_COMMAND_ROLES.has(admin.role)
  const canApproveKiosk = signedIn && admin != null && POLICY_WRITE_ROLES.has(admin.role)
  const [releases, setReleases] = useState<ApiAppRelease[] | null>(null)
  const [devices, setDevices] = useState<ApiDevice[]>([])
  const [failure, setFailure] = useState('')
  const [busy, setBusy] = useState(false)
  const [deviceId, setDeviceId] = useState('')
  const [targetKind, setTargetKind] = useState<'device' | 'group'>('device')
  const [groupId, setGroupId] = useState('')
  const [groups, setGroups] = useState<ApiGroup[]>([])
  const [pkg, setPkg] = useState('')
  const [versionName, setVersionName] = useState('')
  const [versionCode, setVersionCode] = useState('')
  const [channel, setChannel] = useState<'pilot' | 'stable'>('pilot')
  const [file, setFile] = useState<File | null>(null)
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()

  const load = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    try {
      const [relResp, devResp] = await Promise.all([
        listApkReleases(base, { signal, credentials: 'include' }),
        allDevices(base, { signal }).catch(() => [] as ApiDevice[]),
      ])
      setReleases(relResp.releases)
      setDevices(devResp)
      setFailure('')
    } catch (e) {
      if (!signal?.aborted) setFailure(formatUserError(e, t, 'releases.live.error'))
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

  const activeDevices = devices
  // shortcut: a plain select with type-ahead; add a search box if fleets make it too long.
  const phones = devices.filter((d) => d.platform !== 'windows').sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }))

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
      await uploadApk(base, file, { package: pkg.trim(), versionName: versionName.trim(), versionCode: code, channel }, 'include')
      setPkg('')
      setVersionName('')
      setVersionCode('')
      setFile(null)
      toast({ tone: 'ok', title: t('releases.live.uploaded') })
      await load()
    } catch (e) {
      setFailure(formatUserError(e, t))
    } finally {
      setBusy(false)
    }
  }

  // App commands are Android only (the server answers 400 for a Windows PC).
  const targets = async (): Promise<{ ids: string[]; skipped: number } | null> => {
    if (targetKind === 'device') {
      if (!deviceId) {
        setFailure(t('releases.live.invalidDevice'))
        return null
      }
      return { ids: [deviceId], skipped: 0 }
    }
    if (!groupId) {
      setFailure(t('releases.live.pickGroup'))
      return null
    }
    const ids: string[] = []
    let skipped = 0
    for (const d of await allDevices(base, { groupId })) {
      if (d.platform === 'windows') skipped++
      else ids.push(d.id)
    }
    if (ids.length === 0) {
      setFailure(t(skipped ? 'releases.live.onlyWindows' : 'releases.live.groupEmpty'))
      return null
    }
    return { ids, skipped }
  }

  const dispatchTo = async (release: ApiAppRelease, kind: 'install_app' | 'uninstall_app') => {
    setBusy(true)
    setFailure('')
    try {
      const target = await targets()
      if (!target) return
      const { ids, skipped } = target
      const skippedNote = skipped ? t('releases.live.windowsSkipped', { n: skipped }) : ''
      // Removing an app from a whole group cannot be undone: name what will happen first.
      if (kind === 'uninstall_app' && targetKind === 'group') {
        const words = { app: release.package, group: groups.find((g) => g.id === groupId)?.name ?? groupId, n: ids.length }
        const ok = await askConfirm([t('releases.live.uninstallConfirm', words), skippedNote].filter(Boolean).join(' '), {
          danger: true,
          title: t('releases.live.uninstallConfirmTitle', words),
          confirmLabel: t('releases.live.uninstall'),
        })
        if (!ok) return
      }
      let queued = 0
      let failed = 0
      let firstError: unknown
      for (const id of ids) {
        try {
          const input = kind === 'install_app'
            ? { type: kind, releaseId: release.id } as const
            : { type: kind, package: release.package } as const
          await dispatchDeviceCommand(base, id, input, newIdempotencyKey(), { credentials: 'include' })
          queued++
        } catch (e) {
          firstError ??= e
          failed++
        }
      }
      const title = kind === 'install_app'
        ? t('releases.live.dispatched', { pkg: release.package })
        : t('releases.live.uninstallDispatched', { pkg: release.package })
      const body = [ids.length > 1 ? t('releases.live.groupResult', { queued, total: ids.length, failed }) : '', skippedNote].filter(Boolean).join(' ')
      toast({ tone: failed ? 'info' : 'ok', title, body: body || undefined })
      if (failed && !queued) setFailure(formatUserError(firstError, t, 'releases.live.dispatchFailed'))
    } catch (e) {
      setFailure(formatUserError(e, t))
    } finally {
      setBusy(false)
    }
  }
  const install = (release: ApiAppRelease) => dispatchTo(release, 'install_app')
  const uninstall = (release: ApiAppRelease) => dispatchTo(release, 'uninstall_app')
  const toggleKioskApproval = async (release: ApiAppRelease) => {
    if (busy || !canApproveKiosk) return
    const nextApproved = !release.approved_for_kiosk
    setBusy(true)
    setFailure('')
    try {
      await setApkReleaseKioskApproval(base, release.id, nextApproved, 'include')
      toast({
        tone: 'ok',
        title: nextApproved
          ? t('releases.live.kioskApprovedToast', { pkg: release.package })
          : t('releases.live.kioskRevokedToast', { pkg: release.package }),
      })
      await load()
    } catch (e) {
      setFailure(formatUserError(e, t))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="px-6 pb-4">
      <Card className="overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
          <MechLabel>{t('releases.live.title')}</MechLabel>
          <Button size="sm" className="ml-auto" onClick={() => void load()}>{t('live.reload')}</Button>
        </div>
        <EditionNotice feature="app_catalog" className="mx-5 mt-3" />
        {failure && <p role="alert" className="px-5 py-2 text-[13px] text-danger">{failure}</p>}
        {releases && releases.length === 0 && <EmptyState kind="apps" allowed={canUpload} onClick={() => document.getElementById('apk-file')?.click()} />}
        {releases && releases.length > 0 && (
          <div className="overflow-x-auto px-5 py-3">
            <table className="w-full text-left text-[13px]">
              <thead>
                <tr className="border-b border-line text-[12px] text-ink-3">
                  <th className="py-1.5 pr-4 font-medium">{t('releases.live.package')}</th>
                  <th className="py-1.5 pr-4 font-medium">{t('releases.live.version')}</th>
                  <th className="py-1.5 pr-4 font-medium">{t('releases.live.channel')}</th>
                  <th className="py-1.5 pr-4 font-medium">{t('releases.live.compatibility')}</th>
                  <th className="py-1.5 pr-4 font-medium">{t('releases.live.kioskStatus')}</th>
                  <th className="py-1.5 pr-4 font-medium">{t('releases.live.adoption')}</th>
                  <th className="py-1.5 pr-4 font-medium">{t('releases.live.size')}</th>
                  <th className="py-1.5 font-medium" />
                </tr>
              </thead>
              <tbody>
                {releases.map((r) => {
                  const ch = r.channel === 'pilot' ? 'pilot' : 'stable'
                  const onAgent = r.package === AGENT_PKG
                    ? activeDevices.filter((d) => d.agent_version && r.version_name && d.agent_version === r.version_name).length
                    : null
                  const compatParts = [
                    r.min_sdk != null ? `SDK ${r.min_sdk}+` : null,
                    Array.isArray(r.supported_abis) && r.supported_abis.length > 0 ? r.supported_abis.join(', ') : (r.signature_scheme != null ? 'universal' : null),
                    r.signature_scheme != null ? `v${r.signature_scheme}` : null,
                    r.has_launcher_activity === true ? t('releases.live.launchableYes') : r.has_launcher_activity === false ? t('releases.live.launchableNo') : null,
                  ].filter(Boolean)
                  return (
                    <tr key={r.id} className="border-b border-line last:border-0">
                      <td className="py-1.5 pr-4 font-mono text-[12px]">{r.package}</td>
                      <td className="py-1.5 pr-4 font-mono text-[12px]">{r.version_name || '—'} ({r.version_code})</td>
                      <td className="py-1.5 pr-4">{ch === 'pilot'
                        ? <Badge tone="warn">{t('releases.live.channelPilot')}</Badge>
                        : <Badge>{t('releases.live.channelStable')}</Badge>}</td>
                      <td className="py-1.5 pr-4 font-mono text-[11px] text-ink-2">
                        {compatParts.length > 0 ? compatParts.join(' · ') : '—'}
                      </td>
                      <td className="py-1.5 pr-4">
                        {r.approved_for_kiosk
                          ? <Badge tone="ok">{t('releases.live.kioskApproved')}</Badge>
                          : <Badge tone="neutral">{t('releases.live.kioskNotApproved')}</Badge>}
                      </td>
                      <td className="py-1.5 pr-4 font-mono text-[12px] text-ink-2">
                        {onAgent != null ? t('releases.live.adoptionAgent', { n: onAgent, total: activeDevices.length }) : t('releases.live.adoptionApp')}
                      </td>
                      <td className="py-1.5 pr-4 font-mono text-[12px]">{sizeLabel(r.size_bytes)}</td>
                      <td className="py-1.5 text-right">
                        <span className="flex items-center justify-end gap-1.5">
                          <a href={adminApkDownloadUrl(base, r.id)} download className="inline-flex h-8 items-center gap-1.5 rounded-ctl border border-line-strong bg-surface px-2.5 text-[12px] font-semibold text-ink hover:bg-sunken">
                            <Download className="size-3.5" />{t('releases.live.download')}
                          </a>
                          {canApproveKiosk && !PROTECTED_KIOSK_PKGS.has(r.package) && (
                            <Button
                              size="sm"
                              variant={r.approved_for_kiosk ? 'ghost' : 'secondary'}
                              disabled={busy || (catalogLocked && !r.approved_for_kiosk)}
                              onClick={() => void toggleKioskApproval(r)}
                            >
                              {r.approved_for_kiosk ? t('releases.live.revokeKiosk') : t('releases.live.approveKiosk')}
                            </Button>
                          )}
                          {canCommand && <>
                            <Button size="sm" disabled={busy || catalogLocked} onClick={() => void install(r)}>{t('releases.live.install')}</Button>
                            <Button size="sm" variant="ghost" disabled={busy} onClick={() => void uninstall(r)}>{t('releases.live.uninstall')}</Button>
                          </>}
                        </span>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}
        <div className="mx-5 mb-3 flex items-start gap-2 rounded-ctl border border-line bg-sunken px-3 py-2 text-[12px] text-ink-2">
          <Info aria-hidden className="mt-0.5 size-3.5 shrink-0 text-ink-3" />
          <span>{t('releases.live.selfUpdateBody')}</span>
        </div>
        <div className="grid gap-3 border-t border-line p-5 lg:grid-cols-2">
          {canCommand && <div className="space-y-2 text-[12px] text-ink-3">
            <div className="flex gap-3" role="radiogroup" aria-label={t('releases.live.target')}>
              <label className="flex items-center gap-1.5"><input type="radio" checked={targetKind === 'device'} onChange={() => setTargetKind('device')} />{t('releases.live.targetOneDevice')}</label>
              <label className="flex items-center gap-1.5"><input type="radio" checked={targetKind === 'group'} onChange={() => setTargetKind('group')} />{t('releases.live.targetGroup')}</label>
            </div>
            {targetKind === 'device' ? (
              <label className="block">
                {t('releases.live.targetDevice')}
                <select value={deviceId} onChange={(e) => setDeviceId(e.target.value)} aria-label={t('releases.live.targetDevice')}
                  className="mt-1 h-9 w-full rounded-ctl border border-line-strong bg-surface px-2 text-[13px] text-ink outline-none focus:border-ink">
                  <option value="">{t('releases.live.pickDevice')}</option>
                  {phones.map((d) => <option key={d.id} value={d.id}>{[d.name, d.serial_number || d.model || shortId(d.id)].filter(Boolean).join(' · ')}</option>)}
                </select>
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
          </div>}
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
              <div className="flex items-center gap-3">
                <Segmented value={channel} label={t('releases.live.channelPick')} onChange={setChannel}
                  options={[{ value: 'pilot', label: t('releases.live.channelPilot') }, { value: 'stable', label: t('releases.live.channelStable') }]} />
              </div>
              <input id="apk-file" type="file" accept=".apk" onChange={(e) => setFile(e.target.files?.[0] ?? null)}
                className="block w-full text-[12px] text-ink-3 file:mr-3 file:rounded-ctl file:border file:border-line-strong file:bg-sunken file:px-3 file:py-1.5 file:text-[12px]" />
              <Button type="submit" size="sm" variant="primary" disabled={busy || !file || catalogLocked}><UploadCloud className="size-4" />{t('releases.live.upload')}</Button>
            </form>
          ) : (
            <p className="text-[12px] text-ink-3">{t('releases.live.readOnly')}</p>
          )}
        </div>
      </Card>
      {confirmDialog}
    </div>
  )
}
