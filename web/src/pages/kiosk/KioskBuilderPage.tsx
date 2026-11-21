import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { AnimatePresence, Reorder, motion, useDragControls } from 'motion/react'
import { Check, Eye, EyeOff, GripVertical, Info, KeyRound, Lock, Plus, Rocket, Smartphone, Tablet, Undo2, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, Segmented, cx } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { groupById, siteById, tenant } from '../../mock/data'
import { fmtNum } from '../../lib/format'
import { dur, snap } from '../../lib/motion'
import { useToast } from '../../app/toast'
import { useSession } from '../../app/AuthSession'
import { POLICY_WRITE_ROLES } from '../../lib/roles'
import {
  ApiError, fetchPolicies, fetchPolicyDetail, publishPolicy, resolveApiBase, savePolicyDraft,
  type ApiPolicy, type ApiPolicyDetail,
} from '../../lib/api'
import { appById, catalog, kioskProfiles, type KioskConfig, type KioskProfile } from './kioskModel'
import { KioskPreview } from './KioskPreview'

export function KioskBuilderPage() {
  const { t, i18n } = useTranslation()
  const toast = useToast()
  const [profiles, setProfiles] = useState<KioskProfile[]>(kioskProfiles)
  const [activeId, setActiveId] = useState(kioskProfiles[0].id)
  const active = profiles.find((p) => p.id === activeId)!
  const [draft, setDraft] = useState<KioskConfig>(active.config)
  const [tablet, setTablet] = useState(false)
  const [lang, setLang] = useState<'en' | 'id'>((i18n.language as 'en' | 'id') ?? 'en')
  const dirty = JSON.stringify(draft) !== JSON.stringify(active.config)
  const deviceCount = active.groupIds.reduce((a, g) => a + groupById[g].size, 0)

  const switchProfile = (id: string) => { setActiveId(id); setDraft(profiles.find((p) => p.id === id)!.config) }
  const set = <K extends keyof KioskConfig>(k: K, v: KioskConfig[K]) => setDraft((d) => ({ ...d, [k]: v }))
  const setStrip = (k: keyof KioskConfig['strip'], v: boolean) => setDraft((d) => ({ ...d, strip: { ...d.strip, [k]: v } }))
  const publish = () => {
    const v = active.version + 1
    setProfiles((ps) => ps.map((p) => (p.id === active.id ? { ...p, version: v, config: draft } : p)))
    toast({ tone: 'ok', title: t('kiosk.publishedToast', { v, n: fmtNum(deviceCount) }), body: t('devices.willApply') })
  }

  return (
    <div className="pb-8">
      <PageHeader
        title={t('kiosk.title')}
        subtitle={t('kiosk.subtitle')}
        actions={
          <div className="flex rounded-ctl border border-line bg-sunken p-[2px]">
            {profiles.map((p) => (
              <button key={p.id} onClick={() => switchProfile(p.id)} aria-pressed={p.id === activeId}
                className={cx('h-8 rounded-[4px] px-3 text-[13px] font-medium transition-colors', p.id === activeId ? 'border border-line-strong bg-surface text-ink' : 'text-ink-3 hover:text-ink')}>
                {p.name}
              </button>
            ))}
          </div>
        }
      />

      {/* profile bar */}
      <div className="mx-6 mb-4 flex flex-wrap items-center gap-3 rounded-card border border-line bg-surface px-5 py-3">
        <div>
          <MechLabel>{t('kiosk.assignedTo')}</MechLabel>
          <div className="mt-0.5 flex flex-wrap gap-1.5">
            {active.groupIds.map((g) => <Badge key={g}>{groupById[g].name} · {siteById[groupById[g].siteId].name.split(' ')[0]}</Badge>)}
            <span className="font-mono text-[12px] text-ink-3">{t('kiosk.devicesN', { n: fmtNum(deviceCount) })}</span>
          </div>
        </div>
        <div className="ml-auto flex items-center gap-2">
          <AnimatePresence mode="wait" initial={false}>
            {dirty ? (
              <motion.span key="d" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="flex items-center gap-2 text-[13px] font-medium text-safety-ink">
                <span className="size-2 rounded-full bg-safety" style={{ animation: 'led-busy 1.2s linear infinite' }} />{t('kiosk.draft')}
              </motion.span>
            ) : (
              <motion.span key="p" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} className="flex items-center gap-1.5 font-mono text-[12px] text-ink-3">
                <Check className="size-3.5 text-ok" />{t('kiosk.published', { v: active.version })}
              </motion.span>
            )}
          </AnimatePresence>
          <Button disabled={!dirty} onClick={() => setDraft(active.config)}><Undo2 className="size-4" />{t('kiosk.discard')}</Button>
          <Button variant="primary" disabled={!dirty} onClick={publish}><Rocket className="size-4" />{t('kiosk.publish', { n: fmtNum(deviceCount) })}</Button>
        </div>
      </div>

      <LiveKioskPublish packages={kioskPackages(draft)} />

      <div className="grid gap-4 px-6 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto]">
        <div className="space-y-4">
          <AppsEditor draft={draft} setApps={(apps) => set('apps', apps)} />
        </div>
        <div className="space-y-4">
          <Section title={t('kiosk.layout')}>
            <Field label={t('kiosk.mode')}>
              <Segmented label={t('kiosk.mode')} value={draft.mode} onChange={(v) => set('mode', v)} options={[{ value: 'multi', label: t('kiosk.multi') }, { value: 'single', label: t('kiosk.single') }]} />
              {draft.mode === 'single' && <Hint>{t('kiosk.singleHint')} {t('kiosk.singleNeedsOne')}</Hint>}
            </Field>
            {draft.mode === 'multi' && <>
              <Field label={t('kiosk.columns')}>
                <Segmented label={t('kiosk.columns')} value={String(draft.columns) as '2' | '3' | '4'} onChange={(v) => set('columns', Number(v) as 2 | 3 | 4)} options={[{ value: '2', label: '2' }, { value: '3', label: '3' }, { value: '4', label: '4' }]} />
                <Hint>{t('kiosk.perPage')}</Hint>
              </Field>
              <Field label={t('kiosk.tileSize')}>
                <Segmented label={t('kiosk.tileSize')} value={draft.tile} onChange={(v) => set('tile', v)} options={[{ value: 'm', label: t('kiosk.tile.m') }, { value: 'l', label: t('kiosk.tile.l') }]} />
                {draft.tile === 'l' && draft.columns > 2 && !tablet && <Hint warn>{t('kiosk.warnBig', { c: draft.columns })}</Hint>}
              </Field>
            </>}
          </Section>
          <Section title={t('kiosk.branding')}>
            <Toggle on={draft.showLogo} onChange={(v) => set('showLogo', v)} label={t('kiosk.showLogo')} />
            <Field label={t('kiosk.headerTitle')}>
              <input value={draft.headerTitle} maxLength={28} onChange={(e) => set('headerTitle', e.target.value)} className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink" />
            </Field>
            <Field label={t('kiosk.wallpaper')}>
              <div className="flex gap-2">
                {(['paper', 'graphite', 'blueprint'] as const).map((w) => (
                  <button key={w} onClick={() => set('wallpaper', w)} aria-pressed={draft.wallpaper === w}
                    className={cx('flex flex-1 flex-col items-center gap-1.5 rounded-ctl border p-2 text-[12px]', draft.wallpaper === w ? 'border-graphite ring-1 ring-graphite' : 'border-line hover:border-line-strong')}>
                    <span className={cx('h-9 w-full rounded-[3px] border border-line', w === 'graphite' ? 'bg-[#1F2328]' : 'bg-[#F6F5F2]', w === 'blueprint' && 'blueprint')} />
                    {t('kiosk.wp.' + w)}
                  </button>
                ))}
              </div>
            </Field>
          </Section>
          <Section title={t('kiosk.statusStrip')}>
            <Toggle on={draft.strip.operator} onChange={(v) => setStrip('operator', v)} label={t('kiosk.showOperator')} />
            <Toggle on={draft.strip.endShift} onChange={(v) => setStrip('endShift', v)} label={t('kiosk.showEndShift')} />
            <Toggle on={draft.strip.battery} onChange={(v) => setStrip('battery', v)} label={t('kiosk.showBattery')} />
            <Toggle on={draft.strip.wifi} onChange={(v) => setStrip('wifi', v)} label={t('kiosk.showWifi')} />
            <Toggle on={draft.strip.clock} onChange={(v) => setStrip('clock', v)} label={t('kiosk.showClock')} />
          </Section>
          <Section title={t('kiosk.exit')}>
            <p className="text-[13px] text-ink-2">{t('kiosk.exitHow')}</p>
            <PinRow />
          </Section>
        </div>

        {/* preview */}
        <div className="xl:sticky xl:top-4 xl:self-start">
          <Card className="p-5">
            <div className="flex items-center gap-2">
              <MechLabel>{t('kiosk.preview')}</MechLabel>
              <span className="size-1.5 rounded-full bg-ok" style={{ animation: 'led-on 900ms linear 1' }} key={JSON.stringify(draft)} />
            </div>
            <div className="mt-3 flex flex-wrap gap-2">
              <Segmented label={t('kiosk.device')} value={tablet ? 'tab' : 'hh'} onChange={(v) => setTablet(v === 'tab')}
                options={[{ value: 'hh', label: <><Smartphone className="size-3.5" />{t('kiosk.handheld')}</> }, { value: 'tab', label: <><Tablet className="size-3.5" />{t('kiosk.tablet')}</> }]} />
              <Segmented label={t('kiosk.lang')} value={lang} onChange={setLang} options={[{ value: 'en', label: 'EN' }, { value: 'id', label: 'ID' }]} />
            </div>
            <div className="mt-5">
              <KioskPreview cfg={draft} tablet={tablet} lang={lang} tenantShort={tenant.short} />
            </div>
            <Summary cfg={draft} lang={lang} />
            <p className="mt-2 text-center text-[11px] text-ink-3">{t('kiosk.previewNote')}</p>
          </Card>
        </div>
      </div>
    </div>
  )
}

