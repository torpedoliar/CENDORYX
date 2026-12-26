import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { AnimatePresence, Reorder, motion, useDragControls } from 'motion/react'
import { AlertTriangle, Check, Eye, EyeOff, GripVertical, Info, KeyRound, Lock, Plus, RefreshCw, Rocket, Smartphone, Tablet, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, Segmented, cx } from '../../components/ui'
import { dur, snap } from '../../lib/motion'
import { fmtNum } from '../../lib/format'
import type {
  ApiAppRelease, ApiDeviceApp, ApiKioskItem, ApiKioskLayout, ApiKioskModelOverride, ApiKioskPreflight, ApiKioskPrerequisite, ApiKioskProfile, KioskCategory,
} from '../../lib/api'
import { formatPreflightBlocked } from '../../lib/errors'
import {
  catalog, categoryById, KIOSK_CATEGORIES, kioskItemKey, packageIdOf, resolveKioskTile,
  type KioskConfig, type KioskItem,
} from './kioskModel'
import { KioskPreview } from './KioskPreview'
import { EditionNotice, useLocked } from '../../components/EditionNotice'

export const LAUNCHER_PKG = 'id.cendoryx.agent'
export const PKG_RE = /^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$/
export const PROTECTED_OVERRIDE_PKGS = new Set(['id.cendoryx.agent', 'android', 'com.android.systemui'])

export const DEFAULT_STRIP: KioskConfig['strip'] = {
  operator: true,
  battery: true,
  wifi: true,
  clock: true,
  endShift: true,
}

export type DeviceModelGroup = {
  key: string
  manufacturer: string
  model: string
  sampleDeviceId: string
  deviceCount: number
  inGroup: boolean
}

export function modelKey(manufacturer: string, model: string): string {
  return `${manufacturer.trim().toLowerCase()}::${model.trim().toLowerCase()}`
}

export function itemsFromApi(p: Pick<ApiKioskProfile, 'items' | 'allowlist'>): KioskItem[] {
  if (Array.isArray(p.items)) {
    const isSelfPin = p.items.length === 1 && p.items[0].type === 'package' && p.items[0].package === LAUNCHER_PKG
    return isSelfPin
      ? p.items
      : p.items.filter((it) => !(it.type === 'package' && it.package === LAUNCHER_PKG))
  }
  const allow = Array.isArray(p.allowlist) ? p.allowlist : []
  const filtered = allow.length === 1 && allow[0] === LAUNCHER_PKG ? allow : allow.filter((pkg) => pkg !== LAUNCHER_PKG)
  return filtered.map((pkg) => ({ type: 'package', package: pkg }))
}

export function configFromApi(p: Pick<ApiKioskProfile, 'group_name' | 'allowlist' | 'items' | 'model_overrides' | 'prerequisites' | 'layout'>): KioskConfig {
  const lay = p.layout ?? {}
  const allow = Array.isArray(p.allowlist) ? p.allowlist : []
  const items = itemsFromApi(p)
  const inferredMode: 'multi' | 'single' =
    lay.mode === 'single' || lay.mode === 'multi' ? lay.mode : items.length === 1 && !allow.includes(LAUNCHER_PKG) ? 'single' : 'multi'
  return {
    mode: inferredMode,
    items,
    modelOverrides: Array.isArray(p.model_overrides) ? p.model_overrides : [],
    prerequisites: Array.isArray(p.prerequisites) ? p.prerequisites : [],
    columns: lay.columns === 2 || lay.columns === 3 || lay.columns === 4 ? lay.columns : 2,
    tile: lay.tile === 'l' || lay.tile === 'm' ? lay.tile : 'm',
    showLogo: lay.show_logo ?? true,
    headerTitle: typeof lay.header_title === 'string' && lay.header_title ? lay.header_title : p.group_name.slice(0, 28),
    wallpaper: lay.wallpaper === 'graphite' || lay.wallpaper === 'blueprint' || lay.wallpaper === 'paper' ? lay.wallpaper : 'paper',
    strip: {
      operator: lay.strip?.operator ?? DEFAULT_STRIP.operator,
      battery: lay.strip?.battery ?? DEFAULT_STRIP.battery,
      wifi: lay.strip?.wifi ?? DEFAULT_STRIP.wifi,
      clock: lay.strip?.clock ?? DEFAULT_STRIP.clock,
      endShift: lay.strip?.end_shift ?? DEFAULT_STRIP.endShift,
    },
  }
}

export function configFromPolicyKioskRule(kioskRule: Record<string, unknown> | undefined, groupName: string): KioskConfig {
  const r = kioskRule ?? {}
  return configFromApi({
    group_name: groupName,
    allowlist: Array.isArray(r['allowlist']) ? (r['allowlist'] as string[]) : [],
    items: Array.isArray(r['items']) ? (r['items'] as ApiKioskItem[]) : undefined,
    model_overrides: Array.isArray(r['model_overrides']) ? (r['model_overrides'] as ApiKioskModelOverride[]) : undefined,
    prerequisites: Array.isArray(r['prerequisites']) ? (r['prerequisites'] as ApiKioskPrerequisite[]) : undefined,
    layout: (r['layout'] && typeof r['layout'] === 'object') ? (r['layout'] as ApiKioskLayout) : undefined,
  })
}

export function layoutPayload(cfg: KioskConfig): ApiKioskLayout {
  return {
    mode: cfg.mode,
    columns: cfg.columns,
    tile: cfg.tile,
    wallpaper: cfg.wallpaper,
    header_title: cfg.headerTitle.trim().slice(0, 28),
    show_logo: cfg.showLogo,
    strip: {
      operator: cfg.strip.operator,
      battery: cfg.strip.battery,
      wifi: cfg.strip.wifi,
      clock: cfg.strip.clock,
      end_shift: cfg.strip.endShift,
    },
  }
}

export function manualPackagesOf(items: KioskItem[]): string[] {
  return Array.from(
    new Set(
      items
        .filter((it): it is { type: 'package'; package: string } => it.type === 'package')
        .map((it) => packageIdOf(it.package)),
    ),
  )
}

