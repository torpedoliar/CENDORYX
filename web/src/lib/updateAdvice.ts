import type { ApiUpdateRun } from './api'

export type UpdateAdvice =
  | 'manual_recovery_required'
  | 'manual_check_required'
  | 'restored'
  | 'rollback_cancelled'
  | 'superseded'
  | ''

/** What one update run, on its own, leaves for the admin to do. */
function ownAdvice(run: ApiUpdateRun): UpdateAdvice {
  if (run.status === 'succeeded') return ''
  if (run.status !== 'rolled_back' && run.status !== 'failed') return 'manual_check_required'
  const reason = `${run.rollback_reason ?? ''} ${run.error_message ?? ''}`
  // Nothing was replaced when the backup before the update failed.
  if (/pre-update backup failed/i.test(reason)) return ''
  // The message is matched too: a record read straight from the updater carries no flags.
  if (!run.db_restored && (run.migrations_applied || /DB restore failed/i.test(reason))) return 'manual_recovery_required'
  // The Windows installer migrates by itself, never restores the database and leaves no flags.
  const msi = /msi installation failed|update verification failed|rolled back to /i.test(reason)
  if (run.status === 'failed') return msi || run.db_restored ? 'manual_check_required' : ''
  // A rolled back rollback stayed on the version it started from.
  if (run.trigger === 'rollback') return 'rollback_cancelled'
  return msi ? 'manual_check_required' : 'restored'
}

/** history is newest first, so a success that came later sits before index. */
export function updateAdvice(history: ApiUpdateRun[], index: number): UpdateAdvice {
  const run = history[index]
  const own = ownAdvice(run)
  if (run.status === 'succeeded' || !history.slice(0, index).some((r) => r.status === 'succeeded')) return own
  // The pre-upgrade backup now holds old data: restoring it would overwrite newer data.
  return own || run.backup_path ? 'superseded' : ''
}
