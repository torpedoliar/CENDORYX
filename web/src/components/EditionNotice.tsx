import { Lock, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { useTaxonomy } from '../app/Taxonomy'
import { cx } from './ui'

/** Features only Enterprise has (docs/editions.md); the rest of the locks open at Professional. */
const ENTERPRISE_ONLY = new Set(['remote_view', 'geofence'])

/** A license that is not in force locks for its own reason, never for the edition. */
const LAPSED = new Set(['expired', 'revoked', 'invalid', 'unlicensed'])

/** True when this license edition leaves the feature out. Demo mode locks nothing. */
export function useLocked(feature: string): boolean {
  return useTaxonomy().locked.includes(feature)
}

/** For screens that only read: the server refuses those reads only while the license is in force. */
export function useReadLocked(feature: string): boolean {
  const { locked, licenseState } = useTaxonomy()
  return locked.includes(feature) && (licenseState === 'valid' || licenseState === 'grace')
}

/** Says which edition opens a locked feature; renders nothing when it is open. */
export function EditionNotice({ feature, className }: { feature: string; className?: string }) {
  const { t } = useTranslation()
  const { licenseState } = useTaxonomy()
  if (!useLocked(feature)) return null
  const why = LAPSED.has(licenseState) ? licenseState : ENTERPRISE_ONLY.has(feature) ? 'enterprise' : 'professional'
  return (
    <p role="note" data-testid={'edition-lock-' + feature} className={cx('flex items-start gap-2 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[13px] text-safety-ink', className)}>
      <Lock className="mt-0.5 size-4 shrink-0" />
      <span>{t('edition.' + why)}</span>
    </p>
  )
}

/** Device mode choices; shared modes are Shift Mode, so they stay visible but disabled when locked. */
export function DeviceModeOptions({ current }: { current?: string }) {
  const { t } = useTranslation()
  const locked = useLocked('shift_mode')
  const { licenseState } = useTaxonomy()
  const suffix = LAPSED.has(licenseState) ? 'edition.lapsedOption' : 'edition.proOption'
  return (
    <>
      {(['dedicated', 'shared_login', 'shared_anonymous'] as const).map((mode) => {
        const off = locked && mode !== 'dedicated' && mode !== current
        const label = t('org.mode.' + mode)
        return <option key={mode} value={mode} disabled={off}>{off ? t(suffix, { label }) : label}</option>
      })}
    </>
  )
}

/** A locked domain list cannot be typed into; entries can still be taken out one by one. */
export function RemovableDomains({ domains, onChange }: { domains: string[]; onChange?: (next: string[]) => void }) {
  const { t } = useTranslation()
  return (
    <ul className="mt-1.5 divide-y divide-line rounded-ctl border border-line bg-sunken" data-testid="locked-domains">
      {domains.map((domain) => (
        <li key={domain} className="flex items-center gap-2 px-3 py-1 font-mono text-[13px]">
          <span className="min-w-0 flex-1 truncate">{domain}</span>
          {onChange && (
            <button type="button" aria-label={t('edition.removeDomain', { domain })} onClick={() => onChange(domains.filter((d) => d !== domain))} className="rounded-ctl p-1.5 text-ink-3 hover:text-danger">
              <X className="size-3.5" />
            </button>
          )}
        </li>
      ))}
    </ul>
  )
}