export function syncAllowlist(mode: 'multi' | 'single', manualPkgs: string[]): string[] {
  if (manualPkgs.length === 0) return []
  if (mode === 'single') return [manualPkgs[0]]
  if (manualPkgs.length === 1 && manualPkgs[0] === LAUNCHER_PKG) return manualPkgs
  return manualPkgs.includes(LAUNCHER_PKG) ? manualPkgs : [LAUNCHER_PKG, ...manualPkgs]
}

export function buildKioskPayload(cfg: KioskConfig): Record<string, unknown> {
  const hasCategories = cfg.items.some((it) => it.type === 'category')
  const normalizedItems: KioskItem[] = cfg.items.map((it) =>
    it.type === 'category' ? it : { type: 'package', package: packageIdOf(it.package) },
  )
  const manualPkgs = manualPackagesOf(normalizedItems)
  const nextKiosk: Record<string, unknown> = {
    layout: layoutPayload(cfg),
  }
  if (cfg.mode === 'single') {
    const first = normalizedItems[0]
    if (!first) {
      nextKiosk['items'] = []
      nextKiosk['allowlist'] = []
    } else if (first.type === 'category') {
      nextKiosk['items'] = [first]
    } else {
      const pkg = packageIdOf(first.package)
      nextKiosk['items'] = [{ type: 'package', package: pkg }]
      nextKiosk['allowlist'] = [pkg]
    }
  } else if (hasCategories) {
    nextKiosk['items'] = normalizedItems
    if (manualPkgs.length > 0) {
      nextKiosk['allowlist'] = syncAllowlist(cfg.mode, manualPkgs)
    }
  } else {
    nextKiosk['allowlist'] = syncAllowlist(cfg.mode, manualPkgs)
    nextKiosk['items'] = normalizedItems
  }
  if (cfg.modelOverrides.length > 0) {
    nextKiosk['model_overrides'] = cfg.modelOverrides
  }
  const activeCats = new Set(
    normalizedItems
      .filter((it): it is { type: 'category'; category: KioskCategory } => it.type === 'category')
      .map((it) => it.category),
  )
  const activePkgTargets = new Set<string>([
    ...manualPkgs.filter((p) => p !== LAUNCHER_PKG),
    ...cfg.modelOverrides.filter((ov) => activeCats.has(ov.category)).map((ov) => ov.package),
  ])
  const validPrerequisites = cfg.prerequisites.filter((pr) =>
    pr.for_type === 'package'
      ? Boolean(pr.package && activePkgTargets.has(pr.package))
      : Boolean(pr.category && activeCats.has(pr.category)),
  )
  if (validPrerequisites.length > 0) {
    nextKiosk['prerequisites'] = validPrerequisites
  }
  return nextKiosk
}

