import { useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { Copy, Globe, Plus, Search, ShieldOff, Trash2, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, Led, MechLabel, Segmented, cx } from '../../components/ui'
import { FilterSelect, PageHeader } from '../../components/ui2'
import { FormRow, Modal, inputCls } from '../../components/Modal'
import { groups } from '../../mock/data'
import {
  blockedToday, bypass as initialBypass, categories as initialCategories, coveredDevices, domainRules as initialRules,
  mockAdmins, scopeGroupName, topBlocked, type CategoryKey, type DomainRule, type RuleMode,
} from '../../mock/webFilter'
import { fmtAgo, fmtNum } from '../../lib/format'
import { useToast } from '../../app/toast'
import { useSession } from '../../app/AuthSession'
import { GroupsTabs } from '../../app/AppTabs'
import { LiveWebFilterPanel } from './LiveWebFilterPanel'

const HOSTNAME = /^(?=.{1,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/i

export function WebFilterPage() {
  const { mode } = useSession()
  if (mode === 'api') return <LiveWebFilterPage />
  return <SampleWebFilterPage />
}

function LiveWebFilterPage() {
  const { t } = useTranslation()
  return (
    <div className="pb-8">
      <PageHeader
        title={t('webFilter.title')}
        subtitle={t('webFilter.live.subtitle')}
        actions={<Link to="/groups"><Button variant="primary">{t('groupHub.legacyOpenGroup')} →</Button></Link>}
      />
      <GroupsTabs />
      <LiveWebFilterPanel />
    </div>
  )
}

function SampleWebFilterPage() {
  const { t } = useTranslation()
  const toast = useToast()
  const [rules, setRules] = useState<DomainRule[]>(initialRules)
  const [cats, setCats] = useState(initialCategories)
  const [guard, setGuard] = useState(initialBypass)
  const [mode, setMode] = useState<RuleMode>('allow')
  const [query, setQuery] = useState('')
  const [scope, setScope] = useState<'all' | 'tenant' | 'group'>('all')
  const [sortHits, setSortHits] = useState(true)
  const [adding, setAdding] = useState(false)

  const visible = useMemo(() => {
    const q = query.trim().toLowerCase()
    const list = rules.filter((r) => r.mode === mode
      && (scope === 'all' || r.scope.type === scope)
      && (!q || r.domain.includes(q)))
    return [...list].sort((a, b) => (sortHits ? b.hits24h - a.hits24h : a.domain.localeCompare(b.domain)))
  }, [rules, mode, scope, query, sortHits])

  const totals = useMemo(() => ({
    allow: rules.filter((r) => r.mode === 'allow').length,
    block: rules.filter((r) => r.mode === 'block').length,
    blockedCats: cats.filter((c) => c.blocked).length,
    requests: blockedToday() + 0,
  }), [rules, cats])

  const remove = (rule: DomainRule) => {
    setRules((prev) => prev.filter((r) => r.id !== rule.id))
    toast({ tone: 'info', title: t('webFilter.deleted', { domain: rule.domain }), body: t('webFilter.mockAction') })
  }
  const add = (rule: DomainRule) => {
    setRules((prev) => [rule, ...prev])
    setAdding(false)
    setMode(rule.mode)
    toast({ tone: 'info', title: t('webFilter.form.added', { domain: rule.domain }), body: t('webFilter.mockAction') })
  }
  const toggleCat = (key: CategoryKey) => {
    setCats((prev) => prev.map((c) => (c.key === key ? { ...c, blocked: !c.blocked } : c)))
    toast({ tone: 'info', title: t('webFilter.mockAction') })
  }

  return (
    <div className="pb-8">
      <PageHeader
        title={t('webFilter.title')}
        subtitle={t('webFilter.subtitle')}
        actions={<Button variant="primary" onClick={() => setAdding(true)}><Plus className="size-4" />{t('webFilter.add')}</Button>}
      />
      <div className="mb-4"><GroupsTabs /></div>

      <div className="space-y-4 px-6">
        <LiveWebFilterPanel />
        <div className="flex items-start gap-2.5 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink">
          <ShieldOff className="mt-0.5 size-4 shrink-0" aria-hidden />
          <span>{t('webFilter.mockBanner')}</span>
        </div>

        <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          <Kpi label={t('webFilter.kpi.allowed')} value={totals.allow} tone="ok" />
          <Kpi label={t('webFilter.kpi.blocked')} value={totals.block} tone="danger" />
          <Kpi label={t('webFilter.kpi.categories')} value={totals.blockedCats} tone="warning" />
          <Kpi label={t('webFilter.kpi.requests')} value={totals.requests} tone="neutral" hint={t('webFilter.kpi.covered', { n: fmtNum(coveredDevices) })} />
        </div>

        <div className="grid gap-4 xl:grid-cols-[minmax(0,1.65fr)_minmax(320px,1fr)]">
          <Card className="flex min-w-0 flex-col overflow-hidden">
            <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
              <h2 className="text-[15px] font-semibold">{t('webFilter.rules')}</h2>
              <div className="ml-auto"><Segmented label={t('webFilter.rules')} value={mode} onChange={setMode}
                options={[{ value: 'allow', label: t('webFilter.allowedTab') + ' · ' + totals.allow }, { value: 'block', label: t('webFilter.blockedTab') + ' · ' + totals.block }]} /></div>
            </div>
            <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-2.5">
              <label className="flex h-9 w-[260px] items-center gap-2 rounded-ctl border border-line-strong bg-surface px-3 focus-within:border-ink">
                <Search className="size-4 text-ink-3" aria-hidden />
                <span className="sr-only">{t('webFilter.search')}</span>
                <input value={query} onChange={(e) => setQuery(e.target.value)} placeholder={t('webFilter.search')} className="w-full bg-transparent text-[14px] outline-none placeholder:text-ink-3" />
                {query && <button onClick={() => setQuery('')} aria-label={t('webFilter.clear')}><X className="size-3.5 text-ink-3" /></button>}
              </label>
              <FilterSelect label={t('webFilter.col.scope')} value={scope} onChange={setScope} allLabel={t('common.all')}
                options={[{ value: 'tenant', label: t('webFilter.scopeTenant') }, { value: 'group', label: t('webFilter.form.group') }]} />
              <button onClick={() => setSortHits((v) => !v)} className="h-9 rounded-ctl border border-line px-3 text-[13px] font-medium text-ink-2 hover:text-ink">
                {t('webFilter.col.hits')}{sortHits ? ' ↓' : ' ↑'}
              </button>
              <span className="ml-auto font-mono text-[12px] text-ink-3">{fmtNum(visible.length)}</span>
            </div>

            {visible.length === 0 ? (
              <div className="px-5 py-14 text-center text-[14px] text-ink-3">
                {t('webFilter.empty')}
                {(query || scope !== 'all') && <div className="mt-3"><Button size="sm" onClick={() => { setQuery(''); setScope('all') }}>{t('webFilter.clear')}</Button></div>}
              </div>
            ) : (
              <div className="min-w-0 overflow-x-auto">
                <table className="w-full min-w-[600px] text-left text-[14px]">
                  <thead className="bg-sunken">
                    <tr className="h-9">
                      <th className="px-5 font-normal whitespace-nowrap"><MechLabel>{t('webFilter.col.domain')}</MechLabel></th>
                      <th className="px-3 font-normal whitespace-nowrap"><MechLabel>{t('webFilter.col.scope')}</MechLabel></th>
                      <th className="px-3 text-right font-normal"><MechLabel>{t('webFilter.col.hits')}</MechLabel></th>
                      <th className="px-3 font-normal whitespace-nowrap"><MechLabel>{t('webFilter.col.last')}</MechLabel></th>
                      <th className="px-3" />
                    </tr>
                  </thead>
                  <tbody>
                    {visible.map((r) => {
                      const g = scopeGroupName(r.scope)
                      return (
                        <tr key={r.id} className="group border-t border-line hover:bg-sunken/50">
                          <td className="px-5 py-1.5">
                            <div className="flex items-center gap-2.5 whitespace-nowrap">
                              <Led tone={r.mode === 'allow' ? 'online' : 'danger'} size={7} label={r.mode} />
                              <span className="font-mono text-[13px]">{r.domain}</span>
                            </div>
                            <div className="mt-0.5 pl-[17px] truncate text-[11px] text-ink-3">{r.addedBy}</div>
                          </td>
                          <td className="px-3 text-[13px] whitespace-nowrap text-ink-2">
                            {g ? <span>{g.name} <span className="text-ink-3">· {g.site.split(' ')[0]}</span></span> : <Badge>{t('webFilter.scopeTenant')}</Badge>}
                          </td>
                          <td className="px-3 text-right font-mono text-[12px] tnum text-ink-2">{fmtNum(r.hits24h)}</td>
                          <td className="px-3 font-mono text-[12px] whitespace-nowrap text-ink-3">{r.lastHit ? fmtAgo(r.lastHit) : t('webFilter.never')}</td>
                          <td className="px-3">
                            <span className="flex justify-end gap-1 opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100">
                              <button onClick={() => { navigator.clipboard?.writeText(r.domain); toast({ tone: 'ok', title: t('webFilter.copied') }) }} aria-label={t('webFilter.copy')} className="flex size-8 items-center justify-center rounded-ctl text-ink-3 hover:bg-sunken hover:text-ink"><Copy className="size-3.5" /></button>
                              <button onClick={() => remove(r)} aria-label={t('webFilter.deleteRule')} className="flex size-8 items-center justify-center rounded-ctl text-ink-3 hover:bg-danger-soft hover:text-danger"><Trash2 className="size-3.5" /></button>
                            </span>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </Card>

          <div className="space-y-4">
            <Card className="p-5">
              <h2 className="text-[15px] font-semibold">{t('webFilter.categories')}</h2>
              <p className="mt-1 text-[12px] text-ink-3">{t('webFilter.categoriesHint')}</p>
              <ul className="mt-3 divide-y divide-line">
                {cats.map((c) => (
                  <li key={c.key} className="flex items-center gap-3 py-2.5">
                    <Led tone={c.blocked ? 'danger' : 'offline'} size={7} />
                    <div className="min-w-0 flex-1">
                      <div className="flex items-baseline gap-2">
                        <span className="truncate text-[14px] font-medium">{t('webFilter.cat.' + c.key)}</span>
                        <span className="ml-auto shrink-0 font-mono text-[11px] whitespace-nowrap text-ink-3 tnum">{fmtNum(c.hits24h)}</span>
                      </div>
                      <div className="mt-0.5 truncate text-[11px] text-ink-3">{c.blocked ? t('webFilter.blockedOn') : t('webFilter.blockedOff')} · {t('webFilter.catDevices', { n: fmtNum(c.devices) })}</div>
                    </div>
                    <Switch checked={c.blocked} onChange={() => toggleCat(c.key)} label={t('webFilter.cat.' + c.key)} hideLabel />
                  </li>
                ))}
              </ul>
            </Card>

            <Card className="p-5">
              <h2 className="text-[15px] font-semibold">{t('webFilter.bypass')}</h2>
              <p className="mt-1 text-[12px] text-ink-3">{t('webFilter.bypassHint')}</p>
              <div className="mt-3 space-y-2.5">
                <Switch checked={guard.privateDns} onChange={(v) => setGuard({ ...guard, privateDns: v })} label={t('webFilter.privateDns')} wide />
                <Switch checked={guard.doh} onChange={(v) => setGuard({ ...guard, doh: v })} label={t('webFilter.doh')} wide />
                <Switch checked={guard.lockdown} onChange={(v) => setGuard({ ...guard, lockdown: v })} label={t('webFilter.lockdown')} wide />
              </div>
              <div className="mt-4 flex items-center gap-2 border-t border-line pt-3 text-[12px] text-ink-3">
                <Globe className="size-3.5" aria-hidden />
                <span>{t('webFilter.linkedPolicy', { name: guard.policyName, v: guard.policyVersion })}</span>
                <Link to="/policies" className="ml-auto font-medium text-ink-2 hover:text-ink">{t('webFilter.openPolicy')} →</Link>
              </div>
            </Card>

            <Card className="p-5">
              <div className="flex items-baseline gap-2"><h2 className="text-[15px] font-semibold">{t('webFilter.top')}</h2><span className="ml-auto text-[12px] text-ink-3">{t('webFilter.topHint')}</span></div>
              <ul className="mt-3 space-y-2.5">
                {topBlocked.map((r) => {
                  const max = topBlocked[0].hits24h
                  return (
                    <li key={r.id}>
                      <div className="flex items-baseline gap-2 text-[13px]"><span className="truncate font-mono text-[12px]">{r.domain}</span><span className="ml-auto font-mono text-[11px] text-ink-3 tnum">{fmtNum(r.hits24h)}</span></div>
                      <div className="mt-1 h-1.5 overflow-hidden rounded-full bg-sunken"><div className="h-full bg-danger/70" style={{ width: Math.max(4, (r.hits24h / max) * 100) + '%' }} /></div>
                    </li>
                  )
                })}
              </ul>
            </Card>
          </div>
        </div>
      </div>

      <AddRule open={adding} onClose={() => setAdding(false)} onAdd={add} existing={rules} />
    </div>
  )
}

function Kpi({ label, value, tone, hint }: { label: string; value: number; tone: 'ok' | 'danger' | 'warning' | 'neutral'; hint?: string }) {
  const led = tone === 'ok' ? 'online' : tone === 'danger' ? 'danger' : tone === 'warning' ? 'warning' : 'info'
  return (
    <Card className="p-4">
      <div className="flex items-center gap-2"><Led tone={led} size={7} /><MechLabel>{label}</MechLabel></div>
      <div className="mt-1.5 font-display text-[30px] leading-none font-semibold text-ink tnum">{fmtNum(value)}</div>
      {hint && <div className="mt-1 text-[11px] text-ink-3">{hint}</div>}
    </Card>
  )
}

function Switch({ checked, onChange, label, wide, hideLabel }: { checked: boolean; onChange: (v: boolean) => void; label: string; wide?: boolean; hideLabel?: boolean }) {
  return (
    <button role="switch" aria-checked={checked} aria-label={label} onClick={() => onChange(!checked)} className={cx('flex items-center gap-2.5 text-[13px]', wide ? 'w-full text-left' : 'shrink-0')}>
      <span className={cx('relative h-[20px] w-9 shrink-0 rounded-full border transition-colors duration-[160ms]', checked ? 'border-graphite bg-graphite' : 'border-line-strong bg-sunken')}>
        <span className={cx('absolute top-[2px] size-3.5 rounded-full transition-[left] duration-[160ms]', checked ? 'left-[18px] bg-safety' : 'left-[2px] border border-line-strong bg-surface')} />
      </span>
      <span className={cx(wide && 'min-w-0 flex-1', hideLabel && 'sr-only')}>{label}</span>
    </button>
  )
}

function AddRule({ open, onClose, onAdd, existing }: { open: boolean; onClose: () => void; onAdd: (r: DomainRule) => void; existing: DomainRule[] }) {
  const { t } = useTranslation()
  const [domain, setDomain] = useState('')
  const [mode, setMode] = useState<RuleMode>('block')
  const [scopeType, setScopeType] = useState<'tenant' | 'group'>('tenant')
  const [groupId, setGroupId] = useState(groups[0].id)
  const [error, setError] = useState('')
  const clean = domain.trim().toLowerCase().replace(/^https?:\/\//, '').replace(/\/.*$/, '')
  const dup = existing.some((r) => r.domain === clean && (scopeType === 'tenant' ? r.scope.type === 'tenant' : r.scope.type === 'group' && r.scope.groupId === groupId))
  const submit = () => {
    if (!HOSTNAME.test(clean)) { setError(t('webFilter.form.invalid')); return }
    if (dup) { setError(t('webFilter.form.duplicate')); return }
    onAdd({ id: 'new-' + clean + '-' + Date.now(), domain: clean, mode, scope: scopeType === 'tenant' ? { type: 'tenant' } : { type: 'group', groupId }, hits24h: 0, lastHit: null, addedBy: mockAdmins[0], addedAt: Date.now() })
    setDomain(''); setError('')
  }
  return (
    <Modal open={open} onClose={onClose} title={t('webFilter.form.title')}
      footer={<><Button variant="ghost" onClick={onClose}>{t('common.cancel')}</Button><Button variant="primary" onClick={submit}><Plus className="size-4" />{t('webFilter.add')}</Button></>}>
      <div className="space-y-4">
        <FormRow label={t('webFilter.form.domain')} hint={t('webFilter.form.domainHint')}>
          <input value={domain} onChange={(e) => { setDomain(e.target.value); setError('') }} placeholder="example.com" spellCheck={false} className={cx(inputCls, 'font-mono')} autoFocus />
        </FormRow>
        <FormRow label={t('webFilter.form.mode')}>
          <Segmented label={t('webFilter.form.mode')} value={mode} onChange={setMode} options={[{ value: 'allow', label: t('webFilter.form.allow') }, { value: 'block', label: t('webFilter.form.block') }]} />
        </FormRow>
        <FormRow label={t('webFilter.form.scope')}>
          <div className="flex flex-wrap items-center gap-2">
            <Segmented label={t('webFilter.form.scope')} value={scopeType} onChange={setScopeType} options={[{ value: 'tenant', label: t('webFilter.form.tenant') }, { value: 'group', label: t('webFilter.form.group') }]} />
            {scopeType === 'group' && (
              <select aria-label={t('webFilter.form.groupPick')} value={groupId} onChange={(e) => setGroupId(e.target.value)} className={cx(inputCls, 'w-auto min-w-[190px]')}>
                {groups.map((g) => <option key={g.id} value={g.id}>{g.name}</option>)}
              </select>
            )}
          </div>
        </FormRow>
        {error && <p role="alert" className="text-[13px] text-danger">{error}</p>}
      </div>
    </Modal>
  )
}
