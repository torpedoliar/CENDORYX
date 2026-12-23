import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import { AppWindow, Check, Globe, Info, LayoutGrid, MapPin, RefreshCcw, Rocket, ShieldCheck, Undo2 } from 'lucide-react'
import type { TFunction } from 'i18next'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, Led, MechLabel, Segmented, cx } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { devices, groups, policies, siteById } from '../../mock/data'
import { fmtNum } from '../../lib/format'
import { dur, snap } from '../../lib/motion'
import { useToast } from '../../app/toast'
import { kioskProfiles } from '../kiosk/kioskModel'
import { ApiError, fetchPolicies, fetchPolicyDetail, publishPolicy, resolveApiBase, savePolicyDraft, type ApiPolicy, type ApiPolicyDetail } from '../../lib/api'
import { POLICY_WRITE_ROLES } from '../../lib/roles'
import { useSession } from '../../app/AuthSession'
import { CATS, diffCount, draftByPolicy, minApi, type PolicyDraft } from './policyModel'
import { FLAG_FIELD, RuleEditor, unknownRuleKeys } from './RuleEditor'
import { ManagedConfigEditor } from './ManagedConfigEditor'
import type { ManagedConfigRule } from '../../lib/api'
import { useSearch, Link } from '@tanstack/react-router'
import { fetchDevice, fetchDeviceApps, fetchGroupPolicies, fetchDevices, fetchGroups, type ApiDevice } from '../../lib/api'
import { appRuleDiff, applyInventoryAppAction, parseInventoryIntent, publishedRules } from './inventoryAppChange'
import { formatPreflightBlocked, formatRuleApplyReason, formatUserError } from '../../lib/errors'
import { useConfirmDialog } from '../../components/ConfirmDialog'

export function PoliciesPage() {
  const { t } = useTranslation()
  const { mode } = useSession()
  return (
    <div className="pb-8">
      <PageHeader title={t('pol.title')} subtitle={t('pol.subtitle')} />
      {mode === 'demo' ? <DemoPoliciesEditor /> : <LivePoliciesPanel />}
    </div>
  )
}

