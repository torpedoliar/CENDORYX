import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Segmented, cx } from '../../components/ui'
import { deriveExitPin, validExitPin, type ExitPinVerifier } from '../../lib/exitPin'
import { formatUserError } from '../../lib/errors'
import { syncKioskItemsFromAllowlist } from './inventoryAppChange'
import { EditionNotice, RemovableDomains, useLocked } from '../../components/EditionNotice'

/**
 * Structured editor for the rule schema (ADR 0041/0048). Every supported rule edits as a
 * form control; keys this editor does not know are preserved untouched and flagged, so a
 * draft written by an API client can never be silently dropped by a save from the UI.
 * The server stays the validator: a bad payload still comes back as a 400 naming the rule.
 */
export const KNOWN_RULES = [
  'apps', 'auto_time', 'bluetooth', 'camera', 'developer_options', 'factory_reset',
  'install', 'kiosk', 'location', 'password', 'screen_capture', 'status_bar', 'usb',
  'web_filter',
] as const
export type KnownRule = (typeof KNOWN_RULES)[number]

/** Flag rules and the single boolean knob each of them owns. */
export const FLAG_FIELD: Record<string, string> = {
  auto_time: 'required',
  bluetooth: 'blocked',
  camera: 'disabled',
  developer_options: 'blocked',
  factory_reset: 'blocked',
  install: 'unknown_sources_blocked',
  screen_capture: 'blocked',
  status_bar: 'disabled',
  usb: 'blocked',
}

type Rules = Record<string, unknown>

export function unknownRuleKeys(rules: Rules): string[] {
  return Object.keys(rules).filter((k) => !(KNOWN_RULES as readonly string[]).includes(k))
}

export function without(rules: Rules, key: string): Rules {
  const next = { ...rules }
  delete next[key]
  return next
}

/** Three states per flag rule: absent (device default), knob true, knob false. */
export type Tri = 'absent' | 'yes' | 'no'

export function triOf(rules: Rules, key: string, field: string): Tri {
  const obj = rules[key]
  if (obj == null || typeof obj !== 'object') return 'absent'
  const v = (obj as Record<string, unknown>)[field]
  if (v === true) return 'yes'
  if (v === false) return 'no'
  return 'absent'
}

export function RuleEditor({ rules, onChange }: { rules: Rules; onChange: (next: Rules) => void }) {
  const { t } = useTranslation()
  const setFlag = (key: string, field: string, v: Tri) => {
    if (v === 'absent') onChange(without(rules, key))
    else onChange({ ...rules, [key]: { [field]: v === 'yes' } })
  }
  const flagRules = Object.keys(FLAG_FIELD)
  return (
    <div className="divide-y divide-line">
      {flagRules.map((key) => (
        <RuleRow key={key} label={t(`pol.live.rule.r_${key}`)}>
          <Segmented
            label={t(`pol.live.rule.r_${key}`)}
            value={triOf(rules, key, FLAG_FIELD[key]!)}
            onChange={(v) => setFlag(key, FLAG_FIELD[key]!, v as Tri)}
            options={[
              { value: 'absent', label: t('pol.live.rule.default') },
              { value: 'yes', label: t(`pol.live.rule.r_${key}_yes`) },
              { value: 'no', label: t(`pol.live.rule.r_${key}_no`) },
            ]}
          />
        </RuleRow>
      ))}
      <RuleRow label={t('pol.live.rule.r_password')}>
        <PasswordEditor rules={rules} onChange={onChange} />
      </RuleRow>
      <RuleRow label={t('pol.live.rule.r_kiosk')}>
        <KioskEditor rules={rules} onChange={onChange} />
      </RuleRow>
      <RuleRow label={t('pol.live.rule.r_apps')}>
        <AppsEditor rules={rules} onChange={onChange} />
      </RuleRow>
      <RuleRow label={t('pol.live.rule.r_location')}>
        <LocationEditor rules={rules} onChange={onChange} />
      </RuleRow>
      <RuleRow label={t('pol.live.rule.r_web_filter')}>
        <WebFilterEditor rules={rules} onChange={onChange} />
      </RuleRow>
    </div>
  )
}

