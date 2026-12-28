import { useEffect, useMemo, useState, type Dispatch, type SetStateAction } from 'react'
import { Link } from '@tanstack/react-router'
import { AlertTriangle, Ban, Loader2, Monitor, Plus, Download } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, IconTile } from '../../components/ui'
import {
  issueEnrollmentToken, revokeEnrollmentToken,
  type ApiAdmin, type ApiEnrollmentConfig, type ApiGroup, type ApiIssuedEnrollmentToken, type ApiLicense,
} from '../../lib/api'
import { fmtDateTime } from '../../lib/format'
import { seatsFull } from '../../lib/licenseReadiness'
import { formatUserError } from '../../lib/errors'
import { useToast } from '../../app/toast'
import { evaluateWindowsReadiness } from '../../lib/windowsEnrollment'
import { enrollmentFixSearch } from '../../lib/enrollmentIssues'
import { WindowsIssuedCommands, WindowsMsiWarning } from './WindowsCommands'

type Load<T> = { k: 'loading' } | { k: 'error'; message: string } | { k: 'ready'; data: T }

const WINDOWS_TTL_OPTIONS = [
  { seconds: 3600, key: 'ttl1h' },
  { seconds: 86400, key: 'ttl24h' },
  { seconds: 604800, key: 'ttl7d' },
] as const

const statusTone = (status: string): 'ok' | 'warn' | 'danger' | 'neutral' =>
  status === 'active' ? 'ok' : status === 'exhausted' ? 'warn' : status === 'revoked' ? 'danger' : 'neutral'

const selectCls = 'h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink disabled:opacity-60'

