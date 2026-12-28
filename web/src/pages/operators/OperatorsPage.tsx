import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useVirtualizer } from '@tanstack/react-virtual'
import { AlertTriangle, Check, Download, FileSpreadsheet, Moon, Search, Sun, Sunset, Trash2, Upload, UserPlus, X, CalendarClock, ShieldCheck, Users } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AssetTag, Badge, Button, Card, Led, MechLabel, Segmented, cx, IconTile } from '../../components/ui'
import { FilterSelect, PageHeader } from '../../components/ui2'
import { FormRow, Modal, inputCls } from '../../components/Modal'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import { deviceCustody, devices, operators as seedOps, sites, siteById, type Operator, type SiteId } from '../../mock/data'
import { fmtAgo, fmtNum } from '../../lib/format'
import { useToast } from '../../app/toast'
import { sampleCsv, template, toOperator, validate, type ImportRow } from './csv'
import { ApiError, createOperator, deleteOperator, fetchOperators, fetchSites, resolveApiBase, updateOperator, type ApiOperator, type ApiSite } from '../../lib/api'
import { PEOPLE_MANAGE_ROLES } from '../../lib/roles'
import { useSession } from '../../app/AuthSession'
import { DevicesTabs } from '../../app/AppTabs'
import { formatUserError } from '../../lib/errors'
import { EmptyState } from '../../components/EmptyState'
import { EditionNotice, useLocked } from '../../components/EditionNotice'

const DEPTS = ['Warehouse', 'Receiving', 'Production', 'Quality', 'Logistics', 'Maintenance']

export function OperatorsPage() {
  const { t } = useTranslation()
  const { mode, admin } = useSession()
  const [tab, setTab] = useState<'operators' | 'shifts'>('operators')
  const canManage = mode === 'api' && admin != null && PEOPLE_MANAGE_ROLES.has(admin.role)

  if (mode === 'api') {
    return (
      <div className="flex h-full flex-col pb-8" data-spot="operators">
        <PageHeader title={t('ops.title')} subtitle={t('ops.subtitle')} />
        <div className="mb-3"><DevicesTabs /></div>
        {canManage
          ? <LiveOperatorsPanel />
          : <p className="px-6 text-[13px] text-ink-3">{t('errors.codes.forbidden')}</p>}
      </div>
    )
  }

  return (
    <div className="flex h-full flex-col" data-spot="operators">
      <PageHeader title={t('ops.title')} subtitle={t('ops.subtitle')}
        actions={<Segmented size="md" label="Tab" value={tab} onChange={setTab} options={[{ value: 'operators', label: t('ops.tabs.operators') }, { value: 'shifts', label: t('ops.tabs.shifts') }]} />} />
      <div className="mb-3"><DevicesTabs /></div>
      <LiveOperatorsPanel />
      {tab === 'operators' ? <OperatorsTab /> : <ShiftsTab />}
    </div>
  )
}

/* ── Live operators: real operator rows from /v1/operators (wave task 16A) ──────────── */

