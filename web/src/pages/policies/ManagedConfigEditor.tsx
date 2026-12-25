import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '../../components/ui'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import { fetchDevices, fetchManagedConfigSchemas, type ApiDevice, type ManagedConfigField, type ManagedConfigRule, type ManagedConfigSchema } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { EditionNotice } from '../../components/EditionNotice'

type Config = Record<string, unknown>
const object = (value: unknown): Config => value && typeof value === 'object' && !Array.isArray(value) ? value as Config : {}
const inputClass = 'rounded-ctl border border-line-strong bg-surface p-1.5 text-sm'

function Fields({ fields, values, change, readOnly = false }: { fields: ManagedConfigField[]; values: Config; change: (values: Config) => void; readOnly?: boolean }) {
  const { t } = useTranslation()
  const update = (key: string, value: unknown) => {
    if (!readOnly) change({ ...values, [key]: value })
  }
  return <div className="grid gap-2">{fields.map(field => {
    const { key, type } = field
    const label = field.title || key
    const value = Object.hasOwn(values, key) ? values[key] : undefined
    const rows = Array.isArray(value) ? value : []
    const children = field.children ?? []
    const choices = field.choices ?? []
    return <fieldset key={key} className="grid gap-2 rounded-ctl border border-line p-2" disabled={readOnly}>
      <legend className="px-1 text-sm">{label}</legend>
      {value === undefined ? <Button size="sm" disabled={readOnly} onClick={() => update(key, type === 'bool' ? false : type === 'integer' ? 0 : type === 'bundle' ? {} : type === 'bundle_array' || type === 'multi_select' ? [] : type === 'choice' ? choices[0] : '')}>{t('pol.managed.set')}</Button> : <>
        {type === 'bundle' ? <Fields fields={children} values={object(value)} change={v => update(key, v)} readOnly={readOnly} />
          : type === 'bundle_array' ? <>
            {rows.map((row, i) => <fieldset key={i} className="grid gap-2 border border-line p-2">
              <legend>#{i + 1}</legend><Fields fields={children} values={object(row)} change={v => update(key, rows.map((r, j) => i === j ? v : r))} readOnly={readOnly} />
              {!readOnly && <Button size="sm" onClick={() => update(key, rows.filter((_, j) => i !== j))}>{t('pol.managed.remove')}</Button>}
            </fieldset>)}
            {!readOnly && <Button size="sm" onClick={() => update(key, [...rows, {}])}>{t('pol.managed.add')}</Button>}
          </> : type === 'multi_select' ? <select multiple disabled={readOnly} aria-label={label} className={inputClass} value={rows as string[]} onChange={e => update(key, Array.from(e.currentTarget.selectedOptions, o => o.value))}>{choices.map(c => <option key={c}>{c}</option>)}</select>
            : type === 'choice' ? <select disabled={readOnly} aria-label={label} className={inputClass} value={String(value)} onChange={e => update(key, e.target.value)}>{choices.map(c => <option key={c}>{c}</option>)}</select>
              : type === 'bool' ? <input disabled={readOnly} aria-label={label} type="checkbox" checked={value === true} onChange={e => update(key, e.target.checked)} />
                : <input disabled={readOnly} readOnly={readOnly} aria-label={label} className={inputClass} type={type === 'integer' ? 'number' : 'text'} value={String(value)} onChange={e => {
                  const raw = e.target.value
                  if (type !== 'integer') update(key, raw)
                  else if (/^-?\d+$/.test(raw) && +raw >= -2147483648 && +raw <= 2147483647) update(key, +raw)
                }} />}
        {!readOnly && <Button size="sm" onClick={() => { const next = { ...values }; delete next[key]; change(next) }}>{t('pol.managed.unset')}</Button>}
      </>}
    </fieldset>
  })}</div>
}

