import { ClipboardCheck } from 'lucide-react'
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import { Badge, Button, Card, IconTile } from '../../components/ui'
import {
  approveCentralTask,
  fetchCentralTasks,
  pollCentralTasks,
  rejectCentralTask,
  type ApiCentralTask,
} from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { fmtDateTime } from '../../lib/format'

/**
 * Central console task approval (Item 258, Task 10–11). An instance admin sees the queue an
 * operator proposed and approves or rejects with a reason. Only refresh_status and sync_license
 * are executable; backup_local and upgrade_official arrive in a later release and are shown
 * with their status but never offered an approve button. The pre-approval policy and the
 * maintenance window (with its timezone) live in the Updates tab of the instance settings card,
 * so this panel does not duplicate them.
 */

const EXECUTABLE = new Set(['refresh_status', 'sync_license'])

// backupRefOf reads the pre-upgrade backup basename the MDM reported. A path is never shown.
function backupRefOf(task: ApiCentralTask): string {
  const meta = task.result_meta
  const ref = meta && typeof meta === 'object' && typeof (meta as Record<string, unknown>).backup_ref === 'string'
    ? String((meta as Record<string, unknown>).backup_ref)
    : ''
  return ref.includes('/') || ref.includes('\\') ? '' : ref
}

const STATUS_TONE: Record<string, 'ok' | 'danger' | 'warn' | 'neutral'> = {
  pending_customer_approval: 'warn',
  approved: 'ok',
  executing: 'warn',
  succeeded: 'ok',
  failed: 'danger',
  rejected: 'danger',
  expired: 'warn',
  cancelled: 'danger',
  manual_check_required: 'warn',
  manual_recovery_required: 'danger',
}

// The server reports a failed task as an English error chain. Its stable prefixes (set in
// server/internal/central/inprocess.go) pick a plain sentence, so the raw text stays off screen.
const CAUSES: [RegExp, string][] = [
  [/is not wired/, 'unavailable'],
  [/^refresh status:/, 'statusSend'],
  [/^(request approved license:|central returned no signed license)/, 'licenseFetch'],
  [/^apply signed license:/, 'licenseApply'],
  [/^local backup: a backup is already running/, 'backupBusy'],
  [/^local backup: no backup destination/, 'backupNoFolder'],
  [/^local backup:/, 'backupFailed'],
  [/not connected to a license server/, 'notConnected'],
  [/bundle download refused/, 'download'],
  [/^(apply official upgrade:|record update run:)/, 'upgradeFailed'],
]

function causeOf(task: ApiCentralTask): string {
  const error = task.error_message ?? ''
  const known = CAUSES.find(([pattern]) => pattern.test(error))
  if (known) return known[1]
  // An update that fails later, inside the updater, carries free text; the summary names it.
  if (task.result_summary === 'official upgrade failed') return 'upgradeFailed'
  return error || task.result_summary ? 'unknown' : ''
}

