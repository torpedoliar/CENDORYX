import type { ApiBackupsList } from './api'

export type BackupOutcome = { state: 'waiting' | 'unknown' | 'failed' } | { state: 'succeeded'; file?: string }

/**
 * What to say after "Back up now" answered 202. `known` holds the run ids listed before the
 * click. No new manual run is not a failure: the 202 may have been waiting behind another
 * backup, so there is nothing of ours to report.
 */
export function backupOutcome(list: ApiBackupsList, known: Set<string>): BackupOutcome {
  if (list.running) return { state: 'waiting' }
  const run = list.runs.find((r) => r.trigger === 'manual' && !known.has(r.id))
  if (!run) return { state: 'unknown' }
  return run.status === 'succeeded' ? { state: 'succeeded', file: run.file_name } : { state: 'failed' }
}
