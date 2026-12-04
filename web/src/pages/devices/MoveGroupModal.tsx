import { useEffect, useMemo, useState } from 'react'
import { AlertTriangle, ArrowRightLeft, Loader2, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button, Card, MechLabel } from '../../components/ui'
import { fetchPolicies, moveDeviceGroup, type ApiDeviceDetail } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { useTaxonomy } from '../../app/Taxonomy'
import { useToast } from '../../app/toast'

export function MoveGroupModal({
  base,
  device,
  credentials,
  onClose,
  onMoved,
}: {
  base: string
  device: ApiDeviceDetail
  credentials: RequestCredentials
  onClose: () => void
  onMoved: (updated: ApiDeviceDetail) => void
}) {
  const { t } = useTranslation()
  const toast = useToast()
  const { groups, siteName, groupName } = useTaxonomy()

  const sameSiteGroups = useMemo(
    () => groups.filter((g) => g.site_id === device.site_id && g.id !== device.group_id),
    [groups, device.site_id, device.group_id],
  )
  const otherSiteGroups = useMemo(
    () => groups.filter((g) => g.site_id !== device.site_id),
    [groups, device.site_id],
  )

  const [targetGroupId, setTargetGroupId] = useState('')
  const [publishedByGroup, setPublishedByGroup] = useState<Map<string, boolean> | null>(null)
  const [busy, setBusy] = useState(false)
  const [errorMsg, setErrorMsg] = useState<string | null>(null)

  useEffect(() => {
    const ac = new AbortController()
    let cancelled = false
    const loadPolicies = async () => {
      const map = new Map<string, boolean>()
      let pageToken = ''
      const seen = new Set<string>()
      try {
        do {
          if (seen.has(pageToken)) break
          seen.add(pageToken)
          const page = await fetchPolicies(base, { signal: ac.signal, credentials, pageToken })
          for (const p of page.policies) {
            if (p.published_version != null && p.published_version > 0) {
              map.set(p.group_id, true)
            } else if (!map.has(p.group_id)) {
              map.set(p.group_id, false)
            }
          }
          pageToken = page.next_page_token
        } while (pageToken)
        if (!cancelled) setPublishedByGroup(map)
      } catch {
        // Non-blocking: if policies cannot be fetched, leave warning neutral.
      }
    }
    void loadPolicies()
    return () => {
      cancelled = true
      ac.abort()
    }
  }, [base, credentials])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !busy) onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [busy, onClose])

  const selectedGroup = useMemo(
    () => sameSiteGroups.find((g) => g.id === targetGroupId) ?? null,
    [sameSiteGroups, targetGroupId],
  )
  const missingPublishedPolicy =
    selectedGroup != null && publishedByGroup != null && publishedByGroup.get(selectedGroup.id) !== true
  const willCloseShift =
    selectedGroup != null && device.holder_present && selectedGroup.device_mode !== 'shared_login'

  const submit = async () => {
    if (!targetGroupId || busy) return
    setBusy(true)
    setErrorMsg(null)
    try {
      const updated = await moveDeviceGroup(base, device.id, targetGroupId, { credentials })
      toast({ tone: 'ok', title: t('device.moveGroupModal.done', { group: groupName(updated.group_id) }) })
      onMoved(updated)
      onClose()
    } catch (e) {
      setErrorMsg(formatUserError(e, t, 'device.moveGroupModal.error'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
      role="dialog"
      aria-modal="true"
      aria-labelledby="move-group-title"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onClose()
      }}
    >
      <Card className="w-full max-w-lg overflow-hidden shadow-lg">
        <div className="flex items-center gap-2 border-b border-line bg-sunken px-5 py-3">
          <ArrowRightLeft className="size-4 text-ink-3" aria-hidden />
          <span id="move-group-title"><MechLabel>{t('device.moveGroupModal.title')}</MechLabel></span>
          <button
            type="button"
            disabled={busy}
            onClick={onClose}
            aria-label={t('confirm.cancel')}
            className="ml-auto rounded-ctl p-1 text-ink-3 hover:bg-surface hover:text-ink"
          >
            <X className="size-4" />
          </button>
        </div>

        <div className="space-y-4 p-5 text-[13px]">
          <div className="rounded-ctl border border-line bg-sunken px-3 py-2">
            <div className="text-[11px] text-ink-3">{t('device.moveGroupModal.current')}</div>
            <div className="mt-0.5 font-medium text-ink">
              {siteName(device.site_id)} · {groupName(device.group_id)}
            </div>
          </div>

          <label className="block space-y-1.5">
            <span className="label-mech block">{t('device.moveGroupModal.targetLabel')}</span>
            <select
              aria-label={t('device.moveGroupModal.targetLabel')}
              value={targetGroupId}
              disabled={busy || sameSiteGroups.length === 0}
              onChange={(e) => setTargetGroupId(e.target.value)}
              className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[13px] text-ink outline-none focus:border-ink"
            >
              <option value="">{t('device.moveGroupModal.selectPlaceholder')}</option>
              {sameSiteGroups.length > 0 && (
                <optgroup label={t('device.moveGroupModal.sameSiteGroup', { site: siteName(device.site_id) })}>
                  {sameSiteGroups.map((g) => (
                    <option key={g.id} value={g.id}>
                      {g.name} ({t('mode.' + g.device_mode, { defaultValue: g.device_mode })})
                    </option>
                  ))}
                </optgroup>
              )}
              {otherSiteGroups.length > 0 && (
                <optgroup label={t('device.moveGroupModal.otherSiteGroup')}>
                  {otherSiteGroups.map((g) => (
                    <option key={g.id} value={g.id} disabled>
                      {siteName(g.site_id)} · {g.name}
                    </option>
                  ))}
                </optgroup>
              )}
            </select>
          </label>

          {sameSiteGroups.length === 0 && (
            <p className="text-[12px] text-ink-3">{t('device.moveGroupModal.noSameSiteGroups')}</p>
          )}

          <p className="text-[12px] text-ink-3">{t('device.moveGroupModal.crossSiteHint')}</p>

          {missingPublishedPolicy && (
            <div
              role="status"
              data-testid="move-group-no-policy-warn"
              className="flex items-start gap-2 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[12px] text-safety-ink"
            >
              <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden />
              <span>{t('device.moveGroupModal.noPublishedPolicyWarn')}</span>
            </div>
          )}

          {willCloseShift && (
            <div
              role="status"
              className="rounded-ctl border border-line bg-sunken px-3 py-2 text-[12px] text-ink-2"
            >
              {t('device.moveGroupModal.shiftCloseNote')}
            </div>
          )}

          {errorMsg && (
            <div role="alert" className="rounded-ctl border border-danger/30 bg-danger-soft px-3 py-2 text-[12px] text-danger">
              {errorMsg}
            </div>
          )}

          <div className="flex items-center justify-end gap-2 border-t border-line pt-4">
            <Button size="sm" disabled={busy} onClick={onClose}>
              {t('confirm.cancel')}
            </Button>
            <Button size="sm" variant="primary" disabled={busy || !targetGroupId} onClick={() => void submit()}>
              {busy ? <Loader2 className="size-3.5 animate-spin" /> : <ArrowRightLeft className="size-3.5" />}
              {busy ? t('device.moveGroupModal.submitting') : t('device.moveGroupModal.submit')}
            </Button>
          </div>
        </div>
      </Card>
    </div>
  )
}