export function WindowsEnrollmentTab({
  base,
  credentials,
  groups,
  enrollConfig,
  admin,
  license,
  groupName,
  issued,
  onIssuedChange,
  onReloadConfig,
  onTokensChanged,
  canIssue,
}: {
  base: string
  credentials: RequestCredentials
  groups: Load<ApiGroup[]>
  enrollConfig: Load<ApiEnrollmentConfig>
  admin: ApiAdmin | null | undefined
  license: ApiLicense | null
  groupName: (id: string) => string
  issued: ApiIssuedEnrollmentToken | null
  onIssuedChange: Dispatch<SetStateAction<ApiIssuedEnrollmentToken | null>>
  onReloadConfig: () => Promise<ApiEnrollmentConfig | null>
  onTokensChanged: () => Promise<void>
  /** False when the role or the license forbids issuing: the page is read-only. */
  canIssue: boolean
}) {
  const { t } = useTranslation()
  const toast = useToast()

  const [groupId, setGroupId] = useState('')
  const [ttlSeconds, setTtlSeconds] = useState<number>(3600)
  const [issuing, setIssuing] = useState(false)
  const [issueError, setIssueError] = useState<string | null>(null)
  const [revoking, setRevoking] = useState(false)

  useEffect(() => {
    if (groups.k === 'ready' && groups.data.length > 0 && !groupId) {
      setGroupId(groups.data[0].id)
    }
  }, [groups, groupId])

  const readiness = useMemo(
    () => enrollConfig.k === 'ready' ? evaluateWindowsReadiness(enrollConfig.data) : { ready: false, issues: [] },
    [enrollConfig],
  )

  const canSubmit = canIssue && !seatsFull(license) && enrollConfig.k === 'ready' && readiness.ready && groups.k === 'ready' && Boolean(groupId) && !issuing

  const issue = async () => {
    if (!canSubmit) return
    setIssuing(true)
    setIssueError(null)
    try {
      const [token] = await Promise.all([
        issueEnrollmentToken(base, {
          group_id: groupId,
          ttl_seconds: ttlSeconds,
          max_uses: 1,
        }, { credentials }),
        onReloadConfig(),
      ])
      onIssuedChange(token)
      toast({ tone: 'ok', title: t('enrollLive.windows.issued') })
      await onTokensChanged()
    } catch (e) {
      setIssueError(formatUserError(e, t))
    } finally {
      setIssuing(false)
    }
  }

  const revokeIssued = async () => {
    if (!issued || !issued.id || revoking || issued.status === 'revoked') return
    setRevoking(true)
    try {
      const updated = await revokeEnrollmentToken(base, issued.id, { credentials })
      onIssuedChange((prev) => prev && prev.id === updated.id ? { ...prev, ...updated } : prev)
      toast({ tone: 'ok', title: t('enrollLive.windows.revoked') })
      await onTokensChanged()
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t) })
    } finally {
      setRevoking(false)
    }
  }

  return (
    <div className="space-y-4" data-testid="windows-enrollment-tab">
      {enrollConfig.k === 'ready' && !readiness.ready && (
        <div role="status" data-testid="windows-readiness-banner" className="rounded-card border border-safety/50 bg-safety-soft p-4 text-[12px] text-safety-ink">
          <div className="flex items-start gap-2 font-semibold">
            <AlertTriangle className="mt-[1px] size-4 shrink-0" aria-hidden />
            <span>{t('enrollLive.windows.readinessBlockedTitle')}</span>
          </div>
          <p className="mt-1.5">{t('enrollLive.windows.readinessBlockedHint')}</p>
          <ul className="mt-2 list-disc space-y-1 pl-5">
            {readiness.issues.map((iss) => (
              <li key={iss.code}>
                {t('enrollLive.configIssues.codes.' + iss.code, {
                  defaultValue: t('enrollLive.configIssues.unknown'),
                  url: enrollConfig.data.agent_public_url,
                })}
              </li>
            ))}
          </ul>
          <p className="mt-2.5">
            {admin?.instance_admin
              ? <Link to="/settings" search={enrollmentFixSearch(readiness.issues)} className="font-semibold underline underline-offset-2 hover:opacity-80">{t('enrollLive.configIssues.openSettings')} →</Link>
              : <span>{t('enrollLive.configIssues.contactAdmin')}</span>}
          </p>
        </div>
      )}

      {enrollConfig.k === 'error' && (
        <div role="alert" data-testid="windows-readiness-error-banner" className="rounded-card border border-danger/30 bg-danger-soft p-4 text-[12px] text-danger">
          <p className="flex items-start gap-2 font-semibold">
            <AlertTriangle className="mt-[1px] size-4 shrink-0" aria-hidden />
            <span>{enrollConfig.message}</span>
          </p>
          {admin?.instance_admin && (
            <p className="mt-2">
              <Link to="/settings" search={enrollmentFixSearch(readiness.issues)} className="font-semibold underline underline-offset-2 hover:opacity-80">{t('enrollLive.configIssues.openSettings')} →</Link>
            </p>
          )}
        </div>
      )}

      <WindowsMsiWarning />

      {canIssue ? (
      <Card className="overflow-hidden" data-testid="windows-issue-card">
        <div className="card-head">
          <IconTile size="sm"><Monitor className="size-4" /></IconTile>
          <Monitor className="size-4 text-ink-3" aria-hidden />
          <MechLabel>{t('enrollLive.windows.title')}</MechLabel>
        </div>
        <div className="space-y-3 p-5">
          <p className="text-[12px] text-ink-2">{t('enrollLive.windows.subtitle')}</p>
          {groups.k === 'error' && <p role="alert" className="text-[12px] text-danger">{groups.message}</p>}
          <label className="flex flex-col gap-1.5">
            <span className="label-mech">{t('enrollLive.windows.group')}</span>
            <select
              data-testid="windows-group-select"
              value={groupId}
              disabled={groups.k !== 'ready' || issuing}
              onChange={(e) => setGroupId(e.target.value)}
              className={selectCls}
            >
              {groups.k === 'loading' && <option value="">{t('enrollLive.loadingGroups')}</option>}
              {groups.k === 'ready' && groups.data.length === 0 && <option value="">{t('enrollLive.noGroups')}</option>}
              {groups.k === 'ready' && groups.data.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
            </select>
          </label>
          <label className="flex flex-col gap-1.5">
            <span className="label-mech">{t('enrollLive.windows.ttl')}</span>
            <select
              data-testid="windows-ttl-select"
              value={ttlSeconds}
              disabled={issuing}
              onChange={(e) => setTtlSeconds(Number(e.target.value))}
              className={selectCls}
            >
              {WINDOWS_TTL_OPTIONS.map((o) => (
                <option key={o.seconds} value={o.seconds}>{t('enrollLive.windows.' + o.key)}</option>
              ))}
            </select>
          </label>
          <p className="text-[11px] text-ink-3">{t('enrollLive.windows.singleUseNote')}</p>
          <Button
            variant="primary"
            className="w-full"
            data-testid="windows-issue-button"
            disabled={!canSubmit}
            onClick={() => void issue()}
          >
            {issuing ? <Loader2 className="size-4 animate-spin" /> : <Plus className="size-4" />}
            {issuing ? t('enrollLive.windows.issuing') : t('enrollLive.windows.issue')}
          </Button>
          {seatsFull(license) && (
            <p className="text-[13px] text-safety-ink">
              {t('enrollWizard.checks.seats.missingFull', { used: license?.devices_used ?? 0, total: license?.seats ?? 0 })}
            </p>
          )}
          {issueError && (
            <p role="alert" className="rounded-ctl border border-danger/30 bg-danger-soft px-3 py-2 text-[12px] text-danger">
              {t('enrollLive.windows.issueError', { message: issueError })}
            </p>
          )}
        </div>
      </Card>
      ) : null}

      {issued && (
        <Card className="overflow-hidden" data-testid="windows-issued-card">
          <div className="card-head">
            <IconTile size="sm"><Download className="size-4" /></IconTile>
            <h2>{t('enrollLive.windows.commandsTitle')}</h2>
            <span className="ml-auto flex items-center gap-2">
              <Badge tone={statusTone(issued.status)}>{t('enroll.status.' + issued.status, { defaultValue: issued.status })}</Badge>
            </span>
          </div>
          <div className="space-y-3 p-5">
            <dl className="grid grid-cols-2 gap-3 text-[12px]">
              <div>
                <dt className="label-mech">{t('enrollLive.windows.groupSummary')}</dt>
                <dd>{groupName(issued.group_id)}</dd>
              </div>
              <div>
                <dt className="label-mech">{t('enrollLive.windows.expiresSummary')}</dt>
                <dd className="tnum">{issued.expires_at ? fmtDateTime(Date.parse(issued.expires_at)) : t('enrollLive.noExpiry')}</dd>
              </div>
              <div className="col-span-2">
                <dt className="label-mech">{t('enrollLive.windows.tokenIdSummary')}</dt>
                <dd className="break-all font-mono" data-testid="windows-issued-id">{issued.id || '—'}</dd>
              </div>
              <div className="col-span-2">
                <dt className="label-mech">{t('enrollLive.windows.serverSummary')}</dt>
                <dd className="break-all font-mono">{issued.server_address}</dd>
              </div>
              <div className="col-span-2">
                <dt className="label-mech">{t('enrollLive.windows.tokenSummary')}</dt>
                <dd className="break-all font-mono">{issued.token}</dd>
              </div>
            </dl>

            <WindowsIssuedCommands issued={issued}>
              {canIssue && (
                <Button
                  variant="danger"
                  data-testid="windows-revoke-token"
                  disabled={!issued.id || revoking || issued.status === 'revoked'}
                  onClick={() => void revokeIssued()}
                >
                  {revoking ? <Loader2 className="size-4 animate-spin" /> : <Ban className="size-4" />}
                  {revoking ? t('enrollLive.windows.revoking') : t('enrollLive.windows.revokeToken')}
                </Button>
              )}
              <Button onClick={() => onIssuedChange(null)}>{t('common.close')}</Button>
            </WindowsIssuedCommands>
          </div>
        </Card>
      )}
    </div>
  )
}
