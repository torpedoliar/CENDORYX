import type { TFunction } from 'i18next'
import type { ApiDeviceDetail } from './api'

/** Sentinel the agent reports for "no policy": the server stores it as 0 (ADR 0067). */
export const NO_POLICY_VERSION = 2147483647

/**
 * Two-stage release (ADR 0067), in plain words: `pending` while the handset still has to
 * lift its restrictions, `done` once nothing is left to wait for. A retired device without
 * a state was released at once, so it is done too.
 */
export function releaseView(d: Pick<ApiDeviceDetail, 'retired_at' | 'release_state' | 'release_deadline'>, t: TFunction): string | null {
  if (d.retired_at == null) return null
  const pending = d.release_state === 'pending'
  const deadline = pending && d.release_deadline ? new Date(d.release_deadline) : null
  if (deadline && !Number.isNaN(deadline.getTime())) {
    return t('device.releasePendingUntil', {
      date: deadline.toLocaleDateString('id-ID', { day: 'numeric', month: 'short', year: 'numeric' }),
    })
  }
  return pending ? t('device.releasePending') : t('device.releaseDone')
}

/** A policy version for the screen: the marker and 0 mean "no policy", never "v0". */
export function policyVersionLabel(v: number | undefined): string | null {
  if (v == null || v === 0 || v === NO_POLICY_VERSION) return null
  return 'v' + v
}
