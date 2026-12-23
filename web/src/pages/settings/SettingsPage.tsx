import { useState, type FormEvent } from 'react'
import { Link, useSearch } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { Bell, Building2, Check, Cloud, HardDrive, Plus, ShieldCheck, Trash2 } from 'lucide-react'
import { Badge, Button, Card, MechLabel, Segmented } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { FormRow, inputCls } from '../../components/Modal'
import { tenant } from '../../mock/data'
import { resolveApiBase } from '../../lib/api'
import { LicenseCard } from './LicenseCard'
import { LicenseReminderBanners } from '../../components/LicenseReminderBanners'
import { LiveSettingsCard } from './LiveSettingsCard'
import { InstanceSettingsCard } from './InstanceSettingsCard'
import { CentralTasksPanel } from './CentralTasksPanel'
import { SecurityCard } from './SecurityCard'
import { useSession } from '../../app/AuthSession'
import { SettingsTabs } from '../../app/AppTabs'

type Role = 'owner' | 'admin' | 'operatorManager' | 'helpdesk' | 'viewer'
type Deployment = 'cloud' | 'onPrem'
type Admin = { id: number; name: string; email: string; role: Role }
type Config = {
  company: string; shortName: string; contact: string
  admins: Admin[]
  smtpOn: boolean; smtpHost: string; smtpPort: string; smtpFrom: string; smtpTls: boolean
  telegramOn: boolean; telegramBot: string; telegramChat: string
  retention: Record<'audit' | 'custody' | 'device', number>
  deployment: Deployment; billing: 'active' | 'trial' | 'pastDue'
}

const ROLES: Role[] = ['owner', 'admin', 'operatorManager', 'helpdesk', 'viewer']
const CAPABILITIES = ['people', 'devices', 'policies', 'settings', 'reports'] as const
const ACCESS: Record<Role, readonly string[]> = {
  owner: ['people', 'devices', 'policies', 'settings', 'reports'],
  admin: ['people', 'devices', 'policies', 'reports'],
  operatorManager: ['people', 'reports'],
  helpdesk: ['devices', 'reports'],
  viewer: ['reports'],
}
const INITIAL: Config = {
  company: tenant.name, shortName: tenant.short, contact: 'admin@sinarlogam.example',
  admins: [
    { id: 1, name: 'Ayu Pratama', email: 'ayu@sinarlogam.example', role: 'owner' },
    { id: 2, name: 'Bima Santoso', email: 'bima@sinarlogam.example', role: 'admin' },
    { id: 3, name: 'Citra Dewi', email: 'citra@sinarlogam.example', role: 'operatorManager' },
    { id: 4, name: 'Dimas Putra', email: 'dimas@sinarlogam.example', role: 'helpdesk' },
    { id: 5, name: 'Eka Wibowo', email: 'eka@sinarlogam.example', role: 'viewer' },
  ],
  smtpOn: false, smtpHost: '', smtpPort: '587', smtpFrom: '', smtpTls: true,
  telegramOn: false, telegramBot: '', telegramChat: '',
  retention: { audit: 7, custody: 5, device: 6 },
  deployment: 'cloud', billing: 'active',
}
const fresh = (): Config => ({ ...INITIAL, admins: INITIAL.admins.map((admin) => ({ ...admin })), retention: { ...INITIAL.retention } })

