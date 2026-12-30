import { useTranslation } from 'react-i18next'
import { Settings2 } from 'lucide-react'
import { Card, CardHead } from './shared'
import { FormRow, inputCls } from '../../../components/Modal'
import type { UpdatesDraftFields } from '../UpdatesPanel'

/**
 * The optional update settings (release channel, phone-app rollout, central task policy and
 * maintenance hours). The nightly auto-install (updates_window_enabled/time) is gone from the
 * screen per contract 2; its fields stay in the draft so nothing else is rewritten.
 */
export function UpdateSettings({ draft, onUpdate }: {
  draft: UpdatesDraftFields
  onUpdate: (patch: Partial<UpdatesDraftFields>) => void
  onSaved?: () => void
}) {
  const { t } = useTranslation()
  const k = (key: string) => t('instance.updates.g.settings.' + key)
  return (
    <Card>
      <CardHead icon={Settings2} tone="neutral" title={k('title')} />
      <p className="px-4 pt-3 text-[13px] text-ink-3 sm:px-5">{k('hint')}</p>
      <div className="grid gap-5 p-4 sm:p-5 lg:grid-cols-2">
        <fieldset className="min-w-0 space-y-3">
          <legend className="font-semibold">{k('maintTitle')}</legend>
          <p className="text-[13px] text-ink-3">{k('maintHint')}</p>
          <label className="flex items-center gap-2 text-[13px] font-medium">
            <input type="checkbox" checked={draft.central_maintenance_window_enabled}
              onChange={(e) => onUpdate({ central_maintenance_window_enabled: e.target.checked })} />
            {k('windowEnabled')}
          </label>
          <div className="grid gap-3 sm:grid-cols-3">
            <FormRow label={k('start')}>
              <input className={inputCls} value={draft.central_maintenance_window_start} placeholder="01:00" aria-label={k('start')}
                onChange={(e) => onUpdate({ central_maintenance_window_start: e.target.value })} />
            </FormRow>
            <FormRow label={k('end')}>
              <input className={inputCls} value={draft.central_maintenance_window_end} placeholder="04:00" aria-label={k('end')}
                onChange={(e) => onUpdate({ central_maintenance_window_end: e.target.value })} />
            </FormRow>
            <FormRow label={k('tz')}>
              <input className={inputCls} value={draft.central_maintenance_window_timezone} placeholder="Asia/Jakarta" aria-label={k('tz')}
                onChange={(e) => onUpdate({ central_maintenance_window_timezone: e.target.value })} />
            </FormRow>
          </div>
          <FormRow label={k('channel')}>
            <select className={inputCls} value={draft.updates_channel} aria-label={k('channel')}
              onChange={(e) => onUpdate({ updates_channel: e.target.value })}>
              <option value="stable">{k('stable')}</option>
              <option value="pilot">{k('pilot')}</option>
            </select>
          </FormRow>
        </fieldset>

        <fieldset className="min-w-0 space-y-3">
          <legend className="font-semibold">{k('policyTitle')}</legend>
          <p className="text-[13px] text-ink-3">{k('policyHint')}</p>
          <label className="flex items-center gap-2 text-[13px]">
            <input type="checkbox" checked={draft.central_auto_approve_sync_license}
              onChange={(e) => onUpdate({ central_auto_approve_sync_license: e.target.checked })} />
            {k('autoSync')}
          </label>
          <label className="flex items-center gap-2 text-[13px]">
            <input type="checkbox" checked={draft.central_auto_approve_backup}
              onChange={(e) => onUpdate({ central_auto_approve_backup: e.target.checked })} />
            {k('autoBackup')}
          </label>
          <label className="flex items-center gap-2 text-[13px]">
            <input type="checkbox" checked={draft.central_auto_approve_upgrade}
              onChange={(e) => onUpdate({ central_auto_approve_upgrade: e.target.checked })} />
            {k('autoUpgrade')}
          </label>
          <div className="border-t border-line pt-3">
            <p className="mb-2 font-semibold">{k('agentTitle')}</p>
            <div className="grid gap-3 sm:grid-cols-2">
              <FormRow label={k('agentChannel')}>
                <select className={inputCls} value={draft.agent_update_channel} aria-label={k('agentChannel')}
                  onChange={(e) => onUpdate({ agent_update_channel: e.target.value })}>
                  <option value="stable">{k('stable')}</option>
                  <option value="pilot">{k('pilot')}</option>
                </select>
              </FormRow>
              <FormRow label={k('agentPercent')}>
                <div className="flex items-center gap-2">
                  <input className="w-full" type="range" min={0} max={100} value={draft.agent_update_rollout_percent}
                    aria-label={k('agentPercent')} onChange={(e) => onUpdate({ agent_update_rollout_percent: Number(e.target.value) })} />
                  <input className={inputCls + ' w-20 text-right'} type="number" min={0} max={100} value={draft.agent_update_rollout_percent}
                    onChange={(e) => onUpdate({ agent_update_rollout_percent: Math.max(0, Math.min(100, Number(e.target.value) || 0)) })} />
                </div>
              </FormRow>
            </div>
          </div>
        </fieldset>
      </div>
    </Card>
  )
}