/* ── Apps editor: reorderable list + catalog ────────────────────────── */
function AppsEditor({ draft, setApps }: { draft: KioskConfig; setApps: (a: string[]) => void }) {
  const { t, i18n } = useTranslation()
  const nm = (id: string) => (i18n.language === 'id' ? appById[id].nameId : appById[id].name)
  const available = catalog.filter((a) => !draft.apps.includes(a.id))
  return (
    <>
      <Section title={t('kiosk.apps')} aside={<span className="font-mono text-[12px] text-ink-3">{draft.apps.length}</span>}>
        <p className="-mt-1 text-[12px] text-ink-3">{t('kiosk.appsHint')}</p>
        {draft.apps.length === 0 ? (
          <div className="rounded-ctl border-2 border-dashed border-line-strong px-4 py-6 text-center text-[13px] text-ink-3">{t('kiosk.empty')}</div>
        ) : (
          <Reorder.Group axis="y" values={draft.apps} onReorder={setApps} className="space-y-1.5">
            {draft.apps.map((id, i) => <AppRow key={id} id={id} index={i} single={draft.mode === 'single'} name={nm(id)} onRemove={() => setApps(draft.apps.filter((x) => x !== id))} />)}
          </Reorder.Group>
        )}
      </Section>
      <Section title={t('kiosk.available')} aside={<span className="font-mono text-[12px] text-ink-3">{available.length}</span>}>
        <div className="grid grid-cols-2 gap-1.5">
          <AnimatePresence initial={false}>
            {available.map((a) => (
              <motion.button layout key={a.id} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick, ease: snap }}
                onClick={() => setApps([...draft.apps, a.id])}
                className="group flex items-center gap-2.5 rounded-ctl border border-line bg-surface px-2.5 py-2 text-left hover:border-line-strong">
                <span className="flex size-7 items-center justify-center rounded-[6px] text-white" style={{ background: a.tone }}><a.icon className="size-3.5" /></span>
                <span className="min-w-0 flex-1 truncate text-[13px] font-medium">{nm(a.id)}</span>
                <Plus className="size-4 text-ink-3 group-hover:text-ink" />
              </motion.button>
            ))}
          </AnimatePresence>
        </div>
      </Section>
    </>
  )
}
function AppRow({ id, index, name, single, onRemove }: { id: string; index: number; name: string; single: boolean; onRemove: () => void }) {
  const { t } = useTranslation()
  const controls = useDragControls()
  const a = appById[id]
  const dim = single && index > 0
  return (
    <Reorder.Item value={id} dragListener={false} dragControls={controls} transition={{ duration: dur.base, ease: snap }}
      whileDrag={{ scale: 1.015, boxShadow: '0 10px 24px rgba(0,0,0,.14)' }}
      className={cx('relative flex items-center gap-2.5 rounded-ctl border border-line bg-surface py-1.5 pr-2 pl-1 select-none', dim && 'opacity-45')}>
      <button aria-label="Drag to reorder" onPointerDown={(e) => controls.start(e)} className="flex h-8 w-6 cursor-grab touch-none items-center justify-center text-ink-3 hover:text-ink active:cursor-grabbing"><GripVertical className="size-4" /></button>
      <span className="w-4 text-right font-mono text-[11px] text-ink-3">{index + 1}</span>
      <span className="flex size-8 items-center justify-center rounded-[7px] text-white" style={{ background: a.tone }}><a.icon className="size-4" /></span>
      <span className="min-w-0 flex-1">
        <span className="block truncate text-[14px] font-medium">{name}</span>
        <span className="block truncate font-mono text-[11px] text-ink-3">{a.pkg}</span>
      </span>
      {single && index === 0 && <Badge tone="info"><Lock className="size-3" />{t('kiosk.single')}</Badge>}
      <button aria-label={t('kiosk.remove')} onClick={onRemove} className="flex size-8 items-center justify-center rounded-ctl text-ink-3 hover:bg-sunken hover:text-danger"><X className="size-4" /></button>
    </Reorder.Item>
  )
}