export function SettingsPage() {
  const { t } = useTranslation()
  // In API mode the live LicenseCard above is the only license on the page; a second,
  // sample "Enterprise · N seats" block would contradict it.
  const { mode, admin } = useSession()
  const search = useSearch({ from: '/settings' })
  const tab = search.tab ?? 'license'
  const [config, setConfig] = useState<Config>(fresh)
  const [saved, setSaved] = useState<Config>(fresh)
  const [nextId, setNextId] = useState(6)
  const [message, setMessage] = useState('')
  const dirty = JSON.stringify(config) !== JSON.stringify(saved)
  const set = <K extends keyof Config>(key: K, value: Config[K]) => { setConfig((prev) => ({ ...prev, [key]: value })); setMessage('') }
  const updateAdmin = (id: number, patch: Partial<Admin>) => {
    set('admins', config.admins.map((admin) => admin.id === id ? { ...admin, ...patch } : admin))
  }
  const addAdmin = () => {
    set('admins', [...config.admins, { id: nextId, name: '', email: '', role: 'viewer' }])
    setNextId(nextId + 1)
  }
  const save = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const normalized = { ...config, company: config.company.trim(), shortName: config.shortName.trim(), contact: config.contact.trim(), admins: config.admins.map((admin) => ({ ...admin, name: admin.name.trim(), email: admin.email.trim() })) }
    const emails = normalized.admins.map((admin) => admin.email.toLowerCase())
    if (normalized.admins.some((admin) => !admin.name || !admin.email) || new Set(emails).size !== emails.length) {
      setMessage(t('settings.adminError')); return
    }
    setConfig(normalized); setSaved(normalized); setMessage(t('settings.saved'))
  }
  const reset = () => { setConfig({ ...saved, admins: saved.admins.map((admin) => ({ ...admin })), retention: { ...saved.retention } }); setMessage('') }
  const roleLabel = (role: Role) => t('settings.roles.' + role)

  if (mode === 'api') {
    return (
      <div className="pb-10">
        {search.returnTo === 'enrollment' && (
          <div className="px-4 pt-4 sm:px-6">
            <Link to="/enrollment" data-testid="return-to-enrollment" className="text-[13px] font-semibold text-info hover:underline">
              ← {t('enrollWizard.returnToWizard')}
            </Link>
          </div>
        )}
        <PageHeader title={t('settings.title')} subtitle={t('settings.subtitle')} />
        <div className="mb-4"><SettingsTabs settingsTab={tab} /></div>
        {tab === 'license' && <>
          <LicenseReminderBanners />
          <LicenseCard />
        </>}
        {tab === 'server' && <>
          <InstanceSettingsCard initialTab={search.panel} />
          <div className="mx-auto max-w-[1180px] px-4 pb-5 sm:px-6">
            {admin?.instance_admin === true && <CentralTasksPanel base={resolveApiBase() ?? ''} />}
          </div>
          <LiveSettingsCard />
        </>}
      </div>
    )
  }

  return <div className="pb-10">
    <PageHeader title={t('settings.title')} subtitle={t('settings.subtitle')} />
    <div className="mb-4"><SettingsTabs settingsTab={tab} /></div>
    {tab === 'license' && <>
      <LicenseCard />
      <div className="mx-auto max-w-[1180px] px-4 sm:px-6">
        <Card className="p-5 sm:p-6">
          <SectionTitle icon={<Cloud className="size-5" />} title={t('settings.licenseTitle')} detail={t('settings.licenseHint')} />
          <div className="mt-5 grid gap-5 lg:grid-cols-[1fr_1.2fr]">
            <div><MechLabel>{t('settings.deployment')}</MechLabel><div className="mt-2"><Segmented label={t('settings.deployment')} value={config.deployment} onChange={(value) => set('deployment', value)} options={[{ value: 'cloud', label: t('settings.cloud') }, { value: 'onPrem', label: t('settings.onPrem') }]} /></div><p className="mt-3 text-[13px] text-ink-3">{t(config.deployment === 'cloud' ? 'settings.cloudHint' : 'settings.onPremHint')}</p></div>
            <div className="space-y-3"><div className="flex flex-wrap items-center justify-between gap-2"><div><MechLabel>{t('settings.edition')}</MechLabel><div className="mt-1 font-semibold">{tenant.edition} · {tenant.seats.toLocaleString()} {t('settings.seats')}</div></div><Badge tone="info">{t('settings.sampleLicense')}</Badge></div>
              <FormRow label={t('settings.billingState')}><select className={inputCls} value={config.billing} onChange={(e) => set('billing', e.target.value as Config['billing'])}><option value="active">{t('settings.billing.active')}</option><option value="trial">{t('settings.billing.trial')}</option><option value="pastDue">{t('settings.billing.pastDue')}</option></select></FormRow><p className="text-[12px] text-ink-3">{t('settings.billingNote')}</p>
            </div>
          </div>
        </Card>
      </div>
    </>}
    {tab === 'server' && <>
    <InstanceSettingsCard />
    <LiveSettingsCard />
    <div className="mx-auto max-w-[1180px] px-4 pb-5 sm:px-6"><SecurityCard /></div>
    <form onSubmit={save} className="mx-auto max-w-[1180px] space-y-5 px-4 sm:px-6">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink">
        <span className="font-medium">{t('settings.localOnly')}</span>
        <span>{t('settings.localDetail')}</span>
      </div>

      <Card className="p-5 sm:p-6">
        <SectionTitle icon={<Building2 className="size-5" />} title={t('settings.companyTitle')} detail={t('settings.companyHint')} />
        <div className="mt-5 grid gap-4 sm:grid-cols-2">
          <FormRow label={t('settings.company')}><input className={inputCls} required maxLength={100} value={config.company} onChange={(e) => set('company', e.target.value)} /></FormRow>
          <FormRow label={t('settings.shortName')}><input className={inputCls} required maxLength={20} value={config.shortName} onChange={(e) => set('shortName', e.target.value)} /></FormRow>
          <FormRow label={t('settings.contact')}><input className={inputCls} required type="email" value={config.contact} onChange={(e) => set('contact', e.target.value)} /></FormRow>
          <div className="flex items-end"><p className="pb-2 text-[13px] text-ink-3">{t('settings.companyPreview', { name: config.shortName || '—' })}</p></div>
        </div>
      </Card>

      <Card className="overflow-hidden">
        <div className="p-5 sm:p-6"><SectionTitle icon={<ShieldCheck className="size-5" />} title={t('settings.accessTitle')} detail={t('settings.accessHint')} />
          <div className="mt-5 overflow-x-auto rounded-ctl border border-line">
            <table className="w-full min-w-[640px] border-collapse text-left text-[13px]">
              <thead><tr className="bg-sunken"><th scope="col" className="px-3 py-2 font-semibold">{t('settings.role')}</th>{CAPABILITIES.map((capability) => <th key={capability} scope="col" className="px-3 py-2 text-center font-semibold">{t('settings.capabilities.' + capability)}</th>)}</tr></thead>
              <tbody className="divide-y divide-line">{ROLES.map((role) => <tr key={role}><th scope="row" className="whitespace-nowrap px-3 py-2 font-medium">{roleLabel(role)}</th>{CAPABILITIES.map((capability) => <td key={capability} className="px-3 py-2 text-center">{ACCESS[role].includes(capability) ? <Check aria-label={t('settings.allowed')} className="mx-auto size-4 text-ok" /> : <span aria-label={t('settings.notAllowed')} className="text-ink-3">—</span>}</td>)}</tr>)}</tbody>
            </table>
          </div>
          <p className="mt-2 text-[12px] text-ink-3">{t('settings.rbacNote')}</p>
        </div>
        <div className="border-t border-line px-5 py-5 sm:px-6">
          <div className="mb-4 flex flex-wrap items-center justify-between gap-3"><div><h3 className="font-semibold">{t('settings.adminTitle')}</h3><p className="text-[13px] text-ink-3">{t('settings.adminHint')}</p></div><Button type="button" onClick={addAdmin}><Plus className="size-4" />{t('settings.addAdmin')}</Button></div>
          <div className="space-y-3">{config.admins.map((admin, index) => <div key={admin.id} className="grid gap-3 rounded-ctl border border-line bg-sunken/30 p-3 sm:grid-cols-[minmax(130px,1fr)_minmax(170px,1.2fr)_minmax(135px,.8fr)_auto] sm:items-end">
            <FormRow label={t('settings.adminName')}><input className={inputCls} required value={admin.name} onChange={(e) => updateAdmin(admin.id, { name: e.target.value })} aria-label={t('settings.adminName') + ' ' + (index + 1)} /></FormRow>
            <FormRow label={t('settings.adminEmail')}><input className={inputCls} type="email" required value={admin.email} onChange={(e) => updateAdmin(admin.id, { email: e.target.value })} aria-label={t('settings.adminEmail') + ' ' + (index + 1)} /></FormRow>
            <FormRow label={t('settings.role')}><select className={inputCls} value={admin.role} onChange={(e) => updateAdmin(admin.id, { role: e.target.value as Role })} aria-label={t('settings.role') + ' ' + (index + 1)}>{ROLES.map((role) => <option key={role} value={role}>{roleLabel(role)}</option>)}</select></FormRow>
            <Button type="button" size="md" variant="ghost" aria-label={t('settings.removeAdmin', { name: admin.name || String(index + 1) })} onClick={() => set('admins', config.admins.filter((item) => item.id !== admin.id))}><Trash2 className="size-4" /><span className="sm:hidden">{t('settings.remove')}</span></Button>
          </div>)}</div>
          {!config.admins.length && <p className="py-4 text-[13px] text-ink-3">{t('settings.noAdmins')}</p>}
        </div>
      </Card>

      <Card className="p-5 sm:p-6">
        <SectionTitle icon={<Bell className="size-5" />} title={t('settings.notificationsTitle')} detail={t('settings.notificationsHint')} />
        <div className="mt-5 grid gap-6 lg:grid-cols-2">
          <fieldset className="min-w-0 space-y-4"><legend className="w-full border-b border-line pb-2 font-semibold">{t('settings.smtpTitle')}</legend>
            <label className="flex items-center gap-2 text-[14px]"><input type="checkbox" checked={config.smtpOn} onChange={(e) => set('smtpOn', e.target.checked)} />{t('settings.smtpEnabled')}</label>
            <div className="grid gap-3 sm:grid-cols-2"><FormRow label={t('settings.smtpHost')}><input className={inputCls} value={config.smtpHost} onChange={(e) => set('smtpHost', e.target.value)} placeholder="smtp.example.com" required={config.smtpOn} /></FormRow><FormRow label={t('settings.smtpPort')}><input className={inputCls} type="number" min="1" max="65535" value={config.smtpPort} onChange={(e) => set('smtpPort', e.target.value)} required={config.smtpOn} /></FormRow></div>
            <FormRow label={t('settings.smtpFrom')}><input className={inputCls} type="email" value={config.smtpFrom} onChange={(e) => set('smtpFrom', e.target.value)} placeholder="alerts@example.com" required={config.smtpOn} /></FormRow>
            <label className="flex items-center gap-2 text-[13px]"><input type="checkbox" checked={config.smtpTls} onChange={(e) => set('smtpTls', e.target.checked)} />{t('settings.smtpTls')}</label>
          </fieldset>
          <fieldset className="min-w-0 space-y-4"><legend className="w-full border-b border-line pb-2 font-semibold">{t('settings.telegramTitle')}</legend>
            <label className="flex items-center gap-2 text-[14px]"><input type="checkbox" checked={config.telegramOn} onChange={(e) => set('telegramOn', e.target.checked)} />{t('settings.telegramEnabled')}</label>
            <FormRow label={t('settings.telegramBot')}><input className={inputCls} value={config.telegramBot} onChange={(e) => set('telegramBot', e.target.value)} placeholder="@example_alerts_bot" required={config.telegramOn} /></FormRow>
            <FormRow label={t('settings.telegramChat')}><input className={inputCls} value={config.telegramChat} onChange={(e) => set('telegramChat', e.target.value)} placeholder="-100123456789" required={config.telegramOn} /></FormRow>
            <p className="text-[12px] text-ink-3">{t('settings.telegramNote')}</p>
          </fieldset>
        </div>
      </Card>

      <Card className="p-5 sm:p-6">
        <SectionTitle icon={<HardDrive className="size-5" />} title={t('settings.retentionTitle')} detail={t('settings.retentionHint')} />
        <div className="mt-5 divide-y divide-line">{(['audit', 'custody', 'device'] as const).map((category) => <div key={category} className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0 last:pb-0"><div><div className="font-medium">{t('settings.retention.' + category)}</div><p className="text-[12px] text-ink-3">{t('settings.retention.' + category + 'Hint')}</p></div><label className="flex items-center gap-2 text-[13px]"><span className="sr-only">{t('settings.retention.' + category)}</span><select className={inputCls + ' !w-24'} value={config.retention[category]} onChange={(e) => set('retention', { ...config.retention, [category]: Number(e.target.value) })}>{[5, 6, 7].map((year) => <option key={year} value={year}>{t('settings.years', { count: year })}</option>)}</select></label></div>)}</div>
        <p className="mt-5 rounded-ctl bg-sunken px-4 py-3 text-[13px] text-ink-2">{t('settings.privacyNote')}</p>
      </Card>

      <Card className="p-5 sm:p-6">
        <SectionTitle icon={<Cloud className="size-5" />} title={t('settings.licenseTitle')} detail={t('settings.licenseHint')} />
        <div className="mt-5 grid gap-5 lg:grid-cols-[1fr_1.2fr]">
          <div><MechLabel>{t('settings.deployment')}</MechLabel><div className="mt-2"><Segmented label={t('settings.deployment')} value={config.deployment} onChange={(value) => set('deployment', value)} options={[{ value: 'cloud', label: t('settings.cloud') }, { value: 'onPrem', label: t('settings.onPrem') }]} /></div><p className="mt-3 text-[13px] text-ink-3">{t(config.deployment === 'cloud' ? 'settings.cloudHint' : 'settings.onPremHint')}</p></div>
          <div className="space-y-3"><div className="flex flex-wrap items-center justify-between gap-2"><div><MechLabel>{t('settings.edition')}</MechLabel><div className="mt-1 font-semibold">{tenant.edition} · {tenant.seats.toLocaleString()} {t('settings.seats')}</div></div><Badge tone="info">{t('settings.sampleLicense')}</Badge></div>
            <FormRow label={t('settings.billingState')}><select className={inputCls} value={config.billing} onChange={(e) => set('billing', e.target.value as Config['billing'])}><option value="active">{t('settings.billing.active')}</option><option value="trial">{t('settings.billing.trial')}</option><option value="pastDue">{t('settings.billing.pastDue')}</option></select></FormRow><p className="text-[12px] text-ink-3">{t('settings.billingNote')}</p>
          </div>
        </div>
      </Card>
      <div className="sticky bottom-0 z-10 flex flex-wrap items-center justify-between gap-3 rounded-card border border-line bg-surface p-3 shadow-[0_8px_28px_rgba(0,0,0,.12)] sm:px-5">
        <span className="text-[13px] text-ink-2" role="status" aria-live="polite">{message || (dirty ? t('settings.unsaved') : t('settings.current'))}</span>
        <div className="flex gap-2"><Button type="button" onClick={reset} disabled={!dirty}>{t('settings.discard')}</Button><Button type="submit" variant="primary" disabled={!dirty}>{t('settings.save')}</Button></div>
      </div>
    </form>
    </>}
  </div>
}

function SectionTitle({ icon, title, detail }: { icon: React.ReactNode; title: string; detail: string }) {
  return <div className="flex items-start gap-3"><span className="mt-0.5 text-ink-2" aria-hidden>{icon}</span><div><h2 className="text-[17px] font-semibold">{title}</h2><p className="mt-1 text-[13px] text-ink-3">{detail}</p></div></div>
}
