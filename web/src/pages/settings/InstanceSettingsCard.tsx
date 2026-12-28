import { useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Mail, Send, Server as ServerIcon } from 'lucide-react'
import { Button, Card, Segmented, IconTile } from '../../components/ui'
import { FormRow, inputCls } from '../../components/Modal'
import {
  fetchInstanceNetwork, fetchInstanceSettings, resolveApiBase, saveInstanceSettings, testInstanceNotification,
  type ApiInstanceNetwork, type ApiInstanceSettings, type ApiInstanceSettingsPatch,
} from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { useSession } from '../../app/AuthSession'
import { ProxyGuide } from './ProxyGuide'
import { AgentApkPanel } from './AgentApkPanel'
import { BackupPanel } from './BackupPanel'
import { UpdatesPanel } from './UpdatesPanel'

type Tab = 'notify' | 'security' | 'network' | 'agent' | 'backup' | 'updates' | 'retention'

/** Editable copy of the settings; secrets start empty and are only sent when typed. */
type Draft = Omit<ApiInstanceSettings, 'smtp_password_set' | 'telegram_bot_token_set' | 'backup_passphrase_set' | 'secrets_writable' | 'agent_apk_ca_set'> & {
  smtp_password: string
  telegram_bot_token: string
  backup_passphrase: string
  clear_smtp_password: boolean
  clear_telegram_bot_token: boolean
  clear_backup_passphrase: boolean
}

const NUMBER_FIELDS = ['session_hours', 'login_max_attempts', 'login_lock_seconds', 'login_lock_max_seconds', 'login_ip_burst', 'login_ip_per_minute', 'custody_retention_days',
  'enroll_per_token_per_minute', 'enroll_global_per_minute', 'backup_retention_count', 'agent_update_rollout_percent'] as const
const TEXT_FIELDS = ['smtp_addr', 'smtp_from', 'smtp_user', 'alert_email_to', 'alert_telegram_chat_id',
  'dashboard_url', 'dashboard_internal_url', 'agent_host', 'agent_extra_hosts', 'trusted_proxies', 'agent_apk_ca_pem',
  'backup_time', 'backup_dir', 'updates_window_time', 'updates_channel', 'agent_update_channel',
  'central_maintenance_window_start', 'central_maintenance_window_end', 'central_maintenance_window_timezone'] as const

function draftOf(s: ApiInstanceSettings): Draft {
  return {
    smtp_addr: s.smtp_addr, smtp_from: s.smtp_from, smtp_user: s.smtp_user,
    alert_email_to: s.alert_email_to, alert_telegram_chat_id: s.alert_telegram_chat_id,
    session_hours: s.session_hours, login_max_attempts: s.login_max_attempts, login_lock_seconds: s.login_lock_seconds,
    login_lock_max_seconds: s.login_lock_max_seconds, login_ip_burst: s.login_ip_burst, login_ip_per_minute: s.login_ip_per_minute,
    custody_retention_days: s.custody_retention_days,
    dashboard_url: s.dashboard_url, dashboard_internal_url: s.dashboard_internal_url, agent_host: s.agent_host,
    agent_extra_hosts: s.agent_extra_hosts, trusted_proxies: s.trusted_proxies, agent_apk_ca_pem: s.agent_apk_ca_pem ?? '',
    enroll_per_token_per_minute: s.enroll_per_token_per_minute, enroll_global_per_minute: s.enroll_global_per_minute,
    backup_enabled: s.backup_enabled, backup_time: s.backup_time, backup_dir: s.backup_dir, backup_retention_count: s.backup_retention_count,
    updates_window_enabled: s.updates_window_enabled, updates_window_time: s.updates_window_time,
    central_auto_approve_sync_license: s.central_auto_approve_sync_license,
    central_auto_approve_backup: s.central_auto_approve_backup,
    central_auto_approve_upgrade: s.central_auto_approve_upgrade,
    central_maintenance_window_enabled: s.central_maintenance_window_enabled,
    central_maintenance_window_start: s.central_maintenance_window_start,
    central_maintenance_window_end: s.central_maintenance_window_end,
    central_maintenance_window_timezone: s.central_maintenance_window_timezone,
    updates_channel: s.updates_channel, agent_update_channel: s.agent_update_channel,
    agent_update_rollout_percent: s.agent_update_rollout_percent,
    smtp_password: '', telegram_bot_token: '', backup_passphrase: '',
    clear_smtp_password: false, clear_telegram_bot_token: false, clear_backup_passphrase: false,
  }
}