export function KioskReviewPanel({
  groupName,
  deviceCount,
  draft,
  exitPinSet = false,
  busy,
  preflight,
  preflightLoading,
  preflightError,
  onRecheck,
  onConfirm,
  onCancel,
  className,
}: {
  groupName: string
  deviceCount: number
  draft: KioskConfig
  /** A PIN is saved, or one is typed but not yet saved; the warning is advice, never a block. */
  exitPinSet?: boolean
  busy: boolean
  preflight: ApiKioskPreflight | null
  preflightLoading: boolean
  preflightError: string
  onRecheck: () => void
  onConfirm: () => void
  onCancel: () => void
  className?: string
}) {
  const { t } = useTranslation()
  const previewAllow = (() => {
    const manual = manualPackagesOf(draft.items)
    const cats = draft.items.filter((it): it is { type: 'category'; category: KioskCategory } => it.type === 'category').map((it) => `category:${it.category}`)
    const pkgs = syncAllowlist(draft.mode, manual)
    return [...cats, ...pkgs]
  })()

  return (
    <div role="region" aria-label={t('kiosk.reviewTitle')} className={cx('rounded-card border border-graphite bg-surface p-4 sm:p-5', className)}>
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-[15px] font-semibold">{t('kiosk.reviewTitle')}</h2>
        <Badge tone="info">{t('kiosk.devicesN', { n: fmtNum(deviceCount) })}</Badge>
        <Button size="sm" className="ml-auto" disabled={preflightLoading || busy} onClick={onRecheck}>
          <RefreshCw className={cx('size-3.5', preflightLoading && 'animate-spin')} />{t('kiosk.preflightRecheck')}
        </Button>
      </div>
      <p className="mt-1 text-[13px] text-ink-2">{t('kiosk.reviewScope', { group: groupName, n: fmtNum(deviceCount) })}</p>
      {draft.mode === 'single' && previewAllow.length > 0 && !exitPinSet && (
        <p
          role="note"
          data-testid="kiosk-no-exit-pin-warn"
          className="mt-2 flex items-start gap-2 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[13px] text-safety-ink"
        >
          <AlertTriangle className="mt-0.5 size-4 shrink-0" aria-hidden />
          <span>{t('kiosk.noExitPinWarn')}</span>
        </p>
      )}
      <div className="mt-3 space-y-1 overflow-x-auto rounded-ctl border border-line bg-sunken p-3 font-mono text-[12px] text-ink-2">
        <div>items: {previewAllow.join(', ') || '[] (kiosk off)'}</div>
        <div>layout: mode={draft.mode}, columns={draft.columns}, tile={draft.tile}, wallpaper={draft.wallpaper}, title=&quot;{draft.headerTitle || '—'}&quot;, logo={String(draft.showLogo)}</div>
      </div>

      {preflightLoading && (
        <p className="mt-3 text-[13px] text-ink-3">{t('kiosk.preflightChecking')}</p>
      )}
      {!preflightLoading && preflightError && (
        <p role="alert" className="mt-3 rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2 text-[13px] text-danger">{preflightError}</p>
      )}
      {!preflightLoading && preflight && (
        <div className="mt-3 space-y-2.5">
          {preflight.publish_blocked_reason === 'no_capable_target_devices' && (
            <div role="note" className="flex items-start gap-2 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2.5 text-[13px] text-safety-ink">
              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
              <span>{t('kiosk.preflightNoCapableDevices')}</span>
            </div>
          )}
          {preflight.publish_blocked_reason === 'agent_upgrade_required' && (
            <div role="alert" className="flex items-start gap-2 rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2.5 text-[13px] text-danger">
              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
              <span>{t('kiosk.preflightAgentUpgradeRequired')}</span>
            </div>
          )}
          {preflight.publish_blocked_reason === 'kiosk_items_allowlist_mismatch' && (
            <div role="alert" className="flex items-start gap-2 rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2.5 text-[13px] text-danger">
              <AlertTriangle className="mt-0.5 size-4 shrink-0" />
              <span>{t('kiosk.preflightItemsMismatch')}</span>
            </div>
          )}
          {(preflight.publish_blocked_reason === 'release_not_approved' || preflight.publish_blocked_reason === 'release_not_launchable') && (() => {
            const blocked = formatPreflightBlocked(preflight.publish_blocked_reason, t)
            return (
              <div role="alert" className="flex flex-wrap items-center gap-2 rounded-ctl border border-danger/40 bg-danger-soft px-3 py-2.5 text-[13px] text-danger">
                <AlertTriangle className="size-4 shrink-0" />
                <span>{blocked.text}</span>
                {blocked.linkTo && blocked.linkLabel && (
                  <Link to={blocked.linkTo} className="ml-auto font-semibold underline underline-offset-2">{blocked.linkLabel} →</Link>
                )}
              </div>
            )
          })()}
          <div className="flex flex-wrap items-center gap-2 text-[13px]">
            <Badge tone={preflight.ready ? 'ok' : 'warn'}>
              {t('kiosk.preflightSummary', { ready: preflight.satisfied_count, total: preflight.target_device_count })}
            </Badge>
            {preflight.ready && <span className="text-ok">{t('kiosk.preflightReady')}</span>}
            {(preflight.pending_install_count ?? 0) > 0 && (
              <Badge tone="info">{t('kiosk.preflightPendingInstalls', { n: preflight.pending_install_count })}</Badge>
            )}
            {preflight.offline_cached_count > 0 && (
              <span className="text-[13px] text-ink-3">{t('kiosk.preflightOfflineCached', { n: preflight.offline_cached_count })}</span>
            )}
          </div>
          {preflight.planned_installs && preflight.planned_installs.length > 0 && (
            <div className="rounded-ctl border border-line bg-surface p-2.5">
              <MechLabel>{t('kiosk.plannedInstallsTitle')}</MechLabel>
              <ul className="mt-1.5 space-y-1 text-[13px]" aria-label={t('kiosk.plannedInstallsTitle')}>
                {preflight.planned_installs.map((pi, idx) => (
                  <li key={`${pi.device_id}:${pi.release_id}:${idx}`} className="flex flex-wrap items-center gap-2 font-mono text-[12px]">
                    <span className="font-sans font-medium text-ink">{pi.device_name}</span>
                    <span>{pi.package}</span>
                    <span className="text-ink-3">{pi.version_name || '—'} ({pi.version_code})</span>
                    <span className="text-ink-3">{(pi.size_bytes / 1_000_000).toFixed(1)} MB</span>
                    <span className="text-ink-3">sha256:{pi.sha256.slice(0, 12)}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {preflight.unmet_devices.length > 0 && (
            <ul className="divide-y divide-line rounded-ctl border border-line bg-sunken">
              {preflight.unmet_devices.map((dev) => (
                <li key={dev.device_id} className="space-y-1 px-3 py-2.5 text-[13px]">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="font-semibold text-ink">{dev.device_name}</span>
                    {(dev.manufacturer || dev.model) && (
                      <span className="text-ink-3">{[dev.manufacturer, dev.model].filter(Boolean).join(' ')}</span>
                    )}
                    {(dev.agent_version || dev.agent_version_code != null) && (
                      <span className="font-mono text-[12px] text-ink-3">
                        {[dev.agent_version ? `v${dev.agent_version}` : '', dev.agent_version_code != null ? `(${dev.agent_version_code})` : ''].filter(Boolean).join(' ')}
                      </span>
                    )}
                    <Badge tone={dev.connection_state === 'online' ? 'ok' : 'neutral'}>{dev.connection_state}</Badge>
                    {dev.reason !== 'unmet_requirements' && (
                      <Badge tone="danger">{t(`kiosk.preflightReason.${dev.reason}`, { defaultValue: dev.reason })}</Badge>
                    )}
                    <span className="ml-auto font-mono text-[12px] text-ink-3">
                      {dev.inventory_reported_at
                        ? t('kiosk.preflightReportedAt', { time: new Date(dev.inventory_reported_at).toLocaleString() })
                        : t('kiosk.preflightNoInventory')}
                    </span>
                  </div>
                  <div className="flex flex-wrap gap-1.5">
                    {dev.unmet_items.map((item, idx) => (
                      <span key={idx} className="inline-flex items-center gap-1 rounded-[4px] border border-danger/30 bg-danger-soft px-2 py-0.5 font-mono text-[12px] text-danger">
                        <span>{item.type === 'category' && item.category ? t(`kiosk.cat.${item.category}`) : item.package}</span>
                        {item.package && item.type === 'category' && <span>({item.package})</span>}
                        <span>· {t(`kiosk.preflightReason.${item.reason}`, { defaultValue: item.reason })}</span>
                      </span>
                    ))}
                  </div>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      <div className="mt-4 flex flex-wrap gap-2">
        <Button variant="primary" disabled={busy || preflightLoading || !preflight || !preflight.ready} onClick={onConfirm}>
          <Rocket className="size-4" />{t('kiosk.reviewConfirm')}
        </Button>
        <Button disabled={busy} onClick={onCancel}>{t('kiosk.cancelReview')}</Button>
      </div>
    </div>
  )
}

export function BuilderWorkspace({
  draft, set, setStrip, readOnly, tablet, setTablet, lang, setLang, tenantShort, allowCustomPkg, approvedReleases = [], modelOverridesSlot, exitSlot, advancedSlot, containerClassName,
}: {
  draft: KioskConfig
  set: <K extends keyof KioskConfig>(k: K, v: KioskConfig[K]) => void
  setStrip: (k: keyof KioskConfig['strip'], v: boolean) => void
  readOnly: boolean
  tablet: boolean
  setTablet: (v: boolean) => void
  lang: 'en' | 'id'
  setLang: (v: 'en' | 'id') => void
  tenantShort: string
  allowCustomPkg: boolean
  approvedReleases?: ApiAppRelease[]
  modelOverridesSlot?: ReactNode
  exitSlot: ReactNode
  advancedSlot?: ReactNode
  containerClassName?: string
}) {
  const { t } = useTranslation()
  const multiLocked = useLocked('kiosk_multi')
  // A multi-app launcher already in place stays as it is; apps can only be removed from it.
  const frozen = readOnly || (multiLocked && draft.mode === 'multi')
  return (
    <motion.div layout layoutRoot className={cx('grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto]', containerClassName ?? 'px-4 sm:px-6')}>
      <div className="min-w-0 space-y-4">
        <AppsEditor
          draft={draft}
          setItems={(items) => {
            if (multiLocked && draft.mode === 'multi' && draft.items.length === 0) set('mode', 'single')
            set('items', items)
          }}
          setPrerequisites={(next) => set('prerequisites', next)}
          approvedReleases={approvedReleases}
          readOnly={readOnly}
          allowCustomPkg={allowCustomPkg}
        />
        {modelOverridesSlot}
        {advancedSlot}
      </div>
      <div className="min-w-0 space-y-4">
        <Section title={t('kiosk.layout')}>
          <Field label={t('kiosk.mode')}>
            <Segmented label={t('kiosk.mode')} value={draft.mode} onChange={(v) => { if (!readOnly && !(multiLocked && v === 'multi')) set('mode', v) }}
              options={[{ value: 'multi', label: t('kiosk.multi') }, { value: 'single', label: t('kiosk.single') }]} />
            <EditionNotice feature="kiosk_multi" className="mt-2" />
            {draft.mode === 'single' && <Hint>{t('kiosk.singleHint')} {t('kiosk.singleNeedsOne')}</Hint>}
          </Field>
          {draft.mode === 'multi' && <>
            <Field label={t('kiosk.columns')}>
              <Segmented label={t('kiosk.columns')} value={String(draft.columns) as '2' | '3' | '4'}
                onChange={(v) => { if (!frozen) set('columns', Number(v) as 2 | 3 | 4) }}
                options={[{ value: '2', label: '2' }, { value: '3', label: '3' }, { value: '4', label: '4' }]} />
              <Hint>{t('kiosk.perPage')}</Hint>
            </Field>
            <Field label={t('kiosk.tileSize')}>
              <Segmented label={t('kiosk.tileSize')} value={draft.tile} onChange={(v) => { if (!frozen) set('tile', v) }}
                options={[{ value: 'm', label: t('kiosk.tile.m') }, { value: 'l', label: t('kiosk.tile.l') }]} />
              {draft.tile === 'l' && draft.columns > 2 && !tablet && <Hint warn>{t('kiosk.warnBig', { c: draft.columns })}</Hint>}
            </Field>
          </>}
        </Section>
        <Section title={t('kiosk.branding')}>
          <Toggle on={draft.showLogo} disabled={frozen} onChange={(v) => set('showLogo', v)} label={t('kiosk.showLogo')} />
          <Field label={t('kiosk.headerTitle')}>
            <input disabled={frozen} aria-label={t('kiosk.headerTitle')} value={draft.headerTitle} maxLength={28}
              onChange={(e) => set('headerTitle', e.target.value)}
              className="h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink disabled:opacity-60" />
          </Field>
          <Field label={t('kiosk.wallpaper')}>
            <div className="flex gap-2">
              {(['paper', 'graphite', 'blueprint'] as const).map((w) => (
                <button key={w} disabled={frozen} onClick={() => set('wallpaper', w)} aria-pressed={draft.wallpaper === w}
                  className={cx('flex flex-1 flex-col items-center gap-1.5 rounded-ctl border p-2 text-[13px] disabled:opacity-60', draft.wallpaper === w ? 'border-graphite ring-1 ring-graphite' : 'border-line hover:border-line-strong')}>
                  <span className={cx('h-9 w-full rounded-[3px] border border-line', w === 'graphite' ? 'bg-[#1F2328]' : 'bg-[#F6F5F2]', w === 'blueprint' && 'blueprint')} />
                  {t('kiosk.wp.' + w)}
                </button>
              ))}
            </div>
          </Field>
        </Section>
        <Section title={t('kiosk.statusStrip')}>
          <Toggle on={draft.strip.operator} disabled={frozen} onChange={(v) => setStrip('operator', v)} label={t('kiosk.showOperator')} />
          <Toggle on={draft.strip.endShift} disabled={frozen} onChange={(v) => setStrip('endShift', v)} label={t('kiosk.showEndShift')} />
          <Toggle on={draft.strip.battery} disabled={frozen} onChange={(v) => setStrip('battery', v)} label={t('kiosk.showBattery')} />
          <Toggle on={draft.strip.wifi} disabled={frozen} onChange={(v) => setStrip('wifi', v)} label={t('kiosk.showWifi')} />
          <Toggle on={draft.strip.clock} disabled={frozen} onChange={(v) => setStrip('clock', v)} label={t('kiosk.showClock')} />
        </Section>
        <Section title={t('kiosk.exit')}>
          <p className="text-[13px] text-ink-2">{t('kiosk.exitHow')}</p>
          {exitSlot}
        </Section>
      </div>

      {/* preview */}
      <div className="min-w-0 xl:sticky xl:top-4 xl:self-start">
        <Card className="p-4 sm:p-5">
          <div className="flex items-center gap-2">
            <MechLabel>{t('kiosk.preview')}</MechLabel>
            <span className="size-1.5 rounded-full bg-ok" style={{ animation: 'led-on 900ms linear 1' }} key={JSON.stringify(draft)} />
          </div>
          <div className="mt-3 flex flex-wrap gap-2">
            <Segmented label={t('kiosk.device')} value={tablet ? 'tab' : 'hh'} onChange={(v) => setTablet(v === 'tab')}
              options={[{ value: 'hh', label: <><Smartphone className="size-3.5" />{t('kiosk.handheld')}</> }, { value: 'tab', label: <><Tablet className="size-3.5" />{t('kiosk.tablet')}</> }]} />
            <Segmented label={t('kiosk.lang')} value={lang} onChange={setLang} options={[{ value: 'en', label: 'EN' }, { value: 'id', label: 'ID' }]} />
          </div>
          <div className="mt-5 overflow-x-auto pb-1">
            <KioskPreview cfg={draft} tablet={tablet} lang={lang} tenantShort={tenantShort} />
          </div>
          <Summary cfg={draft} lang={lang} />
          <p className="mt-2 text-center text-[13px] text-ink-3">{t('kiosk.previewNote')}</p>
        </Card>
      </div>
    </motion.div>
  )
}

function AppsEditor({ draft, setItems, setPrerequisites, approvedReleases, readOnly, allowCustomPkg }: {
  draft: KioskConfig
  setItems: (a: KioskItem[]) => void
  setPrerequisites: (p: ApiKioskPrerequisite[]) => void
  approvedReleases: ApiAppRelease[]
  readOnly: boolean
  allowCustomPkg: boolean
}) {
  const multiLocked = useLocked('kiosk_multi')
  const catalogLocked = useLocked('app_catalog')
  const { t, i18n } = useTranslation()
  const [pkgInput, setPkgInput] = useState('')
  const [pkgError, setPkgError] = useState('')
  const activeCats = new Set(
    draft.items.filter((it): it is { type: 'category'; category: KioskCategory } => it.type === 'category').map((it) => it.category),
  )
  const activePkgs = new Set(manualPackagesOf(draft.items))
  const availableCategories = KIOSK_CATEGORIES.filter((c) => !activeCats.has(c.id))
  // The built-in catalog is sample data: only the demo builder (no custom packages) offers it.
  const availableCatalog = allowCustomPkg ? [] : catalog.filter((a) => !draft.items.some((it) => it.type === 'package' && it.package === a.id) && !activePkgs.has(a.pkg))

  const overrideCounts = useMemo(() => {
    const counts: Partial<Record<KioskCategory, number>> = {}
    for (const ov of draft.modelOverrides) {
      counts[ov.category] = (counts[ov.category] ?? 0) + 1
    }
    return counts
  }, [draft.modelOverrides])

  const setItemPrerequisite = (item: KioskItem, releaseId: string) => {
    const isCat = item.type === 'category'
    const pkg = isCat ? '' : packageIdOf(item.package)
    const rest = draft.prerequisites.filter((pr) =>
      isCat ? !(pr.for_type === 'category' && pr.category === item.category) : !(pr.for_type === 'package' && pr.package === pkg),
    )
    if (releaseId && catalogLocked) return
    if (!releaseId) {
      setPrerequisites(rest)
      return
    }
    setPrerequisites([
      ...rest,
      isCat
        ? { for_type: 'category', category: item.category, release_id: releaseId }
        : { for_type: 'package', package: pkg, release_id: releaseId },
    ])
  }

  const singleAtLimit = (draft.mode === 'single' || multiLocked) && draft.items.length >= 1
  const addCustomPkg = () => {
    if (readOnly || singleAtLimit) return
    const p = pkgInput.trim()
    if (!PKG_RE.test(p)) { setPkgError(t('kiosk.addPkgInvalid')); return }
    if (!activePkgs.has(p)) setItems([...draft.items, { type: 'package', package: p }])
    setPkgInput('')
    setPkgError('')
  }
  const addFromRelease = (rel: ApiAppRelease) => {
    if (readOnly || catalogLocked) return
    if (!activePkgs.has(rel.package)) {
      if (singleAtLimit) return
      setItems([...draft.items, { type: 'package', package: rel.package }])
    }
    const rest = draft.prerequisites.filter((pr) => !(pr.for_type === 'package' && pr.package === rel.package))
    setPrerequisites([...rest, { for_type: 'package', package: rel.package, release_id: rel.id }])
  }

  return (
    <>
      <Section title={t('kiosk.apps')} aside={<span className="font-mono text-[12px] text-ink-3">{draft.items.length}</span>}>
        <p className="-mt-1 text-[13px] text-ink-3">{t('kiosk.appsHint')}</p>
        {draft.items.length === 0 ? (
          <div className="rounded-ctl border-2 border-dashed border-line-strong px-4 py-6 text-center text-[13px] text-ink-3">{t('kiosk.empty')}</div>
        ) : (
          <Reorder.Group axis="y" values={draft.items} onReorder={(v) => { if (!readOnly) setItems(v) }} className="space-y-1.5">
            {draft.items.map((item, i) => {
              const key = kioskItemKey(item)
              const overrides = item.type === 'category' ? (overrideCounts[item.category] ?? 0) : 0
              const bound = draft.prerequisites.find((pr) =>
                item.type === 'category'
                  ? pr.for_type === 'category' && pr.category === item.category
                  : pr.for_type === 'package' && pr.package === packageIdOf(item.package),
              )
              const matchingReleases = item.type === 'category'
                ? approvedReleases
                : approvedReleases.filter((r) => r.package === packageIdOf(item.package))
              return (
                <AppRow
                  key={key}
                  item={item}
                  index={i}
                  single={draft.mode === 'single'}
                  readOnly={readOnly}
                  overrideCount={overrides}
                  boundReleaseId={bound?.release_id ?? ''}
                  matchingReleases={matchingReleases}
                  onBindRelease={(releaseId) => setItemPrerequisite(item, releaseId)}
                  onRemove={() => {
                    if (readOnly) return
                    setItems(draft.items.filter((x) => kioskItemKey(x) !== key))
                    setItemPrerequisite(item, '')
                  }}
                />
              )
            })}
          </Reorder.Group>
        )}
        {allowCustomPkg && !readOnly && (
          <div className="pt-2">
            <div className="flex flex-wrap gap-2">
              <input disabled={singleAtLimit} value={pkgInput} onChange={(e) => { setPkgInput(e.target.value); setPkgError('') }} placeholder={t('kiosk.addPkgPlaceholder')}
                className="h-9 min-w-[180px] flex-1 rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[13px] outline-none focus:border-ink disabled:opacity-50" />
              <Button size="sm" disabled={singleAtLimit} onClick={addCustomPkg}><Plus className="size-4" />{t('kiosk.add')}</Button>
            </div>
            {pkgError && <p className="mt-1 text-[13px] text-danger">{pkgError}</p>}
          </div>
        )}
      </Section>

      <Section title={t('kiosk.available')} aside={<span className="font-mono text-[12px] text-ink-3">{availableCategories.length + availableCatalog.length}</span>}>
        <div className="space-y-3">
          <div>
            <MechLabel>{t('kiosk.categoriesTitle')}</MechLabel>
            <p className="mt-0.5 mb-2 text-[13px] text-ink-3">{t('kiosk.categoriesHint')}</p>
            <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
              <AnimatePresence initial={false}>
                {availableCategories.map((c) => (
                  <motion.button layout key={`cat:${c.id}`} disabled={readOnly || singleAtLimit} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick, ease: snap }}
                    onClick={() => setItems([...draft.items, { type: 'category', category: c.id }])}
                    className="group flex items-center gap-2.5 rounded-ctl border border-line bg-surface px-2.5 py-2 text-left hover:border-line-strong disabled:opacity-50">
                    <span className="flex size-7 items-center justify-center rounded-[6px] text-white" style={{ background: c.tone }}><c.icon className="size-3.5" /></span>
                    <span className="min-w-0 flex-1 truncate text-[13px] font-medium">{i18n.language === 'id' ? c.nameId : c.name}</span>
                    <Plus className="size-4 text-ink-3 group-hover:text-ink" />
                  </motion.button>
                ))}
              </AnimatePresence>
            </div>
          </div>

          {allowCustomPkg && (
            <div className="border-t border-line pt-3">
              <MechLabel>{t('kiosk.approvedReleasesTitle')}</MechLabel>
              <p className="mt-0.5 mb-2 text-[13px] text-ink-3">{t('kiosk.approvedReleasesHint')}</p>
              <EditionNotice feature="app_catalog" className="mb-2" />
              {approvedReleases.length === 0 ? (
                <p className="text-[13px] text-ink-3">{t('kiosk.approvedReleasesEmpty')}</p>
              ) : (
                <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                  {approvedReleases.map((rel) => {
                    const bound = draft.prerequisites.some((pr) => pr.release_id === rel.id)
                    return (
                      <button
                        key={rel.id}
                        type="button"
                        disabled={readOnly || catalogLocked || (!activePkgs.has(rel.package) && singleAtLimit)}
                        onClick={() => addFromRelease(rel)}
                        className="group flex items-center gap-2 rounded-ctl border border-line bg-surface px-2.5 py-2 text-left hover:border-line-strong disabled:opacity-50"
                      >
                        <span className="min-w-0 flex-1">
                          <span className="block truncate font-mono text-[12px] font-medium text-ink">{rel.package}</span>
                          <span className="block truncate font-mono text-[12px] text-ink-3">
                            {rel.version_name || '—'} ({rel.version_code}){rel.min_sdk != null ? ` · SDK ${rel.min_sdk}+` : ''}
                          </span>
                        </span>
                        {bound ? <Badge tone="ok">{t('kiosk.prereqBoundBadge')}</Badge> : <Plus className="size-4 text-ink-3 group-hover:text-ink" />}
                      </button>
                    )
                  })}
                </div>
              )}
            </div>
          )}

          {!allowCustomPkg && <div className="border-t border-line pt-3">
            <MechLabel>{t('kiosk.catalogTitle')}</MechLabel>
            <div className="mt-2 grid grid-cols-1 gap-1.5 sm:grid-cols-2">
              <AnimatePresence initial={false}>
                {availableCatalog.map((a) => (
                  <motion.button layout key={a.id} disabled={readOnly || singleAtLimit} initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick, ease: snap }}
                    onClick={() => setItems([...draft.items, { type: 'package', package: a.id }])}
                    className="group flex items-center gap-2.5 rounded-ctl border border-line bg-surface px-2.5 py-2 text-left hover:border-line-strong disabled:opacity-50">
                    <span className="flex size-7 items-center justify-center rounded-[6px] text-white" style={{ background: a.tone }}><a.icon className="size-3.5" /></span>
                    <span className="min-w-0 flex-1 truncate text-[13px] font-medium">{i18n.language === 'id' ? a.nameId : a.name}</span>
                    <Plus className="size-4 text-ink-3 group-hover:text-ink" />
                  </motion.button>
                ))}
              </AnimatePresence>
            </div>
          </div>}
        </div>
      </Section>
    </>
  )
}

export function ModelOverridesSection({
  draft, setOverrides, groupModels, appsByDevice, onLoadApps, readOnly,
}: {
  draft: KioskConfig
  setOverrides: (next: ApiKioskModelOverride[]) => void
  groupModels: DeviceModelGroup[]
  appsByDevice: Record<string, ApiDeviceApp[]>
  onLoadApps: (deviceId: string) => Promise<void>
  readOnly: boolean
}) {
  const { t, i18n } = useTranslation()
  const [customDraft, setCustomDraft] = useState<Record<string, string>>({})
  const [customError, setCustomError] = useState<Record<string, string>>({})

  const activeCategories = draft.items
    .filter((it): it is { type: 'category'; category: KioskCategory } => it.type === 'category')
    .map((it) => it.category)

  const allModels = useMemo(() => {
    const map = new Map<string, DeviceModelGroup>()
    for (const gm of groupModels) map.set(gm.key, gm)
    for (const ov of draft.modelOverrides) {
      const k = modelKey(ov.manufacturer, ov.model)
      if (!map.has(k)) {
        map.set(k, { key: k, manufacturer: ov.manufacturer, model: ov.model, sampleDeviceId: '', deviceCount: 0, inGroup: false })
      }
    }
    return Array.from(map.values())
  }, [groupModels, draft.modelOverrides])

  useEffect(() => {
    if (activeCategories.length === 0) return
    for (const m of groupModels) {
      if (m.sampleDeviceId && !appsByDevice[m.sampleDeviceId]) {
        void onLoadApps(m.sampleDeviceId)
      }
    }
  }, [activeCategories.length, appsByDevice, groupModels, onLoadApps])

  if (activeCategories.length === 0 && draft.modelOverrides.length === 0) {
    return null
  }

  const upsertOverride = (mfr: string, model: string, category: KioskCategory, pkg: string) => {
    const targetKey = modelKey(mfr, model)
    const filtered = draft.modelOverrides.filter(
      (ov) => !(modelKey(ov.manufacturer, ov.model) === targetKey && ov.category === category),
    )
    if (!pkg) {
      setOverrides(filtered)
      return
    }
    setOverrides([...filtered, { manufacturer: mfr, model, category, package: pkg }])
  }

  return (
    <Section title={t('kiosk.overridesTitle')} aside={<span className="font-mono text-[12px] text-ink-3">{draft.modelOverrides.length}</span>}>
      <p className="-mt-1 text-[13px] text-ink-3">{t('kiosk.overridesHint')}</p>
      {allModels.length === 0 ? (
        <p className="text-[13px] text-ink-3">{t('kiosk.overridesNoModels')}</p>
      ) : (
        <div className="space-y-3">
          {allModels.map((m) => {
            const catsForModel = Array.from(new Set([
              ...activeCategories,
              ...draft.modelOverrides.filter((ov) => modelKey(ov.manufacturer, ov.model) === m.key).map((ov) => ov.category),
            ]))
            const suggestions = m.sampleDeviceId ? (appsByDevice[m.sampleDeviceId] ?? []) : []
            return (
              <div key={m.key} className="space-y-2 rounded-ctl border border-line bg-sunken p-3">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-[13px] font-semibold text-ink">{m.manufacturer} {m.model}</span>
                  {m.inGroup ? (
                    <Badge>{t('kiosk.devicesN', { n: fmtNum(m.deviceCount) })}</Badge>
                  ) : (
                    <Badge tone="warn">{t('kiosk.overrideUnknownModel')}</Badge>
                  )}
                </div>
                {catsForModel.map((cat) => {
                  const existing = draft.modelOverrides.find(
                    (ov) => modelKey(ov.manufacturer, ov.model) === m.key && ov.category === cat,
                  )
                  const cellKey = `${m.key}::${cat}`
                  const isCustomMode = customDraft[cellKey] !== undefined
                  const currentPkg = existing?.package ?? ''
                  const sortedApps = [...suggestions].sort((a, b) => {
                    const aHit = a.categories?.includes(cat) ? 0 : 1
                    const bHit = b.categories?.includes(cat) ? 0 : 1
                    return aHit - bHit || (a.label || a.package).localeCompare(b.label || b.package)
                  })
                  const currentInSuggestions = currentPkg !== '' && sortedApps.some((a) => a.package === currentPkg)
                  const selectVal = isCustomMode ? '__custom__' : currentPkg

                  return (
                    <div key={cat} className="flex flex-wrap items-center gap-2 text-[13px]">
                      <span className="w-24 shrink-0 font-medium text-ink-2">
                        {i18n.language === 'id' ? categoryById[cat].nameId : categoryById[cat].name}
                      </span>
                      <select
                        aria-label={`${m.manufacturer} ${m.model} ${cat}`}
                        disabled={readOnly}
                        value={selectVal}
                        onChange={(e) => {
                          const v = e.target.value
                          setCustomError((p) => ({ ...p, [cellKey]: '' }))
                          if (v === '__custom__') {
                            setCustomDraft((p) => ({ ...p, [cellKey]: currentPkg }))
                            return
                          }
                          setCustomDraft((p) => {
                            const next = { ...p }
                            delete next[cellKey]
                            return next
                          })
                          upsertOverride(m.manufacturer, m.model, cat, v)
                        }}
                        className="h-8 min-w-[160px] flex-1 rounded-ctl border border-line-strong bg-surface px-2 font-mono text-[12px]"
                      >
                        <option value="">{t('kiosk.overrideUseDefault')}</option>
                        {currentPkg && !currentInSuggestions && (
                          <option value={currentPkg}>{currentPkg}</option>
                        )}
                        {sortedApps.map((app) => (
                          <option key={app.package} value={app.package}>
                            {app.label ? `${app.label} (${app.package})` : app.package}
                          </option>
                        ))}
                        <option value="__custom__">{t('kiosk.overrideCustomOption')}</option>
                      </select>
                      {isCustomMode && !readOnly && (
                        <div className="flex w-full items-center gap-1.5 sm:pl-26">
                          <input
                            aria-label={`${m.manufacturer} ${m.model} ${cat} package`}
                            value={customDraft[cellKey] ?? ''}
                            onChange={(e) => {
                              setCustomDraft((p) => ({ ...p, [cellKey]: e.target.value }))
                              setCustomError((p) => ({ ...p, [cellKey]: '' }))
                            }}
                            placeholder={t('kiosk.addPkgPlaceholder')}
                            className="h-8 min-w-0 flex-1 rounded-ctl border border-line-strong bg-surface px-2 font-mono text-[12px]"
                          />
                          <Button
                            size="sm"
                            onClick={() => {
                              const pkg = (customDraft[cellKey] ?? '').trim()
                              if (!PKG_RE.test(pkg) || PROTECTED_OVERRIDE_PKGS.has(pkg)) {
                                setCustomError((p) => ({ ...p, [cellKey]: t('kiosk.overridePkgInvalid') }))
                                return
                              }
                              upsertOverride(m.manufacturer, m.model, cat, pkg)
                              setCustomDraft((p) => {
                                const next = { ...p }
                                delete next[cellKey]
                                return next
                              })
                            }}
                          >
                            {t('kiosk.add')}
                          </Button>
                        </div>
                      )}
                      {customError[cellKey] && <p className="w-full text-[13px] text-danger sm:pl-26">{customError[cellKey]}</p>}
                    </div>
                  )
                })}
              </div>
            )
          })}
        </div>
      )}
    </Section>
  )
}

function AppRow({
  item, index, single, readOnly, overrideCount, boundReleaseId, matchingReleases, onBindRelease, onRemove,
}: {
  item: KioskItem
  index: number
  single: boolean
  readOnly: boolean
  overrideCount: number
  boundReleaseId: string
  matchingReleases: ApiAppRelease[]
  onBindRelease: (releaseId: string) => void
  onRemove: () => void
}) {
  const { t, i18n } = useTranslation()
  const controls = useDragControls()
  const tile = resolveKioskTile(item)
  const name = i18n.language === 'id' ? tile.nameId : tile.name
  const dim = single && index > 0
  return (
    <Reorder.Item value={item} dragListener={false} dragControls={controls} transition={{ duration: dur.base, ease: snap }}
      whileDrag={{ scale: 1.015, boxShadow: '0 10px 24px rgba(0,0,0,.14)' }}
      className={cx('relative flex flex-wrap items-center gap-2.5 rounded-ctl border border-line bg-surface py-1.5 pr-2 pl-1 select-none', dim && 'opacity-45')}>
      <button aria-label="Drag to reorder" disabled={readOnly} onPointerDown={(e) => { if (!readOnly) controls.start(e) }}
        className="flex h-8 w-6 cursor-grab touch-none items-center justify-center text-ink-3 hover:text-ink active:cursor-grabbing disabled:opacity-40"><GripVertical className="size-4" /></button>
      <span className="w-4 text-right font-mono text-[12px] text-ink-3">{index + 1}</span>
      <span className="flex size-8 items-center justify-center rounded-[7px] text-white" style={{ background: tile.tone }}><tile.icon className="size-4" /></span>
      <span className="min-w-0 flex-1">
        <span className="flex flex-wrap items-center gap-1.5">
          <span className="truncate text-[14px] font-medium">{name}</span>
          {tile.isCategory && <Badge tone="info">{t('kiosk.categoryBadge')}</Badge>}
          {overrideCount > 0 && <Badge tone="warn">{t('kiosk.overrideCount', { n: overrideCount })}</Badge>}
          {boundReleaseId && <Badge tone="ok">{t('kiosk.prereqBoundBadge')}</Badge>}
        </span>
        <span className="block truncate font-mono text-[12px] text-ink-3">{tile.subtitle}</span>
      </span>
      {single && index === 0 && <Badge tone="info"><Lock className="size-3" />{t('kiosk.single')}</Badge>}
      {!readOnly && <button aria-label={t('kiosk.remove')} onClick={onRemove} className="flex size-8 items-center justify-center rounded-ctl text-ink-3 hover:bg-sunken hover:text-danger"><X className="size-4" /></button>}
      {!readOnly && (matchingReleases.length > 0 || boundReleaseId !== '') && (
        <div className="flex w-full flex-wrap items-center gap-2 pr-2 pb-1 pl-9">
          <span className="text-[12px] text-ink-3">{t('kiosk.prereqLabel')}:</span>
          <select
            aria-label={t('kiosk.prereqSelectFor', { target: tile.subtitle })}
            value={boundReleaseId}
            onChange={(e) => onBindRelease(e.target.value)}
            className="h-7 min-w-0 flex-1 rounded-ctl border border-line-strong bg-sunken px-2 font-mono text-[12px] text-ink outline-none focus:border-ink"
          >
            <option value="">{t('kiosk.prereqNone')}</option>
            {matchingReleases.map((r) => (
              <option key={r.id} value={r.id}>
                {r.package} · {r.version_name || '—'} ({r.version_code})
              </option>
            ))}
          </select>
        </div>
      )}
    </Reorder.Item>
  )
}

export function Section({ title, aside, children }: { title: string; aside?: ReactNode; children: ReactNode }) {
  return (
    <Card className="p-4 sm:p-5">
      <div className="mb-3 flex items-center"><h2 className="text-[15px] font-semibold">{title}</h2><span className="ml-auto">{aside}</span></div>
      <div className="space-y-3.5">{children}</div>
    </Card>
  )
}

export function Field({ label, children }: { label: string; children: ReactNode }) {
  return <div className="flex flex-col gap-1.5"><MechLabel>{label}</MechLabel>{children}</div>
}

function Hint({ children, warn }: { children: ReactNode; warn?: boolean }) {
  return <p className={cx('flex items-start gap-1.5 text-[13px]', warn ? 'text-safety-ink' : 'text-ink-3')}><Info className="mt-[2px] size-3.5 shrink-0" />{children}</p>
}

function Toggle({ on, disabled, onChange, label }: { on: boolean; disabled?: boolean; onChange: (v: boolean) => void; label: string }) {
  return (
    <button role="switch" aria-checked={on} disabled={disabled} onClick={() => onChange(!on)} className="flex w-full items-center gap-3 text-left text-[14px] disabled:opacity-60">
      <span className={cx('relative h-[22px] w-10 shrink-0 rounded-full border transition-colors duration-[160ms]', on ? 'border-graphite bg-graphite' : 'border-line-strong bg-sunken')}>
        <motion.span className={cx('absolute top-[2px] size-4 rounded-full', on ? 'bg-safety' : 'border border-line-strong bg-surface')} animate={{ left: on ? 20 : 2 }} transition={{ duration: dur.quick, ease: snap }} />
      </span>
      {label}
    </button>
  )
}

export function PinRow() {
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
  const firstTile = cfg.items[0] ? resolveKioskTile(cfg.items[0]) : null
  const first = firstTile ? (lang === 'id' ? firstTile.nameId : firstTile.name) : '—'
  const items = useMemo(() => [
    cfg.mode === 'single' ? t('kiosk.summarySingle', { app: first }) : t('kiosk.summaryApps', { n: cfg.items.length }),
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
