import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Building2, KeyRound, Loader2 } from 'lucide-react'
import { Badge, Button, Card, MechLabel } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { FormRow, inputCls } from '../../components/Modal'
import { ApiError, fetchPartnerTenants, resolveApiBase, type ApiPartnerTenants } from '../../lib/api'

/** True only for the standalone #/partner hash route (optional trailing slash or query). */
export function isPartnerHash(hash: string): boolean {
  if (!hash.startsWith('#/')) return false
  const path = hash.slice(1).split('?')[0]
  return path === '/partner' || path === '/partner/'
}

/**
 * Partner tenant listing (row 7). A partner is the cross-tenant parent; this page lets it
 * paste its access key and read exactly the tenants it provisions. The key stays in memory
 * only — a refresh asks again, and it is never written to localStorage.
 *
 * This is a standalone surface: it does not use the tenant session cookie at all, so it
 * works independently of the operator dashboard.
 */
export function PartnerPage() {
  const { t } = useTranslation()
  const base = useMemo(resolveApiBase, [])
  const [key, setKey] = useState('')
  const [view, setView] = useState<ApiPartnerTenants | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  if (!base) {
    return (
      <div className="mx-auto max-w-[640px] px-6 py-10">
        <PageHeader title={t('partner.title')} subtitle={t('partner.subtitle')} />
        <p className="text-[13px] text-ink-2">{t('partner.needsApi')}</p>
      </div>
    )
  }

  const load = async () => {
    if (!key.trim() || busy) return
    setBusy(true)
    setError('')
    setView(null)
    try {
      setView(await fetchPartnerTenants(base, key))
    } catch (e) {
      setError(e instanceof ApiError && e.status === 401 ? t('partner.badKey') : t('partner.loadError'))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="mx-auto max-w-[640px] px-6 py-8">
      <PageHeader title={t('partner.title')} subtitle={t('partner.subtitle')} />
      <Card className="p-5">
        <FormRow label={t('partner.key')} hint={t('partner.keyHint')}>
          <div className="flex gap-2">
            <input
              className={inputCls + ' font-mono'}
              type="password"
              value={key}
              placeholder="xxxxxxxx…"
              autoComplete="off"
              onChange={(e) => { setKey(e.target.value); setError('') }}
              aria-label={t('partner.key')}
            />
            <Button variant="primary" onClick={() => void load()} disabled={!key.trim() || busy}>
              {busy ? <Loader2 className="size-4 animate-spin" /> : <KeyRound className="size-4" />}
              {t('partner.fetch')}
            </Button>
          </div>
        </FormRow>
        {error && <p role="alert" className="mt-3 text-[13px] text-danger">{error}</p>}
      </Card>

      {view != null && (
        <div className="mt-5">
          <div className="flex flex-wrap items-center gap-2">
            <Building2 className="size-4 text-ink-3" aria-hidden />
            <MechLabel>{t('partner.partner')}</MechLabel>
            <Badge tone="info">{view.partner.name}</Badge>
            <span className="ml-auto font-mono text-[11px] text-ink-3">{view.tenants.length}</span>
          </div>
          {view.tenants.length === 0 ? (
            <p className="mt-3 text-[13px] text-ink-3">{t('partner.empty')}</p>
          ) : (
            <ul className="mt-3 divide-y divide-line rounded-card border border-line bg-surface">
              {view.tenants.map((tn) => (
                <li key={tn.id} className="flex items-center justify-between px-4 py-2.5">
                  <span className="text-[14px]">{tn.name}</span>
                  <span className="font-mono text-[11px] text-ink-3">{tn.id.slice(0, 8)}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  )
}