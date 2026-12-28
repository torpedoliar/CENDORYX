import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { Activity, AlertTriangle, Bell, Check, CheckCircle2, Copy, Database, HardDrive, HardDriveDownload, KeyRound, RefreshCw, ServerCog, ShieldCheck, Smartphone, Wrench } from 'lucide-react'
import { Badge, Button, Card, MechLabel, IconTile } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { fetchCertificates, fetchInstanceHealth, resolveApiBase, type ApiCertificates, type ApiInstanceHealth } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { enrollmentFixSearch } from '../../lib/enrollmentIssues'
import { fmtDateTime } from '../../lib/format'
import { useSession } from '../../app/AuthSession'
import { ENROLLMENT_ISSUE_ROLES } from '../../lib/roles'
import { SettingsTabs } from '../../app/AppTabs'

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

function daysLeft(iso?: string): number | null {
  if (!iso) return null
  const ms = Date.parse(iso) - Date.now()
  return Math.floor(ms / 86_400_000)
}

function certTone(iso?: string): 'ok' | 'warn' | 'danger' | 'neutral' {
  const d = daysLeft(iso)
  if (d == null) return 'neutral'
  if (d <= 7) return 'danger'
  if (d <= 30) return 'warn'
  return 'ok'
}

export function HealthPage() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const live = mode === 'api' && !!base && admin?.instance_admin === true

  const [health, setHealth] = useState<ApiInstanceHealth | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [copiedKey, setCopiedKey] = useState<string | null>(null)
  const [liveCredentials, setLiveCredentials] = useState<number | null>(null)
  const [certs, setCerts] = useState<ApiCertificates | null>(null)

  // Certificate dates and the credential count are open to every role that may read devices
  // (the server enforces it), not only to instance admins.
  useEffect(() => {
    if (mode !== 'api' || !base || live) return
    const c = new AbortController()
    fetchCertificates(base, { signal: c.signal, credentials: 'include' })
      .then((v) => { if (!c.signal.aborted) setCerts(v) })
      .catch(() => { /* no right to read it: nothing to show */ })
    return () => c.abort()
  }, [mode, base, live])

  const copyValue = (key: string, value: string) => {
    void navigator.clipboard?.writeText(value)
    setCopiedKey(key)
    setTimeout(() => setCopiedKey((cur) => (cur === key ? null : cur)), 1500)
  }

  const load = useCallback(async (signal?: AbortSignal) => {
    if (!live) return
    setLoading(true); setError('')
    try {
      const data = await fetchInstanceHealth(base, { signal, credentials: 'include' })
      if (!signal?.aborted) setHealth(data)
      // Extra detail only: the page stays usable when this read fails.
      fetchCertificates(base, { signal, credentials: 'include' })
        .then((v) => { if (!signal?.aborted) setLiveCredentials(v.live_credentials ?? null) })
        .catch(() => { if (!signal?.aborted) setLiveCredentials(null) })
    } catch (e) {
      if (!signal?.aborted) setError(formatUserError(e, t, 'health.loadError'))
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [base, live, t])

  useEffect(() => {
    const c = new AbortController()
    void load(c.signal)
    return () => c.abort()
  }, [load])

  const diskPct = health && health.disk.total_bytes > 0
    ? Math.min(100, Math.round((health.disk.used_bytes / health.disk.total_bytes) * 100))
    : 0

  return (
    <div className="pb-10">
      <PageHeader
        title={t('health.title')}
        subtitle={t('health.subtitle')}
        actions={live ? (
          <Button type="button" disabled={loading} onClick={() => void load()} data-testid="health-refresh">
            <RefreshCw className="size-4" />{t('health.refresh')}
          </Button>
        ) : undefined}
      />
      <div className="mb-4"><SettingsTabs /></div>

      {!live && (
        <div className="mx-auto max-w-[1180px] space-y-3 px-4 sm:px-6">
          {mode === 'api' && base && (
            <Card className="p-4 text-[12px]" data-testid="health-card-connection">
              <div className="flex flex-wrap items-center gap-2">
                <MechLabel>{t('health.identity.serverAddress')}</MechLabel>
                <span className="break-all font-mono text-ink-2">{base}</span>
                <Badge tone="ok">{t('live.authenticated')}</Badge>
              </div>
            </Card>
          )}
          {!live && certs && (certs.server_tls_not_after || certs.device_ca_not_after || typeof certs.live_credentials === 'number') && (
            <Card className="p-4 text-[12px]" data-testid="health-card-certs-basic">
              <h2 className="title-card">{t('health.certs.title')}</h2>
              <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-ink-2">
                {certs.server_tls_not_after && <span>{t('live.certsTls')}: <span className="tnum">{fmtDateTime(Date.parse(certs.server_tls_not_after))}</span></span>}
                {certs.device_ca_not_after && <span>{t('live.certsDeviceCa')}: <span className="tnum">{fmtDateTime(Date.parse(certs.device_ca_not_after))}</span></span>}
                {typeof certs.live_credentials === 'number' && <span>{t('live.certsLive', { count: certs.live_credentials })}</span>}
              </div>
            </Card>
          )}
          <p className="text-[13px] text-ink-3">
            {mode !== 'api' ? t('health.liveOnly') : t('health.noAccess')}
          </p>
        </div>
      )}
      {error && <p role="alert" className="px-6 text-[13px] text-danger">{error}</p>}
      {live && !health && !error && <p className="px-6 text-[13px] text-ink-3">{t('health.loading')}</p>}

      {live && health && (
        <div className="mx-auto max-w-[1180px] space-y-5 px-6" data-testid="health-dashboard">
          {health.provisioning && (
            <Card className="p-5 space-y-3" data-testid="health-card-provisioning">
              <div className="flex flex-wrap items-center gap-2">
                <IconTile size="sm"><Wrench className="size-4" /></IconTile>
                <h2 className="title-card">{t('health.provisioning.title')}</h2>
                <div className="ml-auto flex flex-wrap items-center gap-2">
                  <Badge tone={health.provisioning.ready_for_adb_script ? 'ok' : 'warn'}>
                    {t('health.provisioning.adbScript')}: {health.provisioning.ready_for_adb_script ? t('health.provisioning.ready') : t('health.provisioning.notReady')}
                  </Badge>
                  <Badge tone={health.provisioning.ready_for_blank_qr ? 'ok' : 'warn'}>
                    {t('health.provisioning.blankQr')}: {health.provisioning.ready_for_blank_qr ? t('health.provisioning.ready') : t('health.provisioning.notReady')}
                  </Badge>
                </div>
              </div>
              <dl className="grid gap-3 text-[12px] sm:grid-cols-3">
                <div>
                  <dt className="text-ink-3">{t('health.provisioning.agentUrl')}</dt>
                  <dd className="mt-0.5 break-all font-mono">{health.provisioning.agent_public_url || '—'}</dd>
                </div>
                <div>
                  <dt className="text-ink-3">{t('health.provisioning.apkUrl')}</dt>
                  <dd className="mt-0.5 break-all font-mono">
                    {health.provisioning.agent_apk_url
                      ? `${health.provisioning.agent_apk_url}${health.provisioning.agent_apk_version ? ` (${health.provisioning.agent_apk_version})` : ''}`
                      : '—'}
                  </dd>
                </div>
                <div>
                  <dt className="text-ink-3">{t('health.provisioning.spkiPins')}</dt>
                  <dd className="mt-0.5 font-mono">
                    {health.provisioning.has_spki_pins ? t('health.provisioning.pinsPresent') : t('health.provisioning.pinsMissing')}
                  </dd>
                </div>
              </dl>
              {health.provisioning.ready_for_adb_script && health.provisioning.ready_for_blank_qr ? (
                <p className="flex items-center gap-1.5 text-[13px] text-ok" data-testid="health-provisioning-all-ready">
                  <CheckCircle2 className="size-4 shrink-0" aria-hidden />
                  {t('health.provisioning.allReady')}
                </p>
              ) : (
                <ul className="space-y-1 rounded-ctl border border-safety/40 bg-safety-soft px-3 py-2 text-[12px] text-safety-ink" data-testid="health-provisioning-issues">
                  {health.provisioning.issues.length > 0 ? health.provisioning.issues.map((iss) => (
                    <li key={iss.code} className="flex items-start gap-1.5">
                      <AlertTriangle className="mt-0.5 size-3.5 shrink-0" aria-hidden />
                      <span>
                        {t('enrollLive.configIssues.codes.' + iss.code, {
                          defaultValue: t('enrollLive.configIssues.unknown'),
                          url: health.provisioning?.agent_public_url ?? '',
                        })}
                      </span>
                    </li>
                  )) : (
                    <li className="flex items-start gap-1.5">
                      <AlertTriangle className="mt-0.5 size-3.5 shrink-0" aria-hidden />
                      <span>{t('health.provisioning.notReadyFallback')}</span>
                    </li>
                  )}
                </ul>
              )}
              <div className="flex flex-wrap gap-3 text-[12px] font-medium">
                <Link to="/settings" search={enrollmentFixSearch(health.provisioning.issues)} className="underline underline-offset-2 hover:opacity-80">{t('health.provisioning.openSettings')} →</Link>
                {admin != null && ENROLLMENT_ISSUE_ROLES.has(admin.role) && <Link to="/enrollment" className="underline underline-offset-2 hover:opacity-80">{t('health.provisioning.openEnrollment')} →</Link>}
              </div>
            </Card>
          )}
          <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
            {/* Build version */}
            <Card className="p-5 space-y-3" data-testid="health-card-build">
              <div className="flex items-center gap-2">
                <IconTile size="sm"><ServerCog className="size-4" /></IconTile>
                <h2 className="title-card">{t('health.build.title')}</h2>
                <div className="ml-auto">
                  <Badge tone="neutral">{t('health.build.version')}</Badge>
                </div>
              </div>
              <p className="text-[20px] font-semibold" data-testid="health-build-version">
                {health.build?.version || 'dev'}
              </p>
              <dl className="space-y-1 text-[12px]">
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-ink-3">{t('health.build.commit')}</dt>
                  <dd className="font-mono">{health.build?.commit || '—'}</dd>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <dt className="text-ink-3">{t('health.build.builtAt')}</dt>
                  <dd className="tnum">{health.build?.built_at ? fmtDateTime(Date.parse(health.build.built_at)) : '—'}</dd>
                </div>
              </dl>
            </Card>

            {/* Installation identity */}
            <Card className="p-5 space-y-3" data-testid="health-card-identity">
              <div className="flex items-center gap-2">
                <IconTile size="sm"><KeyRound className="size-4" /></IconTile>
                <h2 className="title-card">{t('health.identity.title')}</h2>
                <div className="ml-auto">
                  <Badge tone={health.identity?.instance_id ? 'ok' : 'warn'}>
                    {health.identity?.key_fingerprint ? 'Ed25519' : t('health.ok')}
                  </Badge>
                </div>
              </div>
              <dl className="space-y-2 text-[12px]">
                <div>
                  <dt className="text-ink-3">{t('health.identity.instanceId')}</dt>
                  <dd className="mt-0.5 flex items-center gap-1.5 font-mono text-[12px]">
                    <span className="truncate" data-testid="health-identity-id" title={health.identity?.instance_id}>
                      {health.identity?.instance_id || '—'}
                    </span>
                    {health.identity?.instance_id && (
                      <button
                        type="button"
                        onClick={() => copyValue('id', health.identity!.instance_id)}
                        aria-label={t('health.identity.copy')}
                        className="shrink-0 text-ink-3 hover:text-ink"
                      >
                        {copiedKey === 'id' ? <Check className="size-3.5 text-ok" /> : <Copy className="size-3.5" />}
                      </button>
                    )}
                  </dd>
                </div>
                <div>
                  <dt className="text-ink-3">{t('health.identity.serverAddress')}</dt>
                  <dd className="mt-0.5 flex items-center gap-2 font-mono text-[12px] text-ink-2">
                    <span className="break-all">{base}</span>
                    <Badge tone="ok">{t('live.authenticated')}</Badge>
                  </dd>
                </div>
                <div>
                  <dt className="text-ink-3">{t('health.identity.fingerprint')}</dt>
                  <dd className="mt-0.5 flex items-start gap-1.5 font-mono text-[11px]">
                    <span className="break-all text-ink-2" data-testid="health-identity-fingerprint">
                      {health.identity?.key_fingerprint || '—'}
                    </span>
                    {health.identity?.key_fingerprint && (
                      <button
                        type="button"
                        onClick={() => copyValue('fp', health.identity!.key_fingerprint!)}
                        aria-label={t('health.identity.copy')}
                        className="shrink-0 pt-0.5 text-ink-3 hover:text-ink"
                      >
                        {copiedKey === 'fp' ? <Check className="size-3.5 text-ok" /> : <Copy className="size-3.5" />}
                      </button>
                    )}
                  </dd>
                </div>
              </dl>
            </Card>

            {/* Database */}
            <Card className="p-5 space-y-3" data-testid="health-card-db">
              <div className="flex items-center gap-2">
                <IconTile size="sm"><Database className="size-4" /></IconTile>
                <h2 className="title-card">{t('health.db.title')}</h2>
                <div className="ml-auto">
                  <Badge tone={health.database.ok ? 'ok' : 'danger'}>
                    {health.database.ok ? t('health.ok') : t('health.down')}
                  </Badge>
                </div>
              </div>
              <p className="text-[20px] font-semibold">
                {health.database.ok ? `${health.database.latency_ms} ms` : (health.database.error || t('health.down'))}
              </p>
              <p className="text-[12px] text-ink-3">{t('health.checkedAt', { time: fmtDateTime(Date.parse(health.checked_at)) })}</p>
            </Card>

            {/* Disk */}
            <Card className="p-5 space-y-3" data-testid="health-card-disk">
              <div className="flex items-center gap-2">
                <IconTile size="sm"><HardDrive className="size-4" /></IconTile>
                <h2 className="title-card">{t('health.disk.title')}</h2>
                <div className="ml-auto">
                  <Badge tone={health.disk.error ? 'danger' : diskPct >= 90 ? 'danger' : diskPct >= 75 ? 'warn' : 'ok'}>
                    {health.disk.error ? t('health.error') : `${100 - diskPct}% ${t('health.disk.freeLabel')}`}
                  </Badge>
                </div>
              </div>
              {health.disk.error ? (
                <p className="text-[13px] text-danger">{t('health.error')}</p>
              ) : (
                <>
                  <p className="text-[20px] font-semibold">
                    {fmtBytes(health.disk.free_bytes)} <span className="text-[13px] font-normal text-ink-3">/ {fmtBytes(health.disk.total_bytes)}</span>
                  </p>
                  <div className="h-2 w-full overflow-hidden rounded-full bg-sunken">
                    <div className="h-full bg-graphite transition-all" style={{ width: `${diskPct}%` }} />
                  </div>
                </>
              )}
              <p className="truncate font-mono text-[11px] text-ink-3" title={health.disk.path}>{health.disk.path || '—'}</p>
            </Card>

            {/* Last Backup */}
            <Card className="p-5 space-y-3" data-testid="health-card-backup">
              <div className="flex items-center gap-2">
                <IconTile size="sm"><HardDriveDownload className="size-4" /></IconTile>
                <h2 className="title-card">{t('health.backup.title')}</h2>
                <div className="ml-auto">
                  <Badge tone={health.last_backup?.status === 'succeeded' ? 'ok' : health.last_backup?.status === 'failed' ? 'danger' : 'warn'}>
                    {health.last_backup
                    ? t('instance.backup.statusLabel.' + health.last_backup.status, { defaultValue: health.last_backup.status })
                    : t('health.backup.none')}
                  </Badge>
                </div>
              </div>
              {health.last_backup ? (
                <>
                  <p className="truncate font-mono text-[13px] font-medium" title={health.last_backup.file_name || undefined}>
                    {health.last_backup.status === 'failed'
                      ? t('health.backup.failed')
                      : (health.last_backup.file_name || '—')}
                  </p>
                  <p className="text-[12px] text-ink-3">
                    {fmtDateTime(Date.parse(health.last_backup.started_at))}
                    {health.last_backup.size_bytes > 0 ? ` · ${fmtBytes(health.last_backup.size_bytes)}` : ''}
                  </p>
                </>
              ) : (
                <p className="text-[13px] text-ink-3">{t('health.backup.never')}</p>
              )}
            </Card>

            {/* Certificates */}
            <Card className="p-5 space-y-3" data-testid="health-card-certs">
              <div className="flex items-center gap-2">
                <IconTile size="sm"><ShieldCheck className="size-4" /></IconTile>
                <h2 className="title-card">{t('health.certs.title')}</h2>
                <div className="ml-auto">
                  <Badge tone="neutral">{health.certificates.managed_pki ? t('health.certs.managed') : t('health.certs.files')}</Badge>
                </div>
              </div>
              <dl className="space-y-1.5 text-[12px]">
                {[
                  ['server_ca', t('health.certs.serverCa'), health.certificates.server_ca_not_after],
                  ['device_ca', t('health.certs.deviceCa'), health.certificates.device_ca_not_after],
                  ['leaf', t('health.certs.leaf'), health.certificates.leaf_not_after],
                ].map(([k, label, iso]) => {
                  const d = daysLeft(iso)
                  return (
                    <div key={k} className="flex items-center justify-between gap-2">
                      <dt className="text-ink-3">{label}</dt>
                      <dd className="flex items-center gap-2 font-mono">
                        <span>{iso ? fmtDateTime(Date.parse(iso)) : '—'}</span>
                        {d != null && <Badge tone={certTone(iso)}>{t('health.certs.daysLeft', { d })}</Badge>}
                      </dd>
                    </div>
                  )
                })}
              </dl>
              {liveCredentials != null && <p className="text-[12px] text-ink-2" data-testid="health-live-credentials">{t('live.certsLive', { count: liveCredentials })}</p>}
            </Card>

            {/* Notification queue */}
            <Card className="p-5 space-y-3" data-testid="health-card-notifications">
              <div className="flex items-center gap-2">
                <IconTile size="sm"><Bell className="size-4" /></IconTile>
                <h2 className="title-card">{t('health.notifications.title')}</h2>
                <div className="ml-auto">
                  <Badge tone={health.notifications.failed > 0 ? 'danger' : health.notifications.queued > 0 ? 'warn' : 'ok'}>
                    {health.notifications.failed > 0 ? `${health.notifications.failed} ${t('health.notifications.failed')}` : t('health.ok')}
                  </Badge>
                </div>
              </div>
              <dl className="grid grid-cols-2 gap-2 text-[13px]">
                <div><dt className="text-[11px] text-ink-3">{t('health.notifications.queued')}</dt><dd className="tnum font-semibold">{health.notifications.queued}</dd></div>
                <div><dt className="text-[11px] text-ink-3">{t('health.notifications.sending')}</dt><dd className="tnum font-semibold">{health.notifications.sending}</dd></div>
                <div><dt className="text-[11px] text-ink-3">{t('health.notifications.failed')}</dt><dd className="tnum font-semibold">{health.notifications.failed}</dd></div>
                <div><dt className="text-[11px] text-ink-3">{t('health.notifications.sent24h')}</dt><dd className="tnum font-semibold">{health.notifications.sent_24h}</dd></div>
              </dl>
            </Card>

            {/* Devices offline/online */}
            <Card className="p-5 space-y-3" data-testid="health-card-devices">
              <div className="flex items-center gap-2">
                <IconTile size="sm"><Smartphone className="size-4" /></IconTile>
                <h2 className="title-card">{t('health.devices.title')}</h2>
                <div className="ml-auto">
                  <Badge tone={health.devices.offline > 0 ? 'warn' : 'ok'}>
                    {health.devices.offline} {t('health.devices.offline')}
                  </Badge>
                </div>
              </div>
              <dl className="grid grid-cols-2 gap-2 text-[13px]">
                <div><dt className="text-[11px] text-ink-3">{t('health.devices.total')}</dt><dd className="tnum font-semibold">{health.devices.total}</dd></div>
                <div><dt className="text-[11px] text-ink-3">{t('health.devices.online')}</dt><dd className="tnum font-semibold">{health.devices.online}</dd></div>
                <div><dt className="text-[11px] text-ink-3">{t('health.devices.offline')}</dt><dd className="tnum font-semibold">{health.devices.offline}</dd></div>
                <div><dt className="text-[11px] text-ink-3">{t('health.devices.neverSeen')}</dt><dd className="tnum font-semibold">{health.devices.never_seen}</dd></div>
              </dl>
            </Card>
          </div>

          {/* Agent versions */}
          <Card className="p-5 space-y-3" data-testid="health-card-versions">
            <div className="flex items-center gap-2">
              <IconTile size="sm"><Activity className="size-4" /></IconTile>
              <h2 className="title-card">{t('health.versions.title')}</h2>
            </div>
            {health.agent_versions.length === 0 ? (
              <p className="text-[13px] text-ink-3">{t('health.versions.empty')}</p>
            ) : (
              <div className="overflow-x-auto rounded-ctl border border-line">
                <table className="w-full text-left text-[13px]">
                  <thead className="border-b border-line bg-sunken text-ink-3">
                    <tr>
                      <th className="px-3 py-2 font-medium">{t('health.versions.version')}</th>
                      <th className="px-3 py-2 font-medium">{t('health.versions.code')}</th>
                      <th className="px-3 py-2 font-medium text-right">{t('health.versions.count')}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-line">
                    {health.agent_versions.map((v, idx) => (
                      <tr key={`${v.version}-${v.version_code ?? 'none'}-${idx}`}>
                        <td className="px-3 py-2 tnum">{v.version === 'unknown' ? t('live.unknown') : v.version}</td>
                        <td className="px-3 py-2 tnum">{v.version_code ?? '—'}</td>
                        <td className="px-3 py-2 text-right tnum font-semibold">{v.count}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Card>
        </div>
      )}
    </div>
  )
}