function DemoPoliciesEditor() {
  const { t } = useTranslation()
  const toast = useToast()
  const [versions, setVersions] = useState<Record<string, number>>(() => Object.fromEntries(policies.map((p) => [p.id, p.version])))
  const [saved, setSaved] = useState<Record<string, PolicyDraft>>(draftByPolicy)
  const [activeId, setActiveId] = useState(policies[0].id)
  const [draft, setDraft] = useState<PolicyDraft>(draftByPolicy[policies[0].id])
  const p = policies.find((x) => x.id === activeId)!
  const changes = diffCount(draft, saved[activeId])
  const scope = useMemo(() => devices.filter((d) => d.policyId === activeId), [activeId])
  const set = <K extends keyof PolicyDraft>(k: K, v: PolicyDraft[K]) => setDraft((d) => ({ ...d, [k]: v }))
  const open = (id: string) => { setActiveId(id); setDraft(saved[id]) }
  const legacy = (k: keyof PolicyDraft) => { const m = minApi[k]; return m ? scope.filter((d) => d.api < m.api).length : 0 }

  const publish = () => {
    const v = versions[activeId] + 1
    setVersions((s) => ({ ...s, [activeId]: v }))
    setSaved((s) => ({ ...s, [activeId]: draft }))
    toast({ tone: 'ok', title: t('pol.publishedToast', { name: p.name, v, n: fmtNum(scope.length) }), body: t('pol.publishedBody', { off: scope.filter((d) => d.status === 'offline').length }) })
  }

  return (
    <>
      <p role="note" className="mx-6 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-2.5 text-[13px] text-safety-ink">{t('pol.demoBanner')}</p>
      <div className="grid gap-4 px-6 xl:grid-cols-[300px_minmax(0,1fr)_340px]">
        {/* list */}
        <div className="space-y-2">
          {policies.map((x) => {
            const ds = devices.filter((d) => d.policyId === x.id)
            const pend = ds.filter((d) => d.policyApplied < x.version).length
            const comp = Math.round(((ds.length - ds.filter((d) => d.status === 'danger').length) / ds.length) * 1000) / 10
            const on = x.id === activeId
            return (
              <button key={x.id} onClick={() => open(x.id)} aria-pressed={on}
                className={cx('relative w-full rounded-card border bg-surface p-4 text-left transition-colors', on ? 'border-graphite ring-1 ring-graphite' : 'border-line hover:border-line-strong')}>
                {on && <span className="absolute inset-y-3 left-0 w-[3px] rounded-r bg-safety" />}
                <div className="flex items-center gap-2"><span className="text-[14px] font-semibold">{x.name}</span><span className="ml-auto font-mono text-[11px] text-ink-3">v{versions[x.id]}</span></div>
                <div className="mt-1 text-[12px] text-ink-3">{groups.filter((g) => g.policyId === x.id).map((g) => g.name).join(', ')}</div>
                <div className="mt-2 flex items-center gap-3 text-[12px]">
                  <span className="font-mono text-ink-2">{t('common.devices', { n: fmtNum(ds.length) })}</span>
                  <span className="flex items-center gap-1 text-ink-3"><Led tone="online" size={6} />{t('pol.compliance', { p: comp })}</span>
                  {pend > 0 && <span className="flex items-center gap-1 text-safety-ink"><RefreshCcw className="size-3" />{pend}</span>}
                </div>
              </button>
            )
          })}
        </div>

        {/* editor */}
        <div className="space-y-4">
          <Card className="flex flex-wrap items-center gap-3 px-5 py-3">
            <div>
              <div className="text-[18px] font-semibold">{p.name}</div>
              <div className="mt-0.5 flex flex-wrap gap-1.5">{groups.filter((g) => g.policyId === p.id).map((g) => <Badge key={g.id}>{g.name} · {siteById[g.siteId].name.split(' ')[0]}</Badge>)}</div>
            </div>
            <div className="ml-auto flex items-center gap-2">
              <AnimatePresence mode="wait" initial={false}>
                {changes ? (
                  <motion.span key="c" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="flex items-center gap-2 text-[13px] font-medium text-safety-ink"><span className="size-2 rounded-full bg-safety" style={{ animation: 'led-busy 1.2s linear infinite' }} />{t('pol.changes', { n: changes })}</motion.span>
                ) : (
                  <motion.span key="p" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="flex items-center gap-1.5 font-mono text-[12px] text-ink-3"><Check className="size-3.5 text-ok" />{t('pol.published', { v: versions[activeId] })}</motion.span>
                )}
              </AnimatePresence>
              <Button disabled={!changes} onClick={() => setDraft(saved[activeId])}><Undo2 className="size-4" />{t('pol.discard')}</Button>
              <Button variant="primary" disabled={!changes} onClick={publish}><Rocket className="size-4" />{t('pol.publish', { v: versions[activeId] + 1, n: fmtNum(scope.length) })}</Button>
            </div>
          </Card>

          <Section icon={<ShieldCheck className="size-4" />} title={t('pol.sec.security')}>
            <Row label={t('pol.lock')}>
              <Segmented label={t('pol.lock')} value={draft.lock} onChange={(v) => set('lock', v)} options={(['none', 'pin', 'password'] as const).map((v) => ({ value: v, label: t('pol.lockOpt.' + v) }))} />
            </Row>
            {draft.lock !== 'none' && (
              <Row label={t('pol.minLen')}>
                <Segmented label={t('pol.minLen')} value={String(draft.minLen)} onChange={(v) => set('minLen', Number(v))} options={['4', '6', '8'].map((v) => ({ value: v, label: v }))} />
              </Row>
            )}
            {(['camera', 'screenshot', 'usb', 'bluetooth', 'dev', 'reset', 'statusBar', 'safeBoot'] as const).map((k) => (
              <Row key={k} label={t('pol.' + k)} changed={draft[k] !== saved[activeId][k]}>
                <AllowBlock value={draft[k]} onChange={(v) => set(k, v)} />
              </Row>
            ))}
          </Section>

          <Section icon={<AppWindow className="size-4" />} title={t('pol.sec.apps')}>
            <Row label={t('pol.appsMode')} changed={draft.apps !== saved[activeId].apps}>
              <Segmented label={t('pol.appsMode')} value={draft.apps} onChange={(v) => set('apps', v)} options={(['allowlist', 'blocklist'] as const).map((v) => ({ value: v, label: t('pol.appsOpt.' + v) }))} />
            </Row>
            <p className="text-[12px] text-ink-3">{t('pol.appsHint')} <a href="#/apps" className="font-medium text-ink-2 hover:text-ink">{t('pol.openApps')} →</a></p>
          </Section>

          <Section icon={<Globe className="size-4" />} title={t('pol.sec.web')}>
            <Row label={t('pol.webMode')} changed={draft.web !== saved[activeId].web}>
              <Segmented label={t('pol.webMode')} value={draft.web} onChange={(v) => set('web', v)} options={(['off', 'allowlist', 'categories'] as const).map((v) => ({ value: v, label: t('pol.webOpt.' + v) }))} />
            </Row>
            {draft.web === 'allowlist' && <p className="text-[13px] text-ink-2">{t('pol.domains', { n: draft.domains || 4 })} · <a href="#/web-filter" className="font-medium hover:text-ink">{t('nav.webFilter')} →</a></p>}
            {draft.web === 'categories' && (
              <Row label={t('pol.categories')}>
                <div className="flex flex-wrap justify-end gap-1.5">
                  {CATS.map((c) => {
                    const on = draft.cats.includes(c)
                    return <button key={c} aria-pressed={on} onClick={() => set('cats', on ? draft.cats.filter((x) => x !== c) : [...draft.cats, c])} className={cx('h-7 rounded-[4px] border px-2.5 text-[12px] font-medium', on ? 'border-danger/40 bg-danger-soft text-danger' : 'border-line text-ink-3 hover:text-ink')}>{t('pol.cats.' + c)}</button>
                  })}
                </div>
              </Row>
            )}
            {draft.web !== 'off' && <Row label={t('pol.privateDns')} note={legacy('privateDns') ? t('common.ignoredBy', { n: legacy('privateDns') }) : undefined}><AllowBlock value={!draft.privateDns} onChange={(v) => set('privateDns', !v)} /></Row>}
          </Section>

          <Section icon={<LayoutGrid className="size-4" />} title={t('pol.sec.kiosk')}>
            <Row label={t('pol.kioskProfile')} changed={draft.kiosk !== saved[activeId].kiosk}>
              <select value={draft.kiosk ?? ''} onChange={(e) => set('kiosk', e.target.value || null)} className="h-9 rounded-ctl border border-line-strong bg-surface px-3 text-[14px]">
                <option value="">{t('pol.kioskNone')}</option>
                {kioskProfiles.map((k) => <option key={k.id} value={k.id}>{k.name}</option>)}
              </select>
            </Row>
            {draft.kiosk && <Row label={t('pol.kioskInfo')} note={legacy('kioskInfo') ? t('common.ignoredBy', { n: legacy('kioskInfo') }) : undefined}><OnOff value={draft.kioskInfo} onChange={(v) => set('kioskInfo', v)} /></Row>}
          </Section>

          <Section icon={<MapPin className="size-4" />} title={t('pol.sec.location')}>
            <Row label={t('pol.locInterval')} changed={draft.location !== saved[activeId].location}>
              <Segmented label={t('pol.locInterval')} value={String(draft.location)} onChange={(v) => set('location', Number(v))} options={['0', '5', '15', '30'].map((v) => ({ value: v, label: v === '0' ? t('pol.locOff') : v + 'm' }))} />
            </Row>
            {draft.location > 0 && <p className="flex items-start gap-1.5 text-[12px] text-ink-3"><Info className="mt-[1px] size-3.5 shrink-0" />{t('pol.locConsent')}</p>}
          </Section>

          <Section icon={<RefreshCcw className="size-4" />} title={t('pol.sec.updates')}>
            <Row label={t('pol.updMode')} changed={draft.updates !== saved[activeId].updates}>
              <Segmented label={t('pol.updMode')} value={draft.updates} onChange={(v) => set('updates', v)} options={(['auto', 'window', 'postpone'] as const).map((v) => ({ value: v, label: t('pol.updOpt.' + v) }))} />
            </Row>
            {draft.updates === 'window' && (
              <Row label={t('pol.window')}>
                <span className="flex items-center gap-2 font-mono text-[13px]">
                  <input type="time" value={draft.window[0]} onChange={(e) => set('window', [e.target.value, draft.window[1]])} className="h-9 rounded-ctl border border-line-strong bg-surface px-2" />–
                  <input type="time" value={draft.window[1]} onChange={(e) => set('window', [draft.window[0], e.target.value])} className="h-9 rounded-ctl border border-line-strong bg-surface px-2" />
                </span>
              </Row>
            )}
          </Section>
        </div>

        {/* plain-language summary */}
        <div className="xl:sticky xl:top-4 xl:self-start">
          <Summary lines={demoSummaryLines(draft, t)} scope={{ n: scope.length, pending: scope.filter((x) => x.policyApplied < versions[activeId]).length }} />
        </div>
      </div>
    </>
  )
}