function LiveOperatorsPanel() {
  const { t } = useTranslation()
  // Without Shift Mode operators can still be deactivated and deleted, not added or revived.
  const shiftLocked = useLocked('shift_mode')
  const toast = useToast()
  const { mode, admin } = useSession()
  const base = useMemo(resolveApiBase, [])
  // Managing the people named in custody records is a people.manage decision (ADR 0046):
  // the panel is hidden outside an authenticated API session holding it, and a hidden
  // panel fetches nothing. The sample tabs below stay clearly labelled.
  const canManage = mode === 'api' && admin != null && PEOPLE_MANAGE_ROLES.has(admin.role)
  const [ops, setOps] = useState<ApiOperator[] | null>(null)
  const [failure, setFailure] = useState('')
  const [employeeId, setEmployeeId] = useState('')
  const [name, setName] = useState('')
  const [siteId, setSiteId] = useState('')
  const [sites, setSites] = useState<ApiSite[]>([])
  const [department, setDepartment] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [formError, setFormError] = useState('')
  const [rowBusy, setRowBusy] = useState<string | null>(null)
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()
  const load = useCallback(async (signal?: AbortSignal) => {
    if (!base) return
    try {
      const page = await fetchOperators(base, { signal, credentials: 'include' })
      setOps(page.operators)
      setFailure('')
    } catch (e) {
      if (!signal?.aborted) setFailure(formatUserError(e, t, 'ops.live.error'))
    }
  }, [base, t])
  useEffect(() => {
    if (!base || !canManage) return
    const c = new AbortController()
    void load(c.signal)
    void fetchSites(base, c.signal).then((r) => setSites(r.sites)).catch(() => { /* the create form degrades to a manual uuid */ })
    return () => c.abort()
  }, [load, base, canManage])
  if (!base || !canManage) return null
  // Deactivating keeps the operator (and the custody history that names them) but stops new
  // Check Ins; deleting is only possible for an operator who never held a device.
  const toggleActive = async (o: ApiOperator) => {
    setRowBusy(o.id)
    try {
      await updateOperator(base, o.id, { active: !o.active }, 'include')
      toast({ tone: 'ok', title: o.active ? t('ops.live.deactivated', { name: o.name }) : t('ops.live.activated', { name: o.name }) })
      await load()
    } catch (e) {
      toast({ tone: 'info', title: formatUserError(e, t, 'ops.live.error') })
    } finally {
      setRowBusy(null)
    }
  }
  const remove = async (o: ApiOperator) => {
    if (!(await askConfirm(t('ops.live.deleteConfirm', { name: o.name, emp: o.employee_id }), { danger: true, title: t('ops.live.delete', { name: o.name }), confirmLabel: t('ops.live.delete', { name: o.name }) }))) return
    setRowBusy(o.id)
    setFailure('')
    try {
      await deleteOperator(base, o.id, 'include')
      toast({ tone: 'ok', title: t('ops.live.deleted', { name: o.name }) })
      await load()
    } catch (e) {
      setFailure(e instanceof ApiError && e.status === 409 ? t('ops.live.deleteInUse') : formatUserError(e, t, 'ops.live.error'))
    } finally {
      setRowBusy(null)
    }
  }
  const submit = async () => {
    if (submitting) return
    const emp = employeeId.trim()
    const nm = name.trim()
    if (!emp || !nm) { setFormError(t('ops.live.invalid')); return }
    setSubmitting(true)
    setFormError('')
    try {
      if (!siteId) { setFormError(t('ops.live.invalid')); setSubmitting(false); return }
      await createOperator(base, {
        site_id: siteId,
        employee_id: emp,
        name: nm,
        department: department.trim() || undefined,
      }, 'include')
      setEmployeeId(''); setName(''); setDepartment('')
      toast({ tone: 'ok', title: t('ops.live.created') })
      await load()
    } catch (e) {
      setFormError(formatUserError(e, t, 'ops.live.error'))
    } finally {
      setSubmitting(false)
    }
  }
  return (
    <div className="px-6 pt-4">
      {confirmDialog}
      <Card className="overflow-hidden">
        <div className="card-head">
          <IconTile size="sm"><Users className="size-4" /></IconTile>
          <h2 className="title-card">{t('ops.live.title')}</h2>
          <Button size="sm" className="ml-auto" onClick={() => void load()}>{t('live.reload')}</Button>
        </div>
        {failure && <p role="alert" className="px-5 py-3 text-[13px] text-danger">{failure}</p>}
        <div className="grid gap-4 p-5 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
          <div>
            <MechLabel>{t('ops.live.list')}</MechLabel>
            {ops && ops.length === 0 && <EmptyState kind="operators" onClick={() => document.getElementById('new-operator-id')?.focus()} />}
            {ops && ops.length > 0 &&
              <ul className="mt-2 max-h-56 divide-y divide-line overflow-auto">
                {ops.map((o) => (
                  <li key={o.id} className="flex items-center gap-2 py-1.5 text-[13px]">
                    <Led tone={o.active ? 'online' : 'offline'} size={6} />
                    <span className="font-mono text-[12px] text-ink-2">{o.employee_id}</span>
                    <span>{o.name}</span>
                    {o.department && <span className="text-ink-3">· {o.department}</span>}
                    {!o.active && <Badge tone="neutral">{t('ops.live.inactive')}</Badge>}
                    <span className="ml-auto flex gap-1">
                      <Button size="sm" disabled={rowBusy === o.id || (shiftLocked && !o.active)} onClick={() => void toggleActive(o)}>
                        {o.active ? t('ops.live.deactivate') : t('ops.live.activate')}
                      </Button>
                      <Button size="sm" variant="ghost" disabled={rowBusy === o.id} aria-label={t('ops.live.delete', { name: o.name })}
                        onClick={() => void remove(o)}><Trash2 className="size-3.5" /></Button>
                    </span>
                  </li>
                ))}
              </ul>}
          </div>
          <form className="space-y-2" onSubmit={(e) => { e.preventDefault(); void submit() }}>
            <MechLabel>{t('ops.live.add')}</MechLabel>
            <input id="new-operator-id" value={employeeId} onChange={(e) => setEmployeeId(e.target.value)} placeholder={t('ops.live.employeeId')} spellCheck={false}
              className="h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[12px] outline-none focus:border-ink" />
            <input value={name} onChange={(e) => setName(e.target.value)} placeholder={t('ops.live.name')} spellCheck={false}
              className="h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[13px] outline-none focus:border-ink" />
            <select value={siteId} onChange={(e) => setSiteId(e.target.value)} aria-label={t('ops.live.site')}
              className="h-10 w-full rounded-ctl border border-line-strong bg-surface px-2 text-[13px] outline-none focus:border-ink">
              <option value="">{t('ops.live.site')}</option>
              {sites.map((st) => <option key={st.id} value={st.id}>{st.name}</option>)}
            </select>
            <input value={department} onChange={(e) => setDepartment(e.target.value)} placeholder={t('ops.live.department')} spellCheck={false}
              className="h-10 w-full rounded-ctl border border-line-strong bg-surface px-3 text-[13px] outline-none focus:border-ink" />
            {formError && <p role="alert" className="text-[12px] text-danger">{formError}</p>}
            <EditionNotice feature="shift_mode" />
            <Button type="submit" variant="primary" size="sm" disabled={submitting || shiftLocked}><UserPlus className="size-4" />{t('ops.live.add')}</Button>
          </form>
        </div>
      </Card>
    </div>
  )
}