export function RuleRow({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex min-h-[52px] flex-wrap items-center justify-between gap-3 py-2.5">
      <div className="text-[14px]">{label}</div>
      {children}
    </div>
  )
}

const QUALITIES = ['none', 'something', 'numeric', 'alphabetic', 'alphanumeric', 'complex']

export function PasswordEditor({ rules, onChange, readOnly = false }: { rules: Rules; onChange: (next: Rules) => void; readOnly?: boolean }) {
  const { t } = useTranslation()
  const obj = (rules['password'] ?? null) as Record<string, unknown> | null
  const quality = obj != null && typeof obj === 'object' ? (obj['quality'] as string | undefined) : undefined
  const len = obj != null && typeof obj === 'object' ? (obj['min_length'] as number | undefined) : undefined
  const put = (q: string | undefined, l: number | undefined) => {
    if (readOnly) return
    if (q == null) { onChange(without(rules, 'password')); return }
    const next: Record<string, unknown> = { quality: q }
    if (q !== 'none' && l != null && l >= 1) next['min_length'] = l
    onChange({ ...rules, password: next })
  }
  if (quality == null) {
    return (
      <Segmented disabled={readOnly} label={t('pol.live.rule.r_password')} value="absent" onChange={(v) => { if (v !== 'absent') put('numeric', undefined) }}
        options={[
          { value: 'absent', label: t('pol.live.rule.default') },
          { value: 'on', label: t('pol.live.rule.passwordOn') },
        ]} />
    )
  }
  return (
    <span className="flex flex-wrap items-center gap-2">
      <select disabled={readOnly} aria-label={t('pol.live.rule.passwordQuality')} value={quality} onChange={(e) => put(e.target.value, len)} className="h-10 rounded-ctl border border-line-strong bg-surface px-3 text-[14px] disabled:opacity-60">
        {QUALITIES.map((q) => <option key={q} value={q}>{t('pol.live.quality.' + q)}</option>)}
      </select>
      <input aria-label={t('pol.live.rule.passwordLength')} type="number" min={1} max={64} value={len ?? ''} disabled={readOnly || quality === 'none'}
        onChange={(e) => { const n = e.target.value === '' ? undefined : Number(e.target.value); put(quality, n) }}
        className={cx('h-9 w-20 rounded-ctl border border-line-strong bg-surface px-3 text-[14px] outline-none focus:border-ink', (readOnly || quality === 'none') && 'opacity-40')} />
      {!readOnly && <button onClick={() => put(undefined, undefined)} className="h-10 rounded-ctl border border-line px-3 text-[13px] text-ink-3 hover:text-ink">{t('pol.live.rule.remove')}</button>}
    </span>
  )
}

/** App blocklist: one package per line; the agent suspends them (they stay installed). */
function AppsEditor({ rules, onChange }: { rules: Rules; onChange: (next: Rules) => void }) {
  const { t } = useTranslation()
  const obj = (rules['apps'] ?? null) as Record<string, unknown> | null
  const list = obj != null && typeof obj === 'object' && Array.isArray(obj['blocked']) ? (obj['blocked'] as unknown[]) : null
  if (list == null) {
    return (
      <Segmented label={t('pol.live.rule.r_apps')} value="absent" onChange={(v) => { if (v !== 'absent') onChange({ ...rules, apps: { blocked: [] } }) }}
        options={[
          { value: 'absent', label: t('pol.live.rule.default') },
          { value: 'on', label: t('pol.live.rule.appsOn') },
        ]} />
    )
  }
  const text = list.filter((x): x is string => typeof x === 'string').join('\n')
  return (
    <span className="flex flex-col items-stretch gap-1">
      <textarea aria-label={t('pol.live.rule.appsPackages')} value={text} rows={3} spellCheck={false}
        onChange={(e) => {
          const pkgs = e.target.value.split('\n').map((s) => s.trim()).filter((s) => s !== '')
          onChange({ ...rules, apps: { blocked: pkgs } })
        }}
        className="w-64 rounded-ctl border border-line-strong bg-surface px-3 py-2 font-mono text-[12px] outline-none focus:border-ink" />
      <span className="flex items-center gap-2 text-[11px] text-ink-3">
        {t('pol.live.rule.appsHint')}
        <button onClick={() => onChange(without(rules, 'apps'))} className="text-[12px] text-ink-3 underline hover:text-ink">{t('pol.live.rule.remove')}</button>
      </span>
    </span>
  )
}