/** Only what changed: unchanged fields stay out of the PUT, so nothing is overwritten by accident. */
function patchOf(loaded: ApiInstanceSettings, d: Draft): ApiInstanceSettingsPatch {
  const p: ApiInstanceSettingsPatch = {}
  for (const k of TEXT_FIELDS) if (d[k].trim() !== (loaded[k] ?? '').trim()) p[k] = d[k].trim()
  for (const k of NUMBER_FIELDS) if (d[k] !== loaded[k]) p[k] = d[k]
  if (d.backup_enabled !== loaded.backup_enabled) p.backup_enabled = d.backup_enabled
  if (d.updates_window_enabled !== loaded.updates_window_enabled) p.updates_window_enabled = d.updates_window_enabled
  if (d.central_auto_approve_sync_license !== loaded.central_auto_approve_sync_license) p.central_auto_approve_sync_license = d.central_auto_approve_sync_license
  if (d.central_auto_approve_backup !== loaded.central_auto_approve_backup) p.central_auto_approve_backup = d.central_auto_approve_backup
  if (d.central_auto_approve_upgrade !== loaded.central_auto_approve_upgrade) p.central_auto_approve_upgrade = d.central_auto_approve_upgrade
  if (d.central_maintenance_window_enabled !== loaded.central_maintenance_window_enabled) p.central_maintenance_window_enabled = d.central_maintenance_window_enabled
  if (d.clear_smtp_password) p.smtp_password = ''
  else if (d.smtp_password !== '') p.smtp_password = d.smtp_password
  if (d.clear_telegram_bot_token) p.telegram_bot_token = ''
  else if (d.telegram_bot_token !== '') p.telegram_bot_token = d.telegram_bot_token
  if (d.clear_backup_passphrase) p.backup_passphrase = ''
  else if (d.backup_passphrase !== '') p.backup_passphrase = d.backup_passphrase
  return p
}

/**
 * Installation settings (pilot plan Task 2): mail and Telegram transport, sign-in security
 * and retention. They configure the server itself, so only an instance admin sees this card;
 * a change applies at once on every API process, no restart and no file to edit.
 */