export function ManagedConfigEditor({
  base, policy, group, rule, change, readOnly = false,
}: {
  base: string
  policy: string
  group: string
  rule?: ManagedConfigRule
  change: (value?: ManagedConfigRule) => void
  readOnly?: boolean
}) {
  const { t } = useTranslation()
  const [devices, setDevices] = useState<ApiDevice[]>([])
  const [nextPage, setNextPage] = useState('')
  const [page, setPage] = useState('')
  const [device, setDevice] = useState(rule?.schema_device_id ?? '')
  const [result, setResult] = useState<{ device: string; schemas: ManagedConfigSchema[] }>()
  const [error, setError] = useState('')
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()
  useEffect(() => {
    if (readOnly) return
    const c = new AbortController()
    fetchDevices(base, { groupId: group, pageSize: 100, pageToken: page, credentials: 'include', signal: c.signal }).then(r => {
      if (!c.signal.aborted) { setDevices(old => page ? [...old, ...r.devices] : r.devices); setNextPage(r.next_page_token || '') }
    }).catch((e: unknown) => { if (!c.signal.aborted) setError(formatUserError(e, t, 'pol.live.error')) })
    return () => c.abort()
  }, [base, group, page, readOnly, t])
  useEffect(() => {
    if (readOnly || !device) return
    const c = new AbortController()
    fetchManagedConfigSchemas(base, policy, device, c.signal).then(schemas => {
      if (!c.signal.aborted) setResult({ device, schemas })
    }).catch((e: unknown) => { if (!c.signal.aborted) setError(formatUserError(e, t, 'pol.live.error')) })
    return () => c.abort()
  }, [base, policy, device, readOnly, t])
  const schemas = result?.device === device ? result.schemas : []
  const selected = rule?.schema_device_id === device ? schemas.find(s => s.package === rule?.package && s.schema_revision === rule.schema_revision) : undefined
  return <section className="mt-4 grid gap-2 border-t border-line pt-4" aria-label={t('pol.managed.title')}>
    <h3 className="font-semibold">{t('pol.managed.title')}</h3>
    <p className="text-xs text-ink-3">{t('pol.managed.hint')}</p>
    {!readOnly && (
      <>
        <label className="grid gap-1 text-sm">{t('pol.managed.device')}<select disabled={readOnly} className={inputClass} value={device} onChange={e => { setDevice(e.target.value); setResult(undefined); setError('') }}>
          <option value="">—</option>
          {device && !devices.some(d => d.id === device) && <option value={device}>{device}</option>}
          {devices.map(d => <option key={d.id} value={d.id}>{d.name}</option>)}
        </select></label>
        {nextPage && <Button size="sm" onClick={() => { setPage(nextPage); setNextPage('') }}>{t('live.next')}</Button>}
        {schemas.length > 0 && <label className="grid gap-1 text-sm">{t('pol.managed.package')}<select aria-label={t('pol.managed.package')} className={inputClass} value={rule?.package ?? ''} onChange={e => {
          const val = e.target.value
          void (async () => {
            const s = schemas.find(item => item.package === val)
            if (s && (!rule || await askConfirm(t('pol.managed.replace'), { title: t('pol.managed.removeRule'), confirmLabel: t('pol.managed.removeRule') }))) change({ package: s.package, schema_revision: s.schema_revision, schema_device_id: device, restrictions: {} })
          })()
        }}><option value="">—</option>{schemas.map(s => <option key={s.package}>{s.package}</option>)}</select></label>}
        {error && <p role="alert">{error}</p>}
        {result?.device === device && !schemas.length && <p>{t('pol.managed.empty')}</p>}
      </>
    )}
    {readOnly && !rule && (
      <p className="text-[13px] text-ink-3">{t('groupHub.readOnlyNotice')}</p>
    )}
    {rule && <>
      <p className="font-mono text-sm">{rule.package}</p>
      {/* Only the vendor OEMConfig apps are the paid row; see docs/editions.md. */}
      {rule.package.toLowerCase().includes('oemconfig') && <EditionNotice feature="oem_config" />}
      {readOnly
        ? <pre className="max-h-48 overflow-auto rounded-ctl border border-line bg-sunken p-2.5 font-mono text-[12px] text-ink-2">{JSON.stringify(rule.restrictions, null, 2)}</pre>
        : selected
          ? <Fields fields={selected.fields} values={rule.restrictions} change={restrictions => change({ ...rule, restrictions })} />
          : <p>{t('pol.managed.stale')}</p>}
      {!readOnly && (
        <Button size="sm" onClick={() => void (async () => { if (await askConfirm(t('pol.managed.replace'), { danger: true, title: t('pol.managed.removeRule'), confirmLabel: t('pol.managed.removeRule') })) change(undefined) })()}>{t('pol.managed.removeRule')}</Button>
      )}
    </>}
    {confirmDialog}
  </section>
}
