import { useEffect, useState, type ChangeEvent } from 'react'
import { Download, FileArchive, Pause, Play, Rocket, UploadCloud } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Badge, Button, Card, MechLabel, Segmented, cx } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { FormRow, inputCls } from '../../components/Modal'
import { useReleases, PRODUCTS, type Release } from '../../app/releases'
import { useToast } from '../../app/toast'
import { fmtDateTime } from '../../lib/format'
import { LiveAppsPanel } from './LiveAppsPanel'

const size = (n: number) => (n / 1_000_000).toFixed(1) + ' MB'
const MAX_SIZE = 120_000_000
const versionPattern = /^\d+\.\d+\.\d+$/
const getParts = (v: string) => v.split('.').map(Number)
const newer = (a: string, b: string) => { const x = getParts(a), y = getParts(b); for (let i = 0; i < 3; i++) if (x[i] !== y[i]) return x[i] > y[i]; return false }

export function ReleasesPage() {
  const { t } = useTranslation()
  const toast = useToast()
  const store = useReleases()
  const [product, setProduct] = useState<Release['product']>('agent')
  const [version, setVersion] = useState('')
  const [code, setCode] = useState('')
  const [notes, setNotes] = useState('')
  const [channel, setChannel] = useState<'stable' | 'pilot'>('pilot')
  const [required, setRequired] = useState(false)
  const [file, setFile] = useState<File | null>(null)
  const [digest, setDigest] = useState<string | null>(null)
  const [hashing, setHashing] = useState(false)
  const [scope, setScope] = useState(25)
  const [error, setError] = useState('')
  const [selected, setSelected] = useState<string | null>(null)
  const rows = store.releases.filter((r) => r.product === product)
  const latest = rows.find((r) => r.channel === channel && r.state === 'published')
  const active = rows.find((r) => r.id === selected) ?? rows[0]
  useEffect(() => { if (!store.rollout || store.rollout.paused || store.rollout.completed >= store.rollout.target) return; const timer = setInterval(store.advance, 750); return () => clearInterval(timer) }, [store.rollout, store.advance])

  async function choose(e: ChangeEvent<HTMLInputElement>) {
    const f = e.target.files?.[0] ?? null; setFile(null); setDigest(null); setError('')
    if (!f) return
    if (!f.name.toLowerCase().endsWith('.apk')) return setError(t('releases.badType'))
    if (f.size > MAX_SIZE) return setError(t('releases.tooLarge'))
    setFile(f); setHashing(true)
    try { const bytes = await f.arrayBuffer(); const hash = await crypto.subtle.digest('SHA-256', bytes); setDigest(Array.from(new Uint8Array(hash), (b) => b.toString(16).padStart(2, '0')).join('')) }
    catch { setFile(null); setError(t('releases.hashUnavailable')) }
    finally { setHashing(false) }
  }
  const submit = () => {
    const v = version.trim(); const c = Number(code)
    if (!file || !digest) return setError(t('releases.needFile'))
    if (!versionPattern.test(v) || !Number.isSafeInteger(c) || c <= 0) return setError(t('releases.invalidVersion'))
    if (store.releases.some((r) => r.product === product && (r.version === v || r.code === c))) return setError(t('releases.duplicate'))
    if (latest && (!newer(v, latest.version) || c <= latest.code)) return setError(t('releases.notNewer'))
    const r: Release = { id: crypto.randomUUID(), product, version: v, code: c, notes: notes.trim(), channel, required, file, sha256: digest, created: Date.now(), size: file.size, downloads: 0, state: 'published' }
    store.add(r); setSelected(r.id); setVersion(''); setCode(''); setNotes(''); setFile(null); setDigest(null); setRequired(false); setError('')
    toast({ tone: 'ok', title: t('releases.added', { version: v }), body: t('releases.localOnly') })
  }
  return <div className="pb-10">
      <LiveAppsPanel />
    <PageHeader title={t('releases.title')} subtitle={t('releases.subtitle')} />
    <div className="mx-6 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink">{t('releases.localOnly')}</div>
    <div className="grid gap-4 px-6 xl:grid-cols-[minmax(340px,0.9fr)_minmax(0,1.4fr)]">
      <Card className="h-fit p-5">
        <h2 className="text-[17px] font-semibold">{t('releases.upload')}</h2>
        <p className="mb-5 mt-1 text-[13px] text-ink-3">{t('releases.uploadHint')}</p>
        <div className="space-y-4">
          <FormRow label={t('releases.product')}><select aria-label={t('releases.product')} className={inputCls} value={product} onChange={(e) => { setProduct(e.target.value as Release['product']); setSelected(null); setError('') }}>{Object.entries(PRODUCTS).map(([k,v]) => <option key={k} value={k}>{v}</option>)}</select></FormRow>
          <div className="grid grid-cols-2 gap-3"><FormRow label={t('releases.version')}><input className={inputCls} placeholder="1.4.3" value={version} onChange={(e) => setVersion(e.target.value)} /></FormRow><FormRow label={t('releases.code')}><input className={inputCls} type="number" min="1" value={code} onChange={(e) => setCode(e.target.value)} /></FormRow></div>
          <FormRow label={t('releases.notes')}><textarea className={cx(inputCls,'h-20 resize-y py-2')} value={notes} onChange={(e) => setNotes(e.target.value)} /></FormRow>
          <FormRow label={t('releases.apk')}><label className="flex cursor-pointer items-center gap-3 rounded-ctl border border-dashed border-line-strong bg-sunken px-3 py-4 text-[13px] hover:border-ink-3"><UploadCloud className="size-5 text-ink-3" /><span className="min-w-0 truncate">{file ? file.name + ' · ' + size(file.size) : t('releases.choose')}</span><input aria-label={t('releases.apk')} type="file" accept=".apk,application/vnd.android.package-archive" className="sr-only" onChange={choose} /></label></FormRow>
          <p className="break-all font-mono text-[11px] text-ink-3">{hashing ? t('releases.hashing') : digest ? 'SHA-256  ' + digest : t('releases.limit')}</p>
          <FormRow label={t('releases.channel')}><Segmented value={channel} label={t('releases.channel')} onChange={setChannel} options={[{value:'pilot',label:t('releases.pilot')},{value:'stable',label:t('releases.stable')}]} /></FormRow>
          <label className="flex items-center gap-2 text-[13px]"><input type="checkbox" checked={required} onChange={(e) => setRequired(e.target.checked)} />{t('releases.required')}</label>
          {error && <p role="alert" className="text-[13px] text-danger">{error}</p>}
          <Button variant="primary" onClick={submit} disabled={hashing || !file}><UploadCloud className="size-4" />{t('releases.save')}</Button>
        </div>
      </Card>
      <div className="space-y-4">
        <Card className="overflow-hidden">
          <div className="border-b border-line px-5 py-3"><h2 className="text-[16px] font-semibold">{t('releases.history')}</h2></div>
          <div className="divide-y divide-line">{rows.map((r) => <button key={r.id} onClick={() => setSelected(r.id)} className={cx('flex w-full items-start gap-4 px-5 py-3 text-left hover:bg-sunken/60',active?.id===r.id && 'bg-safety-soft')}>
            <span className="flex size-9 shrink-0 items-center justify-center rounded-ctl bg-sunken"><FileArchive className="size-4" /></span>
            <span className="min-w-0 flex-1"><span className="flex items-center gap-2"><strong className="font-mono text-[14px]">v{r.version}</strong><Badge tone={r.channel==='stable'?'ok':'info'}>{t('releases.'+r.channel)}</Badge>{r.state==='paused' && <Badge tone="warn">{t('releases.paused')}</Badge>}</span><span className="block text-[12px] text-ink-3">{r.notes || t('releases.noNotes')}</span><span className="block font-mono text-[11px] text-ink-3">{fmtDateTime(r.created)} · {size(r.size)} · code {r.code}</span></span>
            <span className="shrink-0 text-right font-mono text-[12px] text-ink-3">{r.downloads} ↓</span>
          </button>)}</div>
          {!rows.length && <p className="p-5 text-[13px] text-ink-3">{t('releases.empty')}</p>}
        </Card>
        {active && <Card className="p-5"><div className="flex flex-wrap items-center gap-2"><h2 className="text-[17px] font-semibold">{PRODUCTS[active.product]} · v{active.version}</h2><Badge tone={active.required?'warn':'neutral'}>{active.required?t('releases.required'):t('releases.optional')}</Badge></div>
          <p className="mt-2 text-[13px] text-ink-2">{active.notes || t('releases.noNotes')}</p>
          <p className="mt-3 break-all font-mono text-[11px] text-ink-3">SHA-256: {active.sha256 ?? t('releases.sampleHash')}</p>
          <div className="mt-4 flex flex-wrap gap-2"><Button disabled={!active.file} onClick={() => store.download(active.id)}><Download className="size-4" />{t('releases.download')}</Button><Button onClick={() => store.toggle(active.id)}>{active.state==='paused'?<Play className="size-4"/>:<Pause className="size-4"/>}{active.state==='paused'?t('releases.resume'):t('releases.pause')}</Button></div>
          {!active.file && <p className="mt-2 text-[12px] text-safety-ink">{t('releases.sampleUnavailable')}</p>}
        </Card>}
        <Card className="p-5"><h2 className="text-[17px] font-semibold">{t('releases.autoTitle')}</h2><p className="mt-1 text-[13px] text-ink-3">{t('releases.autoHint')}</p><label className="mt-3 flex items-center gap-2 text-[14px]"><input type="checkbox" checked={store.autoUpdate[product]} onChange={(e) => store.setAutoUpdate(product,e.target.checked)} />{t('releases.autoEnabled', { product: PRODUCTS[product] })}</label><p className="mt-2 text-[12px] text-safety-ink">{t('releases.autoMock')}</p></Card>
        {active && <Card className="p-5"><h2 className="text-[17px] font-semibold">{t('releases.rollout')}</h2><p className="mt-1 text-[13px] text-ink-3">{t('releases.rolloutHint')}</p>
          <div className="mt-3 flex flex-wrap items-center gap-2"><MechLabel>{t('releases.target')}</MechLabel><Segmented value={String(scope)} label={t('releases.target')} onChange={(v) => setScope(Number(v))} options={[25,100,500,1312].map(n=>({value:String(n),label:String(n)}))}/><Button disabled={!active.file || active.state==='paused'} onClick={() => store.start(active.id,scope)}><Rocket className="size-4"/>{t('releases.simulate')}</Button></div>
          {store.rollout?.releaseId===active.id && <div className="mt-4"><div className="flex justify-between font-mono text-[12px]"><span>{store.rollout.completed} / {store.rollout.target} · {store.rollout.paused?t('releases.paused'):t('releases.running')}</span><button className="underline" onClick={store.toggleRollout}>{store.rollout.paused?t('releases.resume'):t('releases.pause')}</button></div><div className="mt-2 flex h-2 overflow-hidden rounded-full bg-sunken"><span className="bg-ok transition-[width] duration-[160ms]" style={{width:100*store.rollout.completed/store.rollout.target+'%'}}/></div></div>}
          {!active.file && <p className="mt-3 text-[12px] text-safety-ink">{t('releases.rolloutSample')}</p>}
        </Card>}
      </div>
    </div>
  </div>
}