function demoSummaryLines(d: PolicyDraft, t: TFunction) {
  const k = kioskProfiles.find((x) => x.id === d.kiosk)
  return [
    k ? t('pol.sum.kiosk', { name: k.name }) : t('pol.sum.noKiosk'),
    d.apps === 'allowlist' ? t('pol.sum.appsAllow') : t('pol.sum.appsBlock'),
    d.lock === 'pin' ? t('pol.sum.pin', { n: d.minLen }) : d.lock === 'password' ? t('pol.sum.pw', { n: d.minLen }) : t('pol.sum.noLock'),
    ...(!d.camera ? [t('pol.sum.cameraOff')] : []),
    ...(!d.usb ? [t('pol.sum.usbOff')] : []),
    ...(!d.dev ? [t('pol.sum.devOff')] : []),
    ...(d.web === 'allowlist' ? [t('pol.sum.webAllow', { n: d.domains || 4 })] : d.web === 'categories' && d.cats.length ? [t('pol.sum.webCats', { c: d.cats.map((c) => t('pol.cats.' + c)).join(', ') })] : []),
    d.location ? t('pol.sum.loc', { n: d.location }) : t('pol.sum.locOff'),
  ]
}

function liveSummaryLines(rules: Record<string, unknown>, t: TFunction) {
  const lines: string[] = []
  const rule = (key: string) => rules[key] as Record<string, unknown> | undefined
  for (const [key, field] of Object.entries(FLAG_FIELD)) {
    const value = rule(key)?.[field]
    if (typeof value === 'boolean') {
      lines.push(`${t(`pol.live.rule.r_${key}`)}: ${t(`pol.live.rule.r_${key}_${value ? 'yes' : 'no'}`)}`)
    }
  }
  const kiosk = rule('kiosk')
  const items = kiosk?.items
  const allowlist = kiosk?.allowlist
  if (Array.isArray(items)) {
    const categories = items.filter((it) => typeof it === 'object' && it != null && (it as { type?: unknown }).type === 'category').length
    const packages = items.filter((it) => typeof it === 'object' && it != null && (it as { type?: unknown }).type === 'package').length
    if (items.length === 0 && (!Array.isArray(allowlist) || allowlist.length === 0)) lines.push(t('pol.sum.noKiosk'))
    else if (categories > 0) lines.push(t('pol.sum.kioskItems', { categories, packages }))
    else lines.push(t('pol.sum.kioskApps', { n: packages }))
  } else if (Array.isArray(allowlist)) {
    lines.push(allowlist.length ? t('pol.sum.kioskApps', { n: allowlist.length }) : t('pol.sum.noKiosk'))
  }
  const blocked = rule('apps')?.blocked
  if (Array.isArray(blocked) && blocked.length) lines.push(t('pol.sum.appsBlocked', { n: blocked.length }))
  const password = rule('password')
  if (password?.quality === 'none') lines.push(t('pol.sum.lockNotRequired'))
  else if (password?.quality) {
    const n = password.min_length
    lines.push(t('pol.live.rule.passwordOn') + (typeof n === 'number' ? ` · ${t('pol.live.rule.passwordLength')}: ${n}` : ''))
  }
  const location = rule('location')?.mode
  if (location === 'on' || location === 'off') lines.push(location === 'on' ? t('pol.sum.locOn') : t('pol.sum.locOff'))
  const web = rule('web_filter')
  const domains = Array.isArray(web?.domains) ? web.domains.length : 0
  if (web?.mode === 'allowlist') lines.push(t('pol.sum.webAllow', { n: domains }))
  if (web?.mode === 'blocklist') lines.push(t('pol.sum.webBlock', { n: domains }))
  const managedApp = rule('managed_config')?.package
  if (typeof managedApp === 'string' && managedApp) lines.push(t('pol.sum.managed', { app: managedApp }))
  return lines.length ? lines : [t('pol.sum.defaults')]
}