export function InstanceSettingsCard({ initialTab }: { initialTab?: 'network' | 'agent' | 'backup' | 'updates' } = {}) {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const allowed = mode === 'api' && admin?.instance_admin === true
  const [tab, setTab] = useState<Tab>(initialTab ?? 'notify')
  useEffect(() => {
    if (initialTab) setTab(initialTab)
  }, [initialTab])
  const [loaded, setLoaded] = useState<ApiInstanceSettings | null>(null)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [failure, setFailure] = useState('')
  const [testTo, setTestTo] = useState({ email: '', telegram: '' })
  const [testing, setTesting] = useState<'' | 'email' | 'telegram'>('')

  const [network, setNetwork] = useState<ApiInstanceNetwork | null>(null)
  const [networkRev, setNetworkRev] = useState(0)

  const apply = useCallback((s: ApiInstanceSettings) => { setLoaded(s); setDraft(draftOf(s)) }, [])

  useEffect(() => {
    if (!base || !allowed) return
    const c = new AbortController()
    fetchInstanceSettings(base, { signal: c.signal, credentials: 'include' })
      .then((s) => { if (!c.signal.aborted) apply(s) })
      .catch((e: unknown) => { if (!c.signal.aborted) setFailure(formatUserError(e, t, 'instance.loadError')) })
    return () => c.abort()
  }, [apply, base, allowed, t])

  // Listener and certificate facts; refetched after a save, since a new agent hostname
  // issues a new leaf.
  useEffect(() => {
    if (!base || !allowed || tab !== 'network') return
    const c = new AbortController()
    fetchInstanceNetwork(base, { signal: c.signal, credentials: 'include' })
      .then((n) => { if (!c.signal.aborted) setNetwork(n) })
      .catch(() => { /* the guide still renders from the draft */ })
    return () => c.abort()
  }, [base, allowed, tab, networkRev])

  if (!base || !allowed) return null

  const set = <K extends keyof Draft>(k: K, v: Draft[K]) => { setDraft((d) => d ? { ...d, [k]: v } : d); setMessage('') }
  const patch = loaded && draft ? patchOf(loaded, draft) : {}
  const dirty = Object.keys(patch).length > 0

  const save = async () => {
    if (!dirty || busy) return
    setBusy(true); setMessage(''); setFailure('')
    try {
      apply(await saveInstanceSettings(base, patch, 'include'))
      setNetworkRev((n) => n + 1)
      setMessage(t('instance.saved'))
    } catch (e) {
      setFailure(formatUserError(e, t, 'instance.saveError'))
    } finally {
      setBusy(false)
    }
  }

  const sendTest = async (channel: 'email' | 'telegram') => {
    setTesting(channel); setMessage(''); setFailure('')
    try {
      await testInstanceNotification(base, channel, testTo[channel].trim(), 'include')
      setMessage(t('instance.testSent', { to: testTo[channel].trim() }))
    } catch (e) {
      setFailure(t('instance.testFailed', { reason: formatUserError(e, t) }))
    } finally {
      setTesting('')
    }
  }

  const num = (k: typeof NUMBER_FIELDS[number], min: number, max: number) => draft && (
    <FormRow label={t('instance.field.' + k)} hint={t('instance.fieldHint.' + k, { min, max })}>
      <input className={inputCls} type="number" min={min} max={max} value={draft[k]} aria-label={t('instance.field.' + k)}
        onChange={(e) => set(k, Number(e.target.value))} />
    </FormRow>
  )
  const text = (k: typeof TEXT_FIELDS[number], placeholder: string, hint = false) => draft && (
    <FormRow label={t('instance.field.' + k)} hint={hint ? t('instance.fieldHint.' + k) : undefined}>
      <input className={inputCls} value={draft[k]} placeholder={placeholder} spellCheck={false} aria-label={t('instance.field.' + k)}
        onChange={(e) => set(k, e.target.value)} />
    </FormRow>
  )
  const secret = (k: 'smtp_password' | 'telegram_bot_token', isSet: boolean) => draft && (
    <FormRow label={t('instance.field.' + k)} hint={isSet ? t('instance.secretSet') : t('instance.secretUnset')}>
      <input className={inputCls} type="password" autoComplete="new-password" value={draft[k]} aria-label={t('instance.field.' + k)}
        disabled={!loaded?.secrets_writable || draft[k === 'smtp_password' ? 'clear_smtp_password' : 'clear_telegram_bot_token']}
        placeholder={isSet ? '••••••••' : ''} onChange={(e) => set(k, e.target.value)} />
      {isSet && (
        <label className="mt-1 flex items-center gap-2 text-[12px] text-ink-2">
          <input type="checkbox" checked={draft[k === 'smtp_password' ? 'clear_smtp_password' : 'clear_telegram_bot_token']}
            onChange={(e) => set(k === 'smtp_password' ? 'clear_smtp_password' : 'clear_telegram_bot_token', e.target.checked)} />
          {t('instance.clearSecret')}
        </label>
      )}
    </FormRow>
  )

  return (
    <div className="mx-auto max-w-[1180px] px-4 pb-5 sm:px-6">
      <Card className="p-5 sm:p-6" data-spot={initialTab ? 'instance' : undefined}>
        <div className="flex flex-wrap items-center gap-2">
          <IconTile size="sm"><ServerIcon className="size-4" /></IconTile>
          <h2 className="title-card">{t('instance.title')}</h2>
          <div className="ml-auto max-w-full overflow-x-auto">
            <Segmented label={t('instance.title')} value={tab} onChange={setTab} options={[
              { value: 'notify', label: t('instance.tab.notify') },
              { value: 'security', label: t('instance.tab.security') },
              { value: 'network', label: t('instance.tab.network') },
              { value: 'agent', label: t('instance.tab.agent') },
              { value: 'backup', label: t('instance.tab.backup') },
              { value: 'updates', label: t('instance.tab.updates') },
              { value: 'retention', label: t('instance.tab.retention') },
            ]} />
          </div>
        </div>
        <p className="mt-1 text-[13px] text-ink-3">{t('instance.hint')}</p>
        {loaded && !loaded.secrets_writable && <p className="mt-3 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[13px] text-safety-ink">{t('instance.noMasterKey')}</p>}
        {failure && <p role="alert" className="mt-3 text-[13px] text-danger">{failure}</p>}
        {draft == null && !failure && <p className="mt-3 text-[13px] text-ink-3">{t('instance.loading')}</p>}
        {draft && loaded && tab === 'notify' && (
          <div className="mt-4 grid gap-6 lg:grid-cols-2">
            <fieldset className="min-w-0 space-y-3">
              <legend className="mb-2 flex items-center gap-2 font-semibold"><Mail className="size-4" aria-hidden />{t('instance.smtpTitle')}</legend>
              {text('smtp_addr', 'smtp.example.com:587')}
              {text('smtp_from', 'cendoryx@example.com')}
              {text('smtp_user', '')}
              {secret('smtp_password', loaded.smtp_password_set)}
              {text('alert_email_to', 'ops@example.com')}
              <div className="flex flex-wrap gap-2">
                <input className={inputCls} value={testTo.email} placeholder={t('instance.testTo')} aria-label={t('instance.testEmailTo')}
                  onChange={(e) => setTestTo({ ...testTo, email: e.target.value })} />
                <Button type="button" disabled={testing !== '' || dirty || !testTo.email.trim()} onClick={() => void sendTest('email')}>
                  <Send className="size-4" />{t('instance.testButton')}
                </Button>
              </div>
            </fieldset>
            <fieldset className="min-w-0 space-y-3">
              <legend className="mb-2 flex items-center gap-2 font-semibold"><Send className="size-4" aria-hidden />{t('instance.telegramTitle')}</legend>
              {secret('telegram_bot_token', loaded.telegram_bot_token_set)}
              {text('alert_telegram_chat_id', '-100123456789')}
              <div className="flex flex-wrap gap-2">
                <input className={inputCls} value={testTo.telegram} placeholder="-100123456789" aria-label={t('instance.testTelegramTo')}
                  onChange={(e) => setTestTo({ ...testTo, telegram: e.target.value })} />
                <Button type="button" disabled={testing !== '' || dirty || !testTo.telegram.trim()} onClick={() => void sendTest('telegram')}>
                  <Send className="size-4" />{t('instance.testButton')}
                </Button>
              </div>
              <p className="text-[13px] text-ink-3">{t('instance.testNote')}</p>
            </fieldset>
          </div>
        )}
        {draft && tab === 'security' && (
          <div className="mt-4 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
            {num('session_hours', 1, 72)}
            {num('login_max_attempts', 1, 20)}
            {num('login_lock_seconds', 1, 3600)}
            {num('login_lock_max_seconds', 1, 86400)}
            {num('login_ip_burst', 1, 10000)}
            {num('login_ip_per_minute', 1, 100000)}
          </div>
        )}
        {draft && tab === 'network' && (
          <div className="mt-4 grid gap-6 lg:grid-cols-2">
            <fieldset className="min-w-0 space-y-3">
              <legend className="mb-2 font-semibold">{t('instance.networkTitle')}</legend>
              {text('dashboard_url', 'https://mdm.example.com', true)}
              {text('dashboard_internal_url', 'http://10.0.0.5:8080', true)}
              {text('agent_host', 'mdm-agent.example.com:8443', true)}
              {text('agent_extra_hosts', 'cendoryx.lan, 10.0.0.5', true)}
              {text('trusted_proxies', '10.0.0.2, 192.168.10.0/24', true)}
              <div className="grid gap-3 sm:grid-cols-2">
                {num('enroll_per_token_per_minute', 1, 100000)}
                {num('enroll_global_per_minute', 10, 1000000)}
              </div>
            </fieldset>
            <ProxyGuide
              draft={draft}
              network={network}
              savedCA={loaded?.agent_apk_ca_pem ?? ''}
              onUpdateCA={(pem) => set('agent_apk_ca_pem', pem)}
            />
          </div>
        )}
        {tab === 'agent' && <AgentApkPanel base={base} />}
        {draft && loaded && tab === 'backup' && (
          <BackupPanel
            base={base}
            loaded={loaded}
            draft={draft}
            dirty={dirty}
            onUpdate={(p) => { setDraft((d) => d ? { ...d, ...p } : d); setMessage('') }}
          />
        )}
        {draft && loaded && tab === 'updates' && (
          <UpdatesPanel
            base={base}
            loaded={loaded}
            draft={draft}
            dirty={dirty}
            onUpdate={(p) => { setDraft((d) => d ? { ...d, ...p } : d); setMessage('') }}
          />
        )}
        {draft && tab === 'retention' && (
          <div className="mt-4 grid gap-4 sm:grid-cols-2">
            {num('custody_retention_days', 30, 36500)}
            <p className="self-end pb-2 text-[12px] text-ink-3">{t('instance.retentionNote')}</p>
          </div>
        )}
        <div className="mt-4 flex flex-wrap items-center gap-3 border-t border-line pt-3">
          <span className="text-[13px] text-ink-2" role="status" aria-live="polite">{message || (dirty ? t('instance.unsaved') : '')}</span>
          <div className="ml-auto flex gap-2">
            <Button type="button" disabled={!dirty || busy} onClick={() => loaded && apply(loaded)}>{t('instance.discard')}</Button>
            <Button type="button" variant="primary" disabled={!dirty || busy} onClick={() => void save()}>{t('instance.save')}</Button>
          </div>
        </div>
      </Card>
    </div>
  )
}
