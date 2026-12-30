import type { ApiUpdateRun } from './api'

export type UpdateAdvice =
  | 'manual_recovery_required'
  | 'manual_check_required'
  | 'restored'
  | 'rollback_cancelled'
  | 'superseded'
  | ''

/** Recorded by native updates since 0.6.0; a run with none of the four is an old record. */
type AdviceRun = ApiUpdateRun & {
  step?: string
  reason_code?: string
  recovered?: boolean
  data_unchanged?: boolean
}

export type UpdateKind = 'ok' | 'not_started' | 'restored' | 'check' | 'help'

/**
 * What one update run, on its own, leaves for the admin to do. The server gives an upgrade task the
 * same meaning (server/internal/central/tasks.go); web/dev/update-advice-cases.json pins both.
 */
function ownAdvice(run: AdviceRun): UpdateAdvice {
  if (run.status === 'succeeded') return ''
  if (run.status !== 'rolled_back' && run.status !== 'failed') return 'manual_check_required'
  const reason = `${run.rollback_reason ?? ''} ${run.error_message ?? ''}`.trim()
  const backupFailed = /pre-update backup failed/i.test(reason)
  // A manual rollback is judged as before: it has no steps.
  if ((run.step || run.reason_code || run.recovered || run.data_unchanged) && run.trigger !== 'rollback') {
    const restoreFailed = !run.db_restored && (run.migrations_applied || /DB restore failed/i.test(reason))
    if (!run.recovered || restoreFailed) return 'manual_recovery_required'
    if (run.step === 'verify' || run.step === 'backup' || backupFailed) return '' // nothing was replaced
    return run.db_restored || run.data_unchanged ? 'restored' : 'manual_check_required'
  }
  // Nothing was replaced when the backup before the update failed.
  if (backupFailed) return ''
  // The message is matched too: a record read straight from the updater carries no flags.
  if (!run.db_restored && (run.migrations_applied || /DB restore failed/i.test(reason))) return 'manual_recovery_required'
  if (run.status === 'failed') {
    // The Windows installer migrates by itself, never restores the database and leaves no flags.
    const msi = /msi installation failed|update verification failed|rolled back to /i.test(reason)
    return msi || run.db_restored ? 'manual_check_required' : ''
  }
  // A rolled back rollback stayed on the version it started from.
  if (run.trigger === 'rollback') return 'rollback_cancelled'
  // A false flag cannot be told from a missing one, so it proves nothing: besides a restore, only
  // a step the updater takes before it migrates shows that the data never moved.
  const stoppedEarly = /^(backup migrations|install migrations): /.test(reason)
  return run.db_restored || stoppedEarly ? 'restored' : 'manual_check_required'
}

/** The same verdict, as the screens name it (server: central.UpdateKind). */
export function updateKind(run: ApiUpdateRun): UpdateKind {
  if (run.status === 'succeeded') return 'ok'
  const advice = ownAdvice(run)
  if (advice === 'restored') return 'restored'
  if (advice === 'manual_recovery_required') return 'help'
  return advice === 'manual_check_required' ? 'check' : 'not_started'
}

/** history is newest first, so a success that came later sits before index. */
export function updateAdvice(history: ApiUpdateRun[], index: number): UpdateAdvice {
  const run = history[index]
  const own = ownAdvice(run)
  if (run.status === 'succeeded' || !history.slice(0, index).some((r) => r.status === 'succeeded')) return own
  // The pre-upgrade backup now holds old data: restoring it would overwrite newer data.
  return own || run.backup_path ? 'superseded' : ''
}