function Summary({ lines, scope }: { lines: string[]; scope?: { n: number; pending: number } }) {
  const { t } = useTranslation()
  return (
    <Card className="overflow-hidden" role="region" aria-label={t('pol.summary')}>
      <div className="border-b border-line bg-sunken px-5 py-3"><MechLabel>{t('pol.summary')}</MechLabel></div>
      <motion.ul layout className="space-y-2 p-5 text-[14px]">
        <AnimatePresence initial={false}>
          {lines.map((l) => (
            <motion.li key={l} layout initial={{ opacity: 0, x: -6 }} animate={{ opacity: 1, x: 0 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick, ease: snap }} className="flex items-start gap-2.5">
              <span className="mt-[3px] flex size-4 shrink-0 items-center justify-center rounded-full bg-ok-soft text-ok"><Check className="size-2.5" strokeWidth={4} /></span>
              <span className="first-letter:uppercase">{l}</span>
            </motion.li>
          ))}
        </AnimatePresence>
      </motion.ul>
      {scope && <div className="flex gap-4 border-t border-line px-5 py-3 text-[12px] text-ink-3">
        <span className="font-mono">{t('common.devices', { n: fmtNum(scope.n) })}</span>
        {scope.pending > 0 && <span className="flex items-center gap-1 text-safety-ink"><RefreshCcw className="size-3" />{t('pol.pending', { n: scope.pending })}</span>}
      </div>}
    </Card>
  )
}