function KioskEditor({ rules, onChange }: { rules: Rules; onChange: (next: Rules) => void }) {
  const { t } = useTranslation()
  const obj = (rules['kiosk'] ?? null) as Record<string, unknown> | null
  const hasAllowlist = obj != null && typeof obj === 'object' && Array.isArray(obj['allowlist'])
  const itemsList = obj != null && typeof obj === 'object' && Array.isArray(obj['items']) ? (obj['items'] as unknown[]) : null
  if (!hasAllowlist && itemsList == null) {
    return (
      <Segmented label={t('pol.live.rule.r_kiosk')} value="absent" onChange={(v) => { if (v !== 'absent') onChange({ ...rules, kiosk: { allowlist: [] } }) }}
        options={[
          { value: 'absent', label: t('pol.live.rule.default') },
          { value: 'on', label: t('pol.live.rule.kioskOn') },
        ]} />
    )
  }
  const list = hasAllowlist ? (obj!['allowlist'] as unknown[]) : []
  const text = list.filter((x): x is string => typeof x === 'string').join('\n')
  const exitPin = obj != null && typeof obj === 'object' ? obj['exit_pin'] : undefined
  const put = (next: Record<string, unknown>) => onChange({ ...rules, kiosk: next })
  return (
    <span className="flex flex-col items-stretch gap-1">
      <textarea aria-label={t('pol.live.rule.kioskPackages')} value={text} rows={3} spellCheck={false}
        onChange={(e) => {
          const pkgs = e.target.value.split('\n').map((s) => s.trim()).filter((s) => s !== '')
          if (itemsList != null) {
            const nextItems = syncKioskItemsFromAllowlist(itemsList, pkgs)
            const hasCategories = nextItems.some((it) => typeof it === 'object' && it != null && (it as { type?: unknown }).type === 'category')
            const nextObj: Record<string, unknown> = { ...obj, items: nextItems }
            if (hasCategories && pkgs.length === 0) {
              delete nextObj['allowlist']
            } else {
              nextObj['allowlist'] = pkgs
            }
            put(nextObj)
          } else {
            put({ ...obj, allowlist: pkgs })
          }
        }}
        className="w-64 rounded-ctl border border-line-strong bg-surface px-3 py-2 font-mono text-[12px] outline-none focus:border-ink" />
      {itemsList != null && itemsList.length > 0 && (
        <span className="text-[11px] text-ink-3">{t('pol.live.rule.kioskItemsPreserved', { n: itemsList.length })}</span>
      )}
      <span className="flex items-center gap-2 text-[11px] text-ink-3">
        {t('pol.live.rule.kioskEmpty')}
        <button onClick={() => onChange(without(rules, 'kiosk'))} className="text-[12px] text-ink-3 underline hover:text-ink">{t('pol.live.rule.remove')}</button>
      </span>
      <ExitPinControl
        set={exitPin != null}
        onSet={(v) => put({ ...obj, exit_pin: v })}
        onClear={() => {
          const next = { ...obj }
          delete next['exit_pin']
          put(next)
        }}
      />
    </span>
  )
}

/**
 * Kiosk exit PIN (ADR 0055): the admin types a 4–8 digit PIN; only its PBKDF2 verifier is
 * stored in the policy. The PIN itself is never shown again — it can only be replaced.
 */