/* ── Operators ──────────────────────────────────────────────────────── */
function OperatorsTab() {
  const { t } = useTranslation()
  const toast = useToast()
  const [ops, setOps] = useState<Operator[]>(seedOps)
  const [q, setQ] = useState('')
  const [site, setSite] = useState<SiteId | 'all'>('all')
  const [dept, setDept] = useState<string | 'all'>('all')
  const [hold, setHold] = useState<'all' | 'yes' | 'no'>('all')
  const [adding, setAdding] = useState(false)
  const [importing, setImporting] = useState(false)

  const holding = useMemo(() => new Map(devices.filter((d) => d.holderId).map((d) => [d.holderId!, d])), [])
  const last = useMemo(() => {
    const m = new Map<string, number>()
    for (const d of devices) for (const s of deviceCustody(d)) if (s.operatorId) m.set(s.operatorId, Math.max(m.get(s.operatorId) ?? 0, s.end ?? Date.now()))
    return m
  }, [])
  const list = useMemo(() => {
    const s = q.trim().toLowerCase()
    return ops.filter((o) => (site === 'all' || o.siteId === site) && (dept === 'all' || o.dept === dept) && (hold === 'all' || (hold === 'yes') === holding.has(o.id)) && (!s || o.name.toLowerCase().includes(s) || o.emp.toLowerCase().includes(s)))
  }, [ops, q, site, dept, hold, holding])

  const ref = useRef<HTMLDivElement>(null)
  const virt = useVirtualizer({ count: list.length, getScrollElement: () => ref.current, estimateSize: () => 44, overscan: 12 })
  const COLS = 'grid-cols-[minmax(220px,1.4fr)_130px_minmax(140px,1fr)_120px_90px_minmax(170px,1.1fr)_120px]'

  const exportCsv = () => {
    const body = ['employee_id,name,department,site,active,preferred_language', ...list.map((o) => [o.emp, '"' + o.name + '"', o.dept, o.siteId.toUpperCase(), 'yes', o.lang ?? ''].join(','))].join('\n')
    const a = document.createElement('a'); a.href = URL.createObjectURL(new Blob([body], { type: 'text/csv' })); a.download = 'operators.csv'; a.click()
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex flex-wrap items-center gap-2 px-6 pb-3">
        <label className="flex h-9 w-[300px] items-center gap-2 rounded-ctl border border-line-strong bg-surface px-3 focus-within:border-ink">
          <Search className="size-4 text-ink-3" />
          <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={t('ops.filter')} className="w-full bg-transparent text-[14px] outline-none placeholder:text-ink-3" />
          {q && <button onClick={() => setQ('')} aria-label="Clear"><X className="size-3.5 text-ink-3" /></button>}
        </label>
        <FilterSelect label={t('ops.site')} value={site} onChange={setSite} allLabel={t('devices.all')} options={sites.map((s) => ({ value: s.id, label: s.name, count: ops.filter((o) => o.siteId === s.id).length }))} />
        <FilterSelect label={t('ops.dept')} value={dept} onChange={setDept} allLabel={t('devices.all')} options={DEPTS.map((d) => ({ value: d, label: d }))} />
        <FilterSelect label={t('ops.holding')} value={hold} onChange={(v) => setHold(v as 'all' | 'yes' | 'no')} allLabel={t('devices.all')} options={[{ value: 'yes' as const, label: t('ops.holdingNow'), count: holding.size }, { value: 'no' as const, label: t('ops.notHolding') }]} />
        <span className="tnum text-[12px] text-ink-3">{t('ops.showing', { shown: fmtNum(list.length), total: fmtNum(ops.length) })}</span>
        <div className="ml-auto flex flex-wrap justify-end gap-2">
          <Button onClick={exportCsv}><Download className="size-4" />{t('ops.export')}</Button>
          <Button onClick={() => setImporting(true)}><Upload className="size-4" />{t('ops.import')}</Button>
          <Button variant="primary" onClick={() => setAdding(true)}><UserPlus className="size-4" />{t('ops.add')}</Button>
        </div>
      </div>
      <div className="mx-6 mb-6 flex min-h-0 flex-1 flex-col overflow-hidden rounded-card border border-line bg-surface">
        <div ref={ref} className="min-h-0 flex-1 overflow-auto">
          <div className="min-w-[1000px]">
            <div className={cx('sticky top-0 z-10 grid h-9 items-center border-b border-line bg-sunken px-5', COLS)}>
              {(['operator', 'emp', 'site', 'dept', 'lang', 'device', 'last'] as const).map((k) => <span key={k} className="label-mech">{t('ops.col.' + k)}</span>)}
            </div>
            <div style={{ height: virt.getTotalSize(), position: 'relative' }}>
              {virt.getVirtualItems().map((vi) => {
                const o = list[vi.index]
                const d = holding.get(o.id)
                const l = last.get(o.id)
                return (
                  <div key={o.id} className={cx('absolute inset-x-0 grid items-center border-b border-line px-5 text-[14px] hover:bg-sunken/50', COLS)} style={{ height: 44, transform: `translateY(${vi.start}px)` }}>
                    <span className="flex min-w-0 items-center gap-2.5">
                      <span className="flex size-7 shrink-0 items-center justify-center rounded-full bg-sunken text-[11px] font-semibold text-ink-2">{o.name.split(' ').map((p) => p[0]).join('').slice(0, 2)}</span>
                      <span className="truncate font-medium">{o.name}</span>
                    </span>
                    <span className="font-mono text-[12px] text-ink-2">{o.emp}</span>
                    <span className="truncate text-ink-2">{siteById[o.siteId].name}</span>
                    <span className="truncate text-ink-2">{o.dept}</span>
                    <span>{o.lang ? <Badge>{o.lang.toUpperCase()}</Badge> : <span className="text-[12px] text-ink-3">{t('ops.langAuto')}</span>}</span>
                    <span>{d ? <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="flex items-center gap-1.5"><Led tone="online" size={6} /><AssetTag id={d.id} /></Link> : <span className="text-ink-3">{t('ops.none')}</span>}</span>
                    <span className="tnum text-[12px] text-ink-3">{d ? '—' : l ? fmtAgo(l) : t('ops.none')}</span>
                  </div>
                )
              })}
            </div>
          </div>
        </div>
      </div>
      <AddOperator open={adding} onClose={() => setAdding(false)} existing={ops} onAdd={(o) => { setOps((s) => [o, ...s]); setAdding(false); setQ(o.emp); toast({ tone: 'ok', title: t('ops.form.added', { name: o.name }) }) }} />
      <ImportDialog open={importing} onClose={() => setImporting(false)} onImport={(rows) => {
        const map = new Map(ops.map((o) => [o.emp, o]))
        const ok = rows.filter((r) => r.status !== 'error')
        ok.forEach((r) => map.set(r.emp, { ...(map.get(r.emp) ?? toOperator(r)), ...toOperator(r), id: map.get(r.emp)?.id ?? toOperator(r).id }))
        setOps([...map.values()])
        setImporting(false)
        toast({ tone: 'ok', title: t('ops.imp.done', { n: ok.length }), body: t('ops.imp.doneBody', { a: rows.filter((r) => r.status === 'new').length, b: rows.filter((r) => r.status === 'update').length, c: rows.filter((r) => r.status === 'error').length }) })
      }} />
    </div>
  )
}