function Section({ icon, title, children }: { icon: ReactNode; title: string; children: ReactNode }) {
  return (
    <Card className="overflow-hidden">
      <div className="flex items-center gap-2 border-b border-line px-5 py-3 text-ink-2">{icon}<h2 className="text-[15px] font-semibold text-ink">{title}</h2></div>
      <div className="divide-y divide-line px-5">{children}</div>
    </Card>
  )
}
function Row({ label, children, changed, note }: { label: string; children: ReactNode; changed?: boolean; note?: string }) {
  return (
    <div className="relative flex min-h-[52px] flex-wrap items-center gap-3 py-2.5">
      {changed && <span className="absolute top-3 bottom-3 -left-5 w-[3px] bg-safety" aria-hidden />}
      <div className="min-w-0 flex-1">
        <div className="text-[14px]">{label}</div>
        {note && <div className="mt-0.5 flex items-center gap-1 text-[12px] text-safety-ink"><Info className="size-3" />{note}</div>}
      </div>
      {children}
    </div>
  )
}
function AllowBlock({ value, onChange }: { value: boolean; onChange: (v: boolean) => void }) {
  const { t } = useTranslation()
  return (
    <div role="radiogroup" className="inline-flex rounded-ctl border border-line bg-sunken p-[2px] text-[13px]">
      <button role="radio" aria-checked={value} onClick={() => onChange(true)} className={cx('h-7 rounded-[4px] px-2.5 font-medium', value ? 'border border-line-strong bg-surface text-ok' : 'text-ink-3 hover:text-ink')}>{t('pol.allowed')}</button>
      <button role="radio" aria-checked={!value} onClick={() => onChange(false)} className={cx('h-7 rounded-[4px] px-2.5 font-medium', !value ? 'border border-danger/40 bg-danger-soft text-danger' : 'text-ink-3 hover:text-ink')}>{t('pol.blocked')}</button>
    </div>
  )
}
function OnOff({ value, onChange }: { value: boolean; onChange: (v: boolean) => void }) {
  return (
    <button role="switch" aria-checked={value} onClick={() => onChange(!value)} className={cx('relative h-[22px] w-10 shrink-0 rounded-full border transition-colors duration-[160ms]', value ? 'border-graphite bg-graphite' : 'border-line-strong bg-sunken')}>
      <motion.span className={cx('absolute top-[2px] size-4 rounded-full', value ? 'bg-safety' : 'border border-line-strong bg-surface')} animate={{ left: value ? 20 : 2 }} transition={{ duration: dur.quick, ease: snap }} />
    </button>
  )
}

/* ── Live policies: the real admin API (ADR 0029) ──────────────────────────────────── */

/** Rules a version carries as the agent sees them: draft first, else the newest published. */
function rulesOf(d: ApiPolicyDetail): Record<string, unknown> {
  const draft = d.versions.find((v) => v.state === "draft")
  const published = [...d.versions].filter((v) => v.state !== "draft").sort((a, b) => b.version_number - a.version_number)[0]
  return (draft ?? published)?.rules ?? {}
}