export function CentralTasksPanel({ base }: { base: string }) {
  const { t } = useTranslation()
  const [tasks, setTasks] = useState<ApiCentralTask[]>([])
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()

  // A newer console may propose an action this build does not know: show its code.
  const actionName = (task: ApiCentralTask) => t('instance.centralTasks.actionLabel.' + task.action_type, { defaultValue: task.action_type })

  const load = useCallback(async () => {
    try {
      setTasks(await fetchCentralTasks(base))
    } catch (error) {
      setMessage(formatUserError(error, t, 'instance.centralTasks.loadError'))
    }
  }, [base, t])

  useEffect(() => { void load() }, [load])

  async function run(action: () => Promise<void>, okMessage: string) {
    setBusy(true)
    setMessage('')
    try {
      await action()
      setMessage(okMessage)
      await load()
    } catch (error) {
      setMessage(formatUserError(error, t, 'instance.centralTasks.actionError'))
    } finally { setBusy(false) }
  }

  async function approve(task: ApiCentralTask) {
    if (!EXECUTABLE.has(task.action_type)) return
    const ok = await askConfirm(t('instance.centralTasks.approveConfirm', { action: actionName(task) }), {
      title: t('instance.centralTasks.approveTitle'),
      confirmLabel: t('instance.centralTasks.approve'),
    })
    if (!ok) return
    await run(() => approveCentralTask(base, task.id), t('instance.centralTasks.approved'))
  }

  async function reject(task: ApiCentralTask) {
    const reason = window.prompt(t('instance.centralTasks.rejectPrompt'))
    if (reason === null) return
    await run(() => rejectCentralTask(base, task.id, reason.slice(0, 500)), t('instance.centralTasks.rejected'))
  }

  return (
    <Card className="overflow-hidden" data-testid="central-tasks-panel" data-spot="tasks">
      <div className="card-head">
        <IconTile size="sm"><ClipboardCheck className="size-4" /></IconTile>
        <h2 className="title-card">{t('instance.centralTasks.title')}</h2>
        <Button type="button" disabled={busy} onClick={() => void run(() => pollCentralTasks(base), t('instance.centralTasks.polled'))}>
          {t('instance.centralTasks.refresh')}
        </Button>
      </div>
      <p className="px-5 pt-3 text-[13px] text-ink-3">{t('instance.centralTasks.hint')}</p>

      {tasks.length === 0
        ? <p className="px-5 py-3 text-[13px] text-ink-2">{t('instance.centralTasks.empty')}</p>
        : (
          <div className="table-wrap px-5 py-3">
            <table className="w-full text-[13px] [&_td]:py-1.5 [&_td]:pr-4 [&_td]:align-top [&_th]:pr-4">
              <thead><tr>
                <th className="text-left">{t('instance.centralTasks.action')}</th>
                <th className="text-left">{t('instance.centralTasks.status')}</th>
                <th className="text-left">{t('instance.centralTasks.proposed')}</th>
                <th className="text-left">{t('instance.centralTasks.expires')}</th>
                <th className="text-left">{t('instance.centralTasks.controls')}</th>
              </tr></thead>
              <tbody>
                {tasks.map((task) => {
                  const pending = task.status === 'pending_customer_approval'
                  const executable = EXECUTABLE.has(task.action_type)
                  const cause = task.status === 'failed' ? causeOf(task) : ''
                  return (
                    <tr key={task.id}>
                      <td>{actionName(task)}</td>
                      {/* Nothing waits on the admin when this build cannot run the task. */}
                      <td><Badge tone={pending && !executable ? 'neutral' : STATUS_TONE[task.status] ?? 'neutral'}>{pending && !executable ? t('instance.centralTasks.unsupported') : t('instance.centralTasks.statusLabel.' + task.status, { defaultValue: task.status })}</Badge></td>
                      <td>{fmtDateTime(Date.parse(task.proposed_at))}</td>
                      <td>{fmtDateTime(Date.parse(task.expires_at))}</td>
                      <td className="flex flex-wrap gap-2">
                        {pending && executable && (
                          <>
                            <Button type="button" variant="primary" disabled={busy} onClick={() => void approve(task)}>
                              {t('instance.centralTasks.approve')}
                            </Button>
                            <Button type="button" disabled={busy} onClick={() => void reject(task)}>
                              {t('instance.centralTasks.reject')}
                            </Button>
                          </>
                        )}
                        {pending && !executable && (
                          <span className="text-ink-3">{t('instance.centralTasks.notExecutable')}</span>
                        )}
                        {cause && <span className="text-ink-2">{t('instance.centralTasks.cause.' + cause)}</span>}
                        {(task.status === 'manual_recovery_required' || task.status === 'manual_check_required') && (
                          // A recovery state is informational only: the runbook is a human
                          // procedure, so the panel never offers an automatic MSI downgrade.
                          <span className="text-ink-3">
                            {t('instance.centralTasks.manualRequired.' + task.status, { backup: backupRefOf(task) || '—' })}
                          </span>
                        )}
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        )}

      <p role="status" className="px-5 pb-4 text-[13px] text-ink-2">{message}</p>
      {confirmDialog}
    </Card>
  )
}