/* ── small parts ────────────────────────────────────────────────────── */
function Section({ title, aside, children }: { title: string; aside?: ReactNode; children: ReactNode }) {
  return (
    <Card className="p-5">
      <div className="mb-3 flex items-center"><h2 className="text-[15px] font-semibold">{title}</h2><span className="ml-auto">{aside}</span></div>
      <div className="space-y-3.5">{children}</div>
    </Card>
  )
}
function Field({ label, children }: { label: string; children: ReactNode }) {
  return <div className="flex flex-col gap-1.5"><MechLabel>{label}</MechLabel>{children}</div>
}
function Hint({ children, warn }: { children: ReactNode; warn?: boolean }) {
  return <p className={cx('flex items-start gap-1.5 text-[12px]', warn ? 'text-safety-ink' : 'text-ink-3')}><Info className="mt-[1px] size-3.5 shrink-0" />{children}</p>
}
function Toggle({ on, onChange, label }: { on: boolean; onChange: (v: boolean) => void; label: string }) {
  return (
    <button role="switch" aria-checked={on} onClick={() => onChange(!on)} className="flex w-full items-center gap-3 text-left text-[14px]">
      <span className={cx('relative h-[22px] w-10 shrink-0 rounded-full border transition-colors duration-[160ms]', on ? 'border-graphite bg-graphite' : 'border-line-strong bg-sunken')}>
        <motion.span className={cx('absolute top-[2px] size-4 rounded-full', on ? 'bg-safety' : 'border border-line-strong bg-surface')} animate={{ left: on ? 20 : 2 }} transition={{ duration: dur.quick, ease: snap }} />
      </span>
      {label}
    </button>
  )
}
function PinRow() {
  const { t } = useTranslation()
  const [show, setShow] = useState(false)
  const [pin, setPin] = useState('482915')
  return (
    <div className="flex items-center gap-2">
      <span className="flex h-9 flex-1 items-center gap-2 rounded-ctl border border-line-strong bg-sunken px-3">
        <KeyRound className="size-4 text-ink-3" /><span className="label-mech">{t('kiosk.pin')}</span>
        <span className="ml-auto font-mono text-[14px] tracking-[0.3em]">{show ? pin : '••••••'}</span>
      </span>
      <Button size="md" variant="ghost" aria-label="Show PIN" onClick={() => setShow(!show)}>{show ? <EyeOff className="size-4" /> : <Eye className="size-4" />}</Button>
      <Button onClick={() => setPin(String(Math.floor(100000 + Math.random() * 900000)))}>{t('kiosk.rotatePin')}</Button>
    </div>
  )
}
function Summary({ cfg, lang }: { cfg: KioskConfig; lang: 'en' | 'id' }) {
  const { t } = useTranslation()
  const first = cfg.apps[0] ? (lang === 'id' ? appById[cfg.apps[0]].nameId : appById[cfg.apps[0]].name) : '—'
  const items = useMemo(() => [
    cfg.mode === 'single' ? t('kiosk.summarySingle', { app: first }) : t('kiosk.summaryApps', { n: cfg.apps.length }),
    t('kiosk.summaryLocked'),
  ], [cfg, first, t])
  return (
    <div className="mt-5 rounded-ctl border border-line bg-sunken px-4 py-3">
      <MechLabel>{t('kiosk.summary')}</MechLabel>
      <ul className="mt-1.5 space-y-1 text-[13px]">
        {items.map((s) => <li key={s} className="flex items-center gap-2"><Check className="size-3.5 text-ok" />{s}</li>)}
      </ul>
    </div>
  )
}