export function ExitPinControl({ set, onSet, onClear, readOnly = false }: { set: boolean; onSet: (v: ExitPinVerifier) => void; onClear: () => void; readOnly?: boolean }) {
  const { t } = useTranslation()
  const [pin, setPin] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const save = async () => {
    if (readOnly) return
    if (!validExitPin(pin)) { setError(t('pol.live.rule.exitPinInvalid')); return }
    setBusy(true)
    setError('')
    try {
      onSet(await deriveExitPin(pin))
      setPin('')
    } catch (e) {
      setError(formatUserError(e, t))
    } finally {
      setBusy(false)
    }
  }
  return (
    <span className="mt-1 flex flex-col gap-1 border-t border-line pt-2">
      <span className="flex items-center gap-2 text-[12px]">
        <span className="label-mech">{t('pol.live.rule.exitPin')}</span>
        <span className="text-ink-2">{set ? t('pol.live.rule.exitPinSet') : t('pol.live.rule.exitPinNone')}</span>
        {set && !readOnly && <button onClick={onClear} className="text-[12px] text-ink-3 underline hover:text-ink">{t('pol.live.rule.remove')}</button>}
      </span>
      <span className="flex items-center gap-2">
        <input aria-label={t('pol.live.rule.exitPin')} type="password" inputMode="numeric" autoComplete="new-password" maxLength={8}
          disabled={readOnly}
          value={pin} onChange={(e) => setPin(e.target.value.replace(/\D/g, ''))}
          className="h-9 w-32 rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[14px] outline-none focus:border-ink disabled:opacity-50" />
        <button onClick={() => void save()} disabled={readOnly || busy || pin === ''} className="h-10 rounded-ctl border border-line px-3 text-[13px] hover:border-ink disabled:opacity-40">
          {set ? t('pol.live.rule.exitPinReplace') : t('pol.live.rule.exitPinSave')}
        </button>
      </span>
      <span className="text-[11px] text-ink-3">{t('pol.live.rule.exitPinHint')}</span>
      {error && <span role="alert" className="text-[12px] text-danger">{error}</span>}
    </span>
  )
}

/**
 * Location collection (T10): a plain opt-in. The schema only carries `mode`, and an absent
 * rule resets the permission to denied, so two states cover the contract honestly.
 */
export function LocationEditor({ rules, onChange, readOnly = false }: { rules: Rules; onChange: (next: Rules) => void; readOnly?: boolean }) {
  const { t } = useTranslation()
  const obj = (rules['location'] ?? null) as Record<string, unknown> | null
  const mode = obj != null && typeof obj === 'object' ? (obj['mode'] as string | undefined) : undefined
  // Tracking already on may be turned off; turning it on needs the edition that has it.
  const locked = useLocked('location') && mode !== 'on'
  readOnly = readOnly || locked
  if (locked) return <EditionNotice feature="location" />
  if (mode == null) {
    return (
      <Segmented disabled={readOnly} label={t('pol.live.rule.r_location')} value="absent" onChange={(v) => { if (!readOnly && v !== 'absent') onChange({ ...rules, location: { mode: 'on' } }) }}
        options={[
          { value: 'absent', label: t('pol.live.rule.default') },
          { value: 'on', label: t('pol.live.rule.locationOn') },
        ]} />
    )
  }
  return (
    <span className="flex items-center gap-2">
      <Segmented disabled={readOnly} label={t('pol.live.rule.r_location')} value={mode} onChange={(v) => { if (!readOnly) onChange({ ...rules, location: { mode: v } }) }}
        options={[{ value: 'on', label: t('pol.live.rule.locationOn') }, { value: 'off', label: t('pol.live.rule.locationOff') }]} />
      {!readOnly && <button onClick={() => onChange(without(rules, 'location'))} className="h-10 rounded-ctl border border-line px-3 text-[13px] text-ink-3 hover:text-ink">{t('pol.live.rule.remove')}</button>}
    </span>
  )
}