function AddOperator({ open, onClose, onAdd, existing }: { open: boolean; onClose: () => void; onAdd: (o: Operator) => void; existing: Operator[] }) {
  const { t } = useTranslation()
  const [emp, setEmp] = useState('EMP-')
  const [name, setName] = useState('')
  const [site, setSite] = useState<SiteId>('ckr')
  const [dept, setDept] = useState(DEPTS[0])
  const [lang, setLang] = useState<'' | 'en' | 'id'>('id')
  const dup = existing.some((o) => o.emp === emp.toUpperCase())
  const valid = /^EMP-\d{4,6}$/i.test(emp) && name.trim() && !dup
  return (
    <Modal open={open} onClose={onClose} title={t('ops.form.title')} footer={<><Button variant="ghost" onClick={onClose}>{t('common.cancel')}</Button><Button variant="primary" disabled={!valid} onClick={() => { onAdd({ id: 'op-' + emp.slice(4), emp: emp.toUpperCase(), name: name.trim(), siteId: site, dept, lang: lang || null }); setEmp('EMP-'); setName('') }}><UserPlus className="size-4" />{t('common.save')}</Button></>}>
      <div className="space-y-4">
        <FormRow label={t('ops.form.emp')} hint={dup ? <span className="text-danger">{t('ops.form.dup')}</span> : t('ops.form.empHint')}><input className={cx(inputCls, 'font-mono')} value={emp} onChange={(e) => setEmp(e.target.value.toUpperCase())} /></FormRow>
        <FormRow label={t('ops.form.name')}><input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} /></FormRow>
        <div className="grid grid-cols-2 gap-3">
          <FormRow label={t('ops.form.site')}><select className={inputCls} value={site} onChange={(e) => setSite(e.target.value as SiteId)}>{sites.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}</select></FormRow>
          <FormRow label={t('ops.form.dept')}><select className={inputCls} value={dept} onChange={(e) => setDept(e.target.value)}>{DEPTS.map((d) => <option key={d}>{d}</option>)}</select></FormRow>
        </div>
        <FormRow label={t('ops.form.lang')}>
          <Segmented label={t('ops.form.lang')} value={lang || 'auto'} onChange={(v) => setLang(v === 'auto' ? '' : (v as 'en' | 'id'))} options={[{ value: 'auto', label: t('ops.langAuto') }, { value: 'id', label: 'Indonesia' }, { value: 'en', label: 'English' }]} />
        </FormRow>
      </div>
    </Modal>
  )
}

