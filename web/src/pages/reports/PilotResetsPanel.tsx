import { useEffect, useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { fetchPilotResets, savePilotReset, reviewPilotResets, type PilotReset } from '../../lib/api'
import { formatUserError } from '../../lib/errors'
import { PhoneSelect } from '../../components/PhoneSelect'

const classes = ['unclassified', 'agent_bug', 'not_agent_bug'] as const

export function PilotResetsPanel({ base, from, to, reload }: { base: string; from: string; to: string; reload: () => void }) {
  const { t } = useTranslation()
  const label = (key: string) => t('reports.pilot.incidents.' + key)
  const [items, setItems] = useState<PilotReset[] | null>(null)
  const [edit, setEdit] = useState<PilotReset | null>(null)
  const [device, setDevice] = useState('')
  const startEdit = (item: PilotReset | null) => { setEdit(item); setDevice(item?.device_id ?? '') }
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [revision, setRevision] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    void fetchPilotResets(base, from, to, controller.signal).then(
      (rows) => { if (!controller.signal.aborted) setItems(rows) },
      (e: unknown) => { if (!controller.signal.aborted) setError(formatUserError(e, t, 'reports.pilot.incidents.error')) },
    )
    return () => controller.abort()
  }, [base, from, to, revision, t])

  async function mutate(action: () => Promise<void>) {
    setBusy(true)
    setError('')
    try {
      await action()
      startEdit(null)
      setItems(null)
      setRevision((n) => n + 1)
      reload()
    } catch (e) {
      setError(formatUserError(e, t, 'reports.pilot.incidents.error'))
    } finally {
      setBusy(false)
    }
  }
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    const occurred = new Date(String(form.get('occurred_at')))
    if (!Number.isFinite(occurred.valueOf())) { setError(label('error')); return }
    const id = String(form.get('id')).trim() || edit?.id
    if (!id) return
    if (!device) { setError(label('pickDevice')); return }
    void mutate(() => savePilotReset(base, { id, device_id: device, occurred_at: occurred.toISOString(), classification: String(form.get('classification')) as PilotReset['classification'], ticket_ref: String(form.get('ticket_ref')).trim() }))
  }
  function localDateTime(value: string) {
    const date = new Date(value)
    return new Date(date.valueOf() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 23)
  }
  return (
    <section className="mt-4 space-y-2 border-t border-line pt-4" data-testid="pilot-reset-incidents">
      <h3 className="text-sm font-semibold">{label('title')}</h3>
      {error && <p role="alert" className="text-danger">{error}</p>}
      <ul className="space-y-1 text-sm">
        {items?.map((item) => <li key={item.id} className="flex flex-wrap items-center gap-2">
          <span>{item.id} · {label(item.classification)}{item.ticket_ref ? ` · ${item.ticket_ref}` : ''}</span>
          <button type="button" className="underline" disabled={busy} onClick={() => startEdit(item)}>{label('edit')}</button>
        </li>)}
      </ul>
      <form key={edit?.id ?? 'new'} onSubmit={submit} className="flex flex-wrap items-end gap-2 text-sm">
        <label className="grid">{label('id')}<input name="id" required pattern="[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}" defaultValue={edit?.id ?? crypto.randomUUID()} readOnly={!!edit} className="rounded border border-line-strong bg-surface px-2" /></label>
        <div className="grid w-64">{label('device')}<PhoneSelect key={edit?.id ?? 'new'} base={base} value={device} onChange={setDevice} label={label('device')} /></div>
        <label className="grid">{label('when')}<input name="occurred_at" type="datetime-local" step="0.001" required defaultValue={edit ? localDateTime(edit.occurred_at) : undefined} className="rounded border border-line-strong bg-surface px-2" /></label>
        <label className="grid">{label('classification')}<select name="classification" defaultValue={edit?.classification ?? 'unclassified'} className="rounded border border-line-strong bg-surface px-2">{classes.map((value) => <option key={value} value={value}>{label(value)}</option>)}</select></label>
        <label className="grid">{label('ticket')}<input name="ticket_ref" maxLength={128} defaultValue={edit?.ticket_ref} className="rounded border border-line-strong bg-surface px-2" /></label>
        <button type="submit" disabled={busy} className="rounded border border-line-strong px-2">{label('save')}</button>
        {edit && <button type="button" disabled={busy} className="underline" onClick={() => startEdit(null)}>{label('cancel')}</button>}
      </form>
      <button type="button" disabled={busy || items == null || items.some((item) => item.classification === 'unclassified')} className="rounded border border-line-strong px-2 text-sm" onClick={() => void mutate(() => reviewPilotResets(base, from, to))}>{label('review')}</button>
    </section>
  )
}
