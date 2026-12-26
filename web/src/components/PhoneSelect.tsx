import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { fetchDevices, shortId, type ApiDevice } from '../lib/api'
import { formatUserError } from '../lib/errors'

const PAGE = 50
const field = 'w-full rounded-ctl border border-line-strong bg-surface px-2 text-[13px] text-ink outline-none focus:border-ink'
const nameOf = (d: ApiDevice) => [d.name, d.model].filter(Boolean).join(' · ')

/**
 * Pick a phone by serial number or model instead of typing its UUID; PCs are left out.
 * Nothing is fetched until the search box is used, and the server does the searching.
 */
export function PhoneSelect({ base, value, onChange, label }: { base: string; value: string; onChange: (id: string) => void; label: string }) {
  const { t } = useTranslation()
  const [opened, setOpened] = useState(value !== '')
  const [query, setQuery] = useState('')
  const [found, setFound] = useState<{ devices: ApiDevice[]; more: boolean } | { error: unknown } | null>(null)
  const [picked, setPicked] = useState<ApiDevice | null>(null)

  useEffect(() => {
    if (!opened) return
    const controller = new AbortController()
    const timer = setTimeout(() => {
      fetchDevices(base, { query, pageSize: PAGE, credentials: 'include', signal: controller.signal }).then(
        (r) => { if (!controller.signal.aborted) setFound({ devices: r.devices.filter((d) => d.platform !== 'windows'), more: !!r.next_page_token }) },
        (error: unknown) => { if (!controller.signal.aborted) setFound({ error }) },
      )
    }, query ? 250 : 0)
    return () => { clearTimeout(timer); controller.abort() }
  }, [base, opened, query])

  const results = found && 'devices' in found ? found.devices : []
  const options = results.map((d) => ({ id: d.id, text: nameOf(d) }))
  // The pick stays listed while another search hides it, or once the phone has been released.
  if (value && !results.some((d) => d.id === value)) options.unshift({ id: value, text: picked?.id === value ? nameOf(picked) : shortId(value) })

  return (
    <div className="mt-1 space-y-1">
      <input type="search" value={query} maxLength={64} onFocus={() => setOpened(true)} onChange={(e) => setQuery(e.target.value)}
        aria-label={t('phonePicker.search')} placeholder={t('phonePicker.search')} className={field + ' h-9'} />
      {opened && <>
        <select size={5} value={value} aria-label={label} className={field + ' py-1'}
          onChange={(e) => { setPicked(results.find((d) => d.id === e.target.value) ?? picked); onChange(e.target.value) }}>
          {options.map((o) => <option key={o.id} value={o.id}>{o.text}</option>)}
        </select>
        {found && 'error' in found
          ? <span role="alert" className="block text-[12px] text-danger">{formatUserError(found.error, t)}</span>
          : <span className="block text-[11px] text-ink-3">{!found ? t('phonePicker.loading') : found.more ? t('phonePicker.more') : options.length === 0 ? t('phonePicker.none') : ''}</span>}
      </>}
    </div>
  )
}