function ImportDialog({ open, onClose, onImport }: { open: boolean; onClose: () => void; onImport: (rows: ImportRow[]) => void }) {
  const { t } = useTranslation()
  const [rows, setRows] = useState<ImportRow[] | null>(null)
  const [fileName, setFileName] = useState('')
  const [over, setOver] = useState(false)
  const fileRef = useRef<HTMLInputElement>(null)
  const load = (name: string, text: string) => { setFileName(name); setRows(validate(text)) }
  const readFile = (f: File | undefined) => { if (f) f.text().then((txt) => load(f.name, txt)) }
  const close = () => { setRows(null); setFileName(''); onClose() }
  const counts = rows ? { new: rows.filter((r) => r.status === 'new').length, update: rows.filter((r) => r.status === 'update').length, error: rows.filter((r) => r.status === 'error').length } : null
  const ok = rows ? rows.length - (counts?.error ?? 0) : 0
  return (
    <Modal open={open} onClose={close} width={780} title={<span className="flex items-center gap-3">{t('ops.imp.title')}<span className="font-mono text-[12px] font-normal text-ink-3">{rows ? '2 / 2 · ' + t('ops.imp.step2') : '1 / 2 · ' + t('ops.imp.step1')}</span></span>}
      footer={rows ? <><Button variant="ghost" onClick={() => setRows(null)}>{t('common.back')}</Button><Button variant="primary" disabled={!ok} onClick={() => { onImport(rows); setRows(null) }}><Check className="size-4" />{t('ops.imp.run', { n: ok })}</Button></> : undefined}>
      {!rows ? (
        <div>
          <div onDragOver={(e) => { e.preventDefault(); setOver(true) }} onDragLeave={() => setOver(false)} onDrop={(e) => { e.preventDefault(); setOver(false); readFile(e.dataTransfer.files[0]) }}
            className={cx('flex flex-col items-center justify-center gap-3 rounded-card border-2 border-dashed px-6 py-12 text-center transition-colors', over ? 'border-graphite bg-safety-soft' : 'border-line-strong bg-sunken')}>
            <FileSpreadsheet className="size-9 text-ink-3" />
            <div className="text-[15px] font-medium">{t('ops.imp.drop')}</div>
            <div className="flex items-center gap-2 text-[13px] text-ink-3">
              {t('ops.imp.or')}
              <Button size="sm" onClick={() => fileRef.current?.click()}>{t('ops.imp.choose')}</Button>
              <Button size="sm" variant="primary" onClick={() => load('operators-sample.csv', sampleCsv())}>{t('ops.imp.sample')}</Button>
            </div>
            <input ref={fileRef} type="file" accept=".csv,text/csv" className="hidden" onChange={(e) => readFile(e.target.files?.[0])} />
          </div>
          <p className="mt-3 text-[12px] text-ink-3">{t('ops.imp.columns')}</p>
          <button className="mt-1 text-[12px] font-medium text-ink-2 hover:text-ink" onClick={() => { const a = document.createElement('a'); a.href = URL.createObjectURL(new Blob([template], { type: 'text/csv' })); a.download = 'operators-template.csv'; a.click() }}>{t('ops.imp.template')} →</button>
        </div>
      ) : (
        <div>
          <div className="flex flex-wrap items-center gap-2 text-[13px]">
            <span className="font-mono text-ink-2">{fileName}</span>
            <span className="text-ink-3">· {t('ops.imp.rows', { n: rows.length })}</span>
            <span className="ml-auto flex gap-1.5">
              <Badge tone="ok">{t('ops.imp.new', { n: counts!.new })}</Badge>
              <Badge tone="info">{t('ops.imp.update', { n: counts!.update })}</Badge>
              {counts!.error > 0 && <Badge tone="danger">{t('ops.imp.errors', { n: counts!.error })}</Badge>}
            </span>
          </div>
          {counts!.error > 0 && <p className="mt-2 flex items-center gap-1.5 text-[12px] text-danger"><AlertTriangle className="size-3.5" />{t('ops.imp.skip')}</p>}
          <div className="mt-3 max-h-[380px] overflow-auto rounded-ctl border border-line">
            <table className="w-full text-left text-[13px]">
              <thead className="sticky top-0 bg-sunken"><tr className="h-8">
                {['#', 'employee_id', 'name', 'department', 'site', 'lang', ''].map((h) => <th key={h} className="px-3 font-normal"><span className="label-mech">{h}</span></th>)}
              </tr></thead>
              <tbody>
                {rows.map((r) => (
                  <tr key={r.line} className={cx('border-t border-line align-top', r.status === 'error' && 'bg-danger-soft/60')}>
                    <td className="px-3 py-2 font-mono text-[11px] text-ink-3">{r.line}</td>
                    <td className={cx('px-3 py-2 font-mono text-[12px]', r.errors.includes('emp') || r.errors.includes('dupFile') ? 'text-danger' : '')}>{r.emp || '—'}</td>
                    <td className={cx('px-3 py-2', r.errors.includes('name') && 'text-danger')}>{r.name || '—'}</td>
                    <td className="px-3 py-2 text-ink-2">{r.dept}</td>
                    <td className={cx('px-3 py-2 font-mono text-[12px]', r.errors.includes('site') && 'text-danger')}>{r.site || '—'}</td>
                    <td className={cx('px-3 py-2 font-mono text-[12px]', r.errors.includes('lang') && 'text-danger')}>{r.lang || '·'}</td>
                    <td className="px-3 py-2">
                      {r.status === 'error' ? (
                        <div className="space-y-0.5">{r.errors.map((e) => <div key={e} className="text-[12px] text-danger">{t('ops.imp.err.' + e, { v: r.errArg })}</div>)}</div>
                      ) : <Badge tone={r.status === 'new' ? 'ok' : 'info'}>{t('ops.imp.status.' + r.status)}</Badge>}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </Modal>
  )
}

/* ── Shifts ─────────────────────────────────────────────────────────── */
type ShiftDef = { no: 1 | 2 | 3; start: string; end: string }
const toMin = (s: string) => { const [h, m] = s.split(':').map(Number); return h * 60 + m }
const fmtMin = (m: number) => String(Math.floor((m % 1440) / 60)).padStart(2, '0') + ':' + String(m % 60).padStart(2, '0')
function coverage(defs: ShiftDef[]) {
  const cov = new Array(1440).fill(0)
  for (const d of defs) { let a = toMin(d.start), b = toMin(d.end); if (b <= a) b += 1440; for (let m = a; m < b; m++) cov[m % 1440]++ }
  const ranges = (pred: (n: number) => boolean) => { const out: [number, number][] = []; let s = -1; for (let m = 0; m <= 1440; m++) { const hit = m < 1440 && pred(cov[m]); if (hit && s < 0) s = m; if (!hit && s >= 0) { out.push([s, m]); s = -1 } } return out }
  return { gaps: ranges((n) => n === 0), overlaps: ranges((n) => n > 1) }
}
const ICON = { 1: Sun, 2: Sunset, 3: Moon } as const
const BG = { 1: 'bg-shift-1', 2: 'bg-shift-2', 3: 'bg-shift-3' } as const

function ShiftsTab() {
  const { t } = useTranslation()
  const toast = useToast()
  const [site, setSite] = useState<SiteId>('ckr')
  const [bySite, setBySite] = useState<Record<SiteId, ShiftDef[]>>(() => {
    const base: ShiftDef[] = [{ no: 1, start: '07:00', end: '15:00' }, { no: 2, start: '15:00', end: '23:00' }, { no: 3, start: '23:00', end: '07:00' }]
    return { ckr: base, krw: base, sby: [{ no: 1, start: '06:00', end: '14:00' }, { no: 2, start: '14:00', end: '22:00' }, { no: 3, start: '22:00', end: '06:00' }] }
  })
  const [rules, setRules] = useState({ idle: 30, reminder: 15, pin: false, grace: 30 })
  const defs = bySite[site]
  const cov = coverage(defs)
  const setDef = (i: number, k: 'start' | 'end', v: string) => setBySite((s) => ({ ...s, [site]: s[site].map((d, j) => (j === i ? { ...d, [k]: v } : d)) }))
  return (
    <div className="grid gap-4 px-6 pb-8 xl:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)]">
      <Card className="overflow-hidden">
        <div className="card-head">
          <IconTile size="sm"><CalendarClock className="size-4" /></IconTile>
          <h2 className="text-[15px] font-semibold">{t('ops.shifts.perSite')}</h2>
          <Segmented label={t('ops.site')} value={site} onChange={setSite} options={sites.map((s) => ({ value: s.id, label: s.name }))} />
          <span className="ml-auto text-[13px] text-ink-3">{t('ops.shifts.tz')}: Asia/Jakarta (WIB)</span>
        </div>
        <div className="p-5">
          {/* 24h bar */}
          <div className="relative h-10 overflow-hidden rounded-ctl border border-line bg-sunken">
            {defs.map((d) => {
              let a = toMin(d.start), b = toMin(d.end); if (b <= a) b += 1440
              const segs = b > 1440 ? [[a, 1440], [0, b - 1440]] : [[a, b]]
              return segs.map(([x, y], i) => <div key={d.no + '-' + i} className={cx('absolute inset-y-1.5 flex items-center justify-center rounded-[3px] text-[11px] font-bold', BG[d.no], d.no === 2 ? 'text-on-safety' : 'text-white')} style={{ left: (x / 1440) * 100 + '%', width: ((y - x) / 1440) * 100 + '%' }}>{y - x > 120 ? t('shell.shift', { n: d.no }) : ''}</div>)
            })}
            {cov.gaps.map(([a, b]) => <div key={'g' + a} className="hazard absolute inset-y-0 opacity-80" style={{ left: (a / 1440) * 100 + '%', width: ((b - a) / 1440) * 100 + '%' }} />)}
          </div>
          <div className="mt-1 flex justify-between font-mono text-[10px] text-ink-3">{[0, 3, 6, 9, 12, 15, 18, 21, 24].map((h) => <span key={h}>{String(h).padStart(2, '0')}</span>)}</div>
          <div className="mt-3 text-[13px]">
            {cov.gaps.length === 0 && cov.overlaps.length === 0 && <span className="flex items-center gap-1.5 text-ok"><Check className="size-4" />{t('ops.shifts.ok')}</span>}
            {cov.gaps.map(([a, b]) => <div key={'g' + a} className="flex items-center gap-1.5 text-danger"><AlertTriangle className="size-4" />{t('ops.shifts.gap', { a: fmtMin(a), b: fmtMin(b) })}</div>)}
            {cov.overlaps.map(([a, b]) => <div key={'o' + a} className="flex items-center gap-1.5 text-safety-ink"><AlertTriangle className="size-4" />{t('ops.shifts.overlap', { a: fmtMin(a), b: fmtMin(b) })}</div>)}
          </div>
          <div className="mt-4 divide-y divide-line rounded-ctl border border-line">
            {defs.map((d, i) => {
              const I = ICON[d.no]
              let len = toMin(d.end) - toMin(d.start); if (len <= 0) len += 1440
              return (
                <div key={d.no} className="flex flex-wrap items-center gap-3 px-4 py-3">
                  <span className={cx('flex size-8 items-center justify-center rounded-[6px]', BG[d.no], d.no === 2 ? 'text-on-safety' : 'text-white')}><I className="size-4" /></span>
                  <span className="w-20 font-semibold">{t('shell.shift', { n: d.no })}</span>
                  <label className="flex items-center gap-2 text-[13px]"><span className="label-mech">{t('ops.shifts.start')}</span><input type="time" value={d.start} onChange={(e) => setDef(i, 'start', e.target.value)} className="h-10 rounded-ctl border border-line-strong bg-surface px-2 font-mono" /></label>
                  <label className="flex items-center gap-2 text-[13px]"><span className="label-mech">{t('ops.shifts.end')}</span><input type="time" value={d.end} onChange={(e) => setDef(i, 'end', e.target.value)} className="h-10 rounded-ctl border border-line-strong bg-surface px-2 font-mono" /></label>
                  <span className="ml-auto font-mono text-[12px] text-ink-3">{t('ops.shifts.hours', { h: Math.round((len / 60) * 10) / 10 })}</span>
                </div>
              )
            })}
          </div>
          <p className="mt-3 text-[12px] text-ink-3">{t('ops.shifts.note')}</p>
        </div>
      </Card>
      <Card className="overflow-hidden">
        <div className="card-head"><IconTile size="sm"><ShieldCheck className="size-4" /></IconTile><h2 className="text-[15px] font-semibold">{t('ops.shifts.rules')}</h2></div>
        <div className="divide-y divide-line px-5">
          <RuleRow label={t('ops.shifts.idle')}><Segmented label="idle" value={String(rules.idle)} onChange={(v) => setRules({ ...rules, idle: Number(v) })} options={['0', '15', '30', '60'].map((v) => ({ value: v, label: v === '0' ? t('common.off') : v + 'm' }))} /></RuleRow>
          <RuleRow label={t('ops.shifts.reminder')}><Segmented label="reminder" value={String(rules.reminder)} onChange={(v) => setRules({ ...rules, reminder: Number(v) })} options={['0', '15', '30'].map((v) => ({ value: v, label: v === '0' ? t('common.off') : v + 'm' }))} /></RuleRow>
          <RuleRow label={t('ops.shifts.grace')}><Segmented label="grace" value={String(rules.grace)} onChange={(v) => setRules({ ...rules, grace: Number(v) })} options={['0', '15', '30', '60'].map((v) => ({ value: v, label: v === '0' ? t('common.off') : v + 'm' }))} /></RuleRow>
          <RuleRow label={t('ops.shifts.pin')} hint={t('ops.shifts.pinHint')}><Segmented label="pin" value={rules.pin ? 'on' : 'off'} onChange={(v) => setRules({ ...rules, pin: v === 'on' })} options={[{ value: 'off', label: t('common.off') }, { value: 'on', label: t('common.on') }]} /></RuleRow>
        </div>
        <div className="flex justify-end border-t border-line bg-sunken px-5 py-3">
          <Button variant="primary" disabled={cov.gaps.length > 0} onClick={() => toast({ tone: 'ok', title: t('ops.shifts.saved', { site: siteById[site].name }) })}><Check className="size-4" />{t('common.save')}</Button>
        </div>
      </Card>
    </div>
  )
}
function RuleRow({ label, hint, children }: { label: string; hint?: string; children: React.ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-3 py-3">
      <div className="min-w-0 flex-1"><div className="text-[14px]">{label}</div>{hint && <div className="mt-0.5 text-[12px] text-ink-3">{hint}</div>}</div>
      {children}
    </div>
  )
}