/** Accept what an operator pastes: drop a scheme and any path, then lower-case. */
function cleanDomain(raw: string): string {
  return raw.trim().toLowerCase().replace(/^https?:\/\//, '').replace(/\/.*$/, '')
}

function parseDomains(raw: string): string[] {
  return raw.split('\n').map(cleanDomain).filter((s) => s !== '')
}

/** Keeps raw textarea input intact while typing newlines or schemes, syncing normalized domains. */
function DomainListInput({ domains, onChange }: { domains: string[]; onChange: (next: string[]) => void }) {
  const { t } = useTranslation()
  const canonical = domains.join('\n')
  const [raw, setRaw] = useState(canonical)

  useEffect(() => {
    setRaw((prev) => (parseDomains(prev).join('\n') === canonical ? prev : canonical))
  }, [canonical])

  return (
    <textarea
      aria-label={t('pol.live.rule.webDomains')}
      value={raw}
      rows={3}
      spellCheck={false}
      placeholder={'example.com\ncorp.example.com'}
      onChange={(e) => {
        const nextRaw = e.target.value
        setRaw(nextRaw)
        onChange(parseDomains(nextRaw))
      }}
      onBlur={() => {
        if (raw !== canonical) setRaw(canonical)
      }}
      className="w-64 rounded-ctl border border-line-strong bg-surface px-3 py-2 font-mono text-[12px] outline-none focus:border-ink"
    />
  )
}

/**
 * Web filter (T12): the VpnService enforces the list, so the editor only shapes the rule.
 * The server validates every domain and rejects wildcards/schemes/ports; nothing is silently
 * dropped here beyond the cosmetic normalisation above.
 */
function WebFilterEditor({ rules, onChange }: { rules: Rules; onChange: (next: Rules) => void }) {
  const { t } = useTranslation()
  const obj = (rules['web_filter'] ?? null) as Record<string, unknown> | null
  const mode = obj != null && typeof obj === 'object' ? (obj['mode'] as string | undefined) : undefined
  const domains = obj != null && typeof obj === 'object' && Array.isArray(obj['domains'])
    ? (obj['domains'] as unknown[]).filter((x): x is string => typeof x === 'string')
    : []
  const locked = useLocked('web_filter')
  if (mode == null || mode === 'off') {
    if (locked) return <EditionNotice feature="web_filter" />
    return (
      <Segmented label={t('pol.live.rule.r_web_filter')} value="absent" onChange={(v) => { if (v !== 'absent') onChange({ ...rules, web_filter: { mode: v, domains: [] } }) }}
        options={[
          { value: 'absent', label: t('pol.live.rule.default') },
          { value: 'blocklist', label: t('pol.live.rule.webBlocklist') },
          { value: 'allowlist', label: t('pol.live.rule.webAllowlist') },
        ]} />
    )
  }
  return (
    <span className="flex flex-col items-stretch gap-1">
      <span className="flex flex-wrap items-center gap-2">
        <Segmented disabled={locked} label={t('pol.live.rule.r_web_filter')} value={mode} onChange={(v) => onChange({ ...rules, web_filter: { mode: v, domains } })}
          options={[{ value: 'blocklist', label: t('pol.live.rule.webBlocklist') }, { value: 'allowlist', label: t('pol.live.rule.webAllowlist') }]} />
        <button onClick={() => onChange(without(rules, 'web_filter'))} className="h-10 rounded-ctl border border-line px-3 text-[13px] text-ink-3 hover:text-ink">{t('pol.live.rule.remove')}</button>
      </span>
      {locked
        ? <RemovableDomains domains={domains} onChange={(list) => onChange({ ...rules, web_filter: { mode, domains: list } })} />
        : <DomainListInput domains={domains} onChange={(list) => onChange({ ...rules, web_filter: { mode, domains: list } })} />}
      <EditionNotice feature="web_filter" />
      <span className="text-[11px] text-ink-3">{t('pol.live.rule.webHint')}</span>
    </span>
  )
}