/** The packages a kiosk config pins, in catalog order, deduplicated. */
function kioskPackages(config: KioskConfig): string[] {
  const out: string[] = []
  for (const id of config.apps) {
    const pkg = appById[id]?.pkg
    if (pkg && !out.includes(pkg)) out.push(pkg)
  }
  return out
}

/** The rules a live policy currently carries (its draft when present, else the newest published). */
function currentRules(d: ApiPolicyDetail): Record<string, unknown> {
  const draft = [...d.versions].find((v) => v.state === 'draft')
  const published = [...d.versions].filter((v) => v.state !== 'draft').sort((a, b) => b.version_number - a.version_number)[0]
  return (draft ?? published)?.rules ?? {}
}

const NO_POLICIES: ApiPolicy[] = []

/**
 * Kiosk builder → live policy (T13). The preview above stays a local design surface; this
 * panel writes the resulting `kiosk.allowlist` into a real policy: draft first, then publish.
 * Rendered only inside an authenticated API session holding policies.write, so the demo mode
 * keeps its clearly labelled sample editor and never pretends to save.
 */
function LiveKioskPublish({ packages }: { packages: string[] }) {
  const { t } = useTranslation()
  const toast = useToast()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  const canWrite = mode === 'api' && admin != null && POLICY_WRITE_ROLES.has(admin.role)
  const [policies, setPolicies] = useState<ApiPolicy[]>(NO_POLICIES)
  const [policyId, setPolicyId] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [version, setVersion] = useState<number | null>(null)

  useEffect(() => {
    if (!base || !canWrite) return
    const c = new AbortController()
    fetchPolicies(base, { signal: c.signal, credentials: 'include' })
      .then((r) => {
        if (c.signal.aborted) return
        setPolicies(r.policies)
        setPolicyId((prev) => prev || r.policies[0]?.id || '')
      })
      .catch(() => { if (!c.signal.aborted) setError(t('kiosk.liveError')) })
    return () => c.abort()
  }, [base, canWrite, t])

  if (!base || !canWrite) return null

  const publish = async () => {
    if (!policyId || busy || packages.length === 0) return
    setBusy(true)
    setError('')
    setVersion(null)
    try {
      const detail = await fetchPolicyDetail(base, policyId, { credentials: 'include' })
      // Keep the admin's exit PIN verifier (ADR 0055) when only the app list changes.
      const prior = currentRules(detail)['kiosk'] as Record<string, unknown> | undefined
      const kiosk: Record<string, unknown> = { allowlist: packages }
      if (prior && typeof prior === 'object' && prior['exit_pin']) kiosk['exit_pin'] = prior['exit_pin']
      const saved = await savePolicyDraft(base, policyId, detail.revision, { ...currentRules(detail), kiosk }, 'include')
      const published = await publishPolicy(base, policyId, saved.revision, 'include')
      setVersion(published.published_version ?? null)
      toast({ tone: 'ok', title: t('kiosk.livePublished', { v: published.published_version ?? '?' }) })
    } catch (e) {
      setError(e instanceof ApiError ? e.message : t('kiosk.liveError'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="mx-6 mb-4 rounded-card border border-line bg-surface px-5 py-3">
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-0">
          <MechLabel>{t('kiosk.liveTitle')}</MechLabel>
          <p className="mt-0.5 text-[12px] text-ink-3">{t('kiosk.liveHint')}</p>
        </div>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          <select aria-label={t('kiosk.livePick')} value={policyId} onChange={(e) => setPolicyId(e.target.value)}
            className="h-9 min-w-[200px] rounded-ctl border border-line-strong bg-surface px-3 text-[13px]">
            {policies.length === 0 && <option value="">{t('kiosk.liveNone')}</option>}
            {policies.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          </select>
          <Button variant="primary" disabled={!policyId || busy || packages.length === 0} onClick={publish}>
            <Rocket className="size-4" />{t('kiosk.livePublish')}
          </Button>
        </div>
      </div>
      {packages.length === 0 && <p className="mt-2 text-[12px] text-safety-ink">{t('kiosk.liveNoApps')}</p>}
      {version != null && <p className="mt-2 font-mono text-[12px] text-ok">{t('kiosk.liveVersion', { v: version })}</p>}
      {error && <p role="alert" className="mt-2 text-[12px] text-danger">{error}</p>}
    </div>
  )
}