function LivePoliciesPanel() {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  // The editor and its fetches are restricted to policy writers (ADR 0029/0041).
  const canWrite = mode === 'api' && admin != null && POLICY_WRITE_ROLES.has(admin.role)
  const [list, setList] = useState<ApiPolicy[] | null>(null)
  const [selected, setSelected] = useState("")
  const [detail, setDetail] = useState<ApiPolicyDetail | null>(null)
  const [rules, setRules] = useState<Record<string, unknown>>({})
  const [failure, setFailure] = useState("")
  const [notice, setNotice] = useState("")
  const [busy, setBusy] = useState(false)
  const [groupDevices, setGroupDevices] = useState<ApiDevice[]>([])
  const search = useSearch({ strict: false })
  const { deviceId, packageId, appAction } = parseInventoryIntent(search) ?? {}
  const dirty = detail != null && JSON.stringify(rules) !== JSON.stringify(rulesOf(detail))
  const [confirm, setConfirm] = useState<{ revision: number; policyId: string; count: number; group: string } | null>(null)
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()
  const changes = detail ? appRuleDiff(publishedRules(detail), rulesOf(detail)) : []
  const unknownKeys = unknownRuleKeys(rules)

  const detailRequest = useRef(0)
  const loadDetail = useCallback(async (id: string, signal?: AbortSignal) => {
    if (!base || !id) return
    const request = ++detailRequest.current
    setDetail(null)
    try {
      const d = await fetchPolicyDetail(base, id, { signal, credentials: "include" })
      if (signal?.aborted || request !== detailRequest.current) return
      setDetail(d)
      setRules(rulesOf(d))
      setFailure("")
    } catch {
      if (!signal?.aborted && request === detailRequest.current) setFailure(t("pol.live.error"))
    }
  }, [base, t])

  const dirtyRef = useRef(dirty)
  dirtyRef.current = dirty
  useEffect(() => {
    if (!base || !canWrite) return
    const c = new AbortController()
    const opts = { signal: c.signal, credentials: 'include' as const }
    if (deviceId && packageId && appAction) {
      let cancelled = false
      void (async () => {
        if (dirtyRef.current && !(await askConfirm(t('inventoryPolicy.discard'), { title: t('inventoryPolicy.discardAction'), confirmLabel: t('inventoryPolicy.discardAction') }))) return
        if (cancelled || c.signal.aborted) return
        ++detailRequest.current
        setDetail(null)
        setList(null)
        setNotice('')
        setConfirm(null)
        setFailure('')
        try {
          const [device, inventory] = await Promise.all([fetchDevice(base, deviceId, opts), fetchDeviceApps(base, deviceId, opts)])
          if (device.platform !== 'android' || device.retired_at || !inventory.apps.some((item) => item.package === packageId)) throw new Error('Inventory target unavailable')
          const candidates = await fetchGroupPolicies(base, device.group_id, c.signal)
          if (candidates.length !== 1) throw new Error('Group policy unavailable')
          const target = await fetchPolicyDetail(base, candidates[0].id, opts)
          if (target.group_id !== device.group_id) throw new Error('Group policy changed')
          if (cancelled || c.signal.aborted) return
          setList(candidates)
          setSelected(target.id)
          setDetail(target)
          setRules(applyInventoryAppAction(rulesOf(target), packageId, appAction))
        } catch (e) {
          if (!cancelled && !c.signal.aborted) setFailure(formatUserError(e, t, 'inventoryPolicy.targetError'))
        }
      })()
      return () => { cancelled = true; c.abort() }
    }
    fetchPolicies(base, opts)
      .then((r) => {
        if (c.signal.aborted) return
        setList(r.policies)
        const first = r.policies[0]?.id ?? ""
        setSelected(first)
        if (first) void loadDetail(first, c.signal)
      })
      .catch((e: unknown) => { if (!c.signal.aborted) setFailure(formatUserError(e, t, "pol.live.error")) })
    return () => c.abort()
  }, [base, canWrite, loadDetail, t, deviceId, packageId, appAction, askConfirm])

  useEffect(() => {
    if (!base || !detail?.group_id) { setGroupDevices([]); return }
    const c = new AbortController()
    fetchDevices(base, { groupId: detail.group_id, pageSize: 100, signal: c.signal, credentials: 'include' })
      .then((res) => { if (!c.signal.aborted) setGroupDevices(res.devices) })
      .catch(() => { if (!c.signal.aborted) setGroupDevices([]) })
    return () => c.abort()
  }, [base, detail?.group_id, detail?.published_version])

  if (!base || !canWrite) return <p className="px-6 text-[13px] text-ink-3">{t('pol.live.writeRequired')}</p>

  const reviewPublish = async () => {
    if (!detail || busy || dirty) return
    if (!changes.length) { void attempt('publish'); return }
    setBusy(true)
    setFailure('')
    try {
      const ids = new Set<string>()
      const tokens = new Set<string>()
      let pageToken = ''
      do {
        if (tokens.has(pageToken)) throw new Error('Repeated device page')
        tokens.add(pageToken)
        const page = await fetchDevices(base, { groupId: detail.group_id, pageToken, credentials: 'include' })
        for (const device of page.devices) if (device.group_id === detail.group_id) ids.add(device.id)
        pageToken = page.next_page_token
      } while (pageToken)
      const groups = await fetchGroups(base).catch(() => null)
      setConfirm({ revision: detail.revision, policyId: detail.id, count: ids.size, group: groups?.groups.find((group) => group.id === detail.group_id)?.name ?? detail.group_id })
    } catch (e) {
      setFailure(formatUserError(e, t, 'inventoryPolicy.scopeError'))
    } finally {
      setBusy(false)
    }
  }

  /** The server is the validator (ADR 0041): its 400 message names the offending rule. */
  const attempt = async (action: "save" | "publish") => {
    if (!detail || busy) return
    setBusy(true)
    setFailure("")
    setNotice("")
    try {
      if (action === "save") {
        const d = await savePolicyDraft(base, detail.id, detail.revision, rules, "include")
        setDetail(d)
        setRules(rulesOf(d))
        setNotice(t("pol.live.saved"))
      } else {
        const d = await publishPolicy(base, detail.id, detail.revision, "include")
        setDetail(d)
        setRules(rulesOf(d))
        setNotice(t("pol.live.published", { v: d.published_version ?? "?" }))
        toast({ tone: "ok", title: t("pol.live.published", { v: d.published_version ?? "?" }) })
      }
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) setFailure(t("pol.live.conflict"))
      else if (e instanceof ApiError && e.status === 422 && e.preflight) {
        const unmet = e.preflight.unmet_devices.map((d) => {
          const ver = d.agent_version ? ` v${d.agent_version}` : ''
          const reasonText = t(`kiosk.preflightReason.${d.reason}`, { defaultValue: formatPreflightBlocked(d.reason, t).text })
          return `${d.device_name}${ver} (${reasonText})`
        }).join(', ')
        const blocked = formatPreflightBlocked(e.preflight.publish_blocked_reason, t).text
        setFailure(unmet ? `${blocked}: ${unmet}` : blocked)
      }
      else setFailure(formatUserError(e, t, "pol.live.error"))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="space-y-4 px-4 pb-4 sm:px-6" data-testid="policies-live-root">
      {/* Shown even with no policy loaded: the migration note does not depend on one, and
          the group link appears only when a real group id is known. */}
      <div role="note" data-testid="legacy-route-banner" className="flex flex-wrap items-center gap-2 rounded-card border border-line bg-sunken px-4 py-2.5 text-[13px] text-ink-2">
        <Info className="size-4 shrink-0 text-ink-3" />
        <span>{t('groupHub.legacyBanner')}</span>
        {detail?.group_id && (
          <Link to="/groups/$groupId" params={{ groupId: detail.group_id }} search={{ tab: 'security' }} className="ml-auto font-semibold text-ink underline underline-offset-2" data-testid="legacy-route-open">
            {t('groupHub.legacyOpenGroup')} →
          </Link>
        )}
      </div>
      <Card className="overflow-hidden">
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-5 py-3">
          <MechLabel>{t("pol.live.title")}</MechLabel>
          {list && list.length > 0 &&
            <select value={selected} onChange={(e) => { setSelected(e.target.value); void loadDetail(e.target.value) }} aria-label={t("pol.live.policy")}
              className="ml-2 h-8 rounded-ctl border border-line-strong bg-surface px-2 text-[13px] outline-none focus:border-ink">
              {list.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>}
          {detail && <>
            <span className="text-[12px] text-ink-3">{t("pol.live.revision", { n: detail.revision })}</span>
            {detail.published_version != null && <Badge tone="ok">{t("pol.live.publishedBadge", { v: detail.published_version })}</Badge>}
            {detail.has_draft && <Badge tone="warn">{t("pol.live.draftBadge")}</Badge>}
          </>}
          <Button size="sm" className="ml-auto" onClick={() => void loadDetail(selected)}>{t("live.reload")}</Button>
          <Button size="sm" disabled={!detail || busy} onClick={() => void attempt("save")}>{t("pol.live.saveDraft")}</Button>
          <Button size="sm" variant="primary" disabled={!detail || busy || dirty || !detail.has_draft} onClick={() => void reviewPublish()}>{t("pol.live.publish")}</Button>
        </div>
        {list && list.length === 0 && <p className="px-5 py-3 text-[13px] text-ink-3">{t("pol.live.empty")}</p>}
        {detail && <div className="grid items-start gap-4 p-5 xl:grid-cols-[minmax(0,1fr)_340px]">
          <Summary lines={liveSummaryLines(rules, t)} />
          <div className="min-w-0 xl:order-first">
            <div className="text-[12px] text-ink-3">{t("pol.live.rules")}</div>
            <RuleEditor rules={rules} onChange={setRules} />
            <ManagedConfigEditor key={`${detail.id}:${detail.revision}`} base={base} policy={detail.id} group={detail.group_id}
              rule={rules.managed_config as ManagedConfigRule | undefined} change={value => setRules(previous => {
                const next = { ...previous }
                if (value) next.managed_config = value
                else delete next.managed_config
                return next
              })} />
            {unknownKeys.length > 0 && <p className="mt-2 text-[11px] text-safety-ink">{t("pol.live.rawPreserved", { keys: unknownKeys.join(", ") })}</p>}
            <p className="mt-2 text-[11px] text-ink-3">{t("pol.live.rulesHint")}</p>
          </div>
        </div>}
        {deviceId && packageId && appAction && detail && <p className="px-5 pb-3 text-sm">{t(`inventoryPolicy.${appAction}`)}: <code>{packageId}</code></p>}
        {confirm && detail && confirm.policyId === detail.id && confirm.revision === detail.revision && !dirty && <section aria-label={t('inventoryPolicy.reviewTitle')} className="space-y-2 border-t border-line px-5 py-3">
          <h3 className="font-medium">{t('inventoryPolicy.reviewTitle')}</h3>
          <p>{t('inventoryPolicy.impact', { group: confirm.group, count: confirm.count })}</p>
          <ul className="font-mono text-xs">{changes.map((change) => <li key={change}>{change}</li>)}</ul>
          <div className="flex gap-2">
            <Button size="sm" onClick={() => setConfirm(null)}>{t('inventoryPolicy.cancel')}</Button>
            <Button size="sm" variant="primary" disabled={busy} onClick={() => { setConfirm(null); void attempt('publish') }}>{t('inventoryPolicy.confirm')}</Button>
          </div>
        </section>}
        {detail && groupDevices.some((dev) => dev.policy_rule_status?.some((r) => r.rule === 'kiosk')) && (
          <div className="border-t border-line px-5 py-3">
            <MechLabel>{t('pol.live.kioskDeviceStatusTitle')}</MechLabel>
            <ul className="mt-2 space-y-1.5" aria-label={t('pol.live.kioskDeviceStatusTitle')}>
              {groupDevices.map((dev) => {
                const kr = dev.policy_rule_status?.find((r) => r.rule === 'kiosk')
                if (!kr) return null
                const tone = kr.state === 'applied' ? 'ok' : kr.state === 'waiting' ? 'warn' : 'danger'
                const label = kr.state === 'waiting'
                  ? t('device.kioskRuleWaiting')
                  : t('device.policyRuleState.' + kr.state, { defaultValue: kr.state })
                return (
                  <li key={dev.id} className="flex flex-wrap items-center gap-2 text-[12px]">
                    <span className="font-mono font-medium text-ink">{dev.serial_number ?? dev.name ?? dev.id}</span>
                    <Badge tone={tone}>{label}</Badge>
                    {kr.reason && <span className="text-[11px] text-ink-2" title={kr.reason}>{formatRuleApplyReason(kr.reason, t)}</span>}
                  </li>
                )
              })}
            </ul>
          </div>
        )}
        {failure && <p role="alert" className="px-5 pb-3 text-[13px] text-danger">{failure}</p>}
        {notice && <p role="status" className="px-5 pb-3 text-[13px] text-ok">{notice}</p>}
      </Card>
      {confirmDialog}
    </div>
  )
}
