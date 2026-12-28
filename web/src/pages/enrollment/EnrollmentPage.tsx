import { useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { AnimatePresence, motion } from 'motion/react'
import { Ban, Copy, Download, Info, Lock, Plus, Printer, Server, ShieldAlert, Smartphone, Wifi, KeyRound, QrCodeIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AssetTag, Button, Card, Led, MechLabel, Segmented, cx, IconTile } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { QrCode } from '../../components/QrCode'
import { FormRow, Modal, inputCls } from '../../components/Modal'
import { useConfirmDialog } from '../../components/ConfirmDialog'
import { NOW, groupById, groups, siteById } from '../../mock/data'
import { DAY } from '../../mock/time'
import { enrollServer, qrPayload, recentEnrolled, tokenStatus, tokens as seed, type Token, type TokenStatus } from '../../mock/admin'
import { fmtAgo, fmtNum } from '../../lib/format'
import { dur, snap } from '../../lib/motion'
import { useToast } from '../../app/toast'
import { useSession } from '../../app/AuthSession'
import { ENROLLMENT_ISSUE_ROLES } from '../../lib/roles'
import { latestAgent, useReleases } from '../../app/releases'
import { resolveApiBase } from '../../lib/api'
import { LiveEnrollmentPanel } from './LiveEnrollmentPanel'
import { EnrollmentWizard } from './EnrollmentWizard'

const TONE: Record<TokenStatus, 'online' | 'offline' | 'warning' | 'danger'> = { active: 'online', expired: 'offline', exhausted: 'warning', revoked: 'danger' }

export function EnrollmentPage() {
  const { mode } = useSession()
  if (mode === 'api') return <LiveEnrollmentOnlyPage />
  return <SampleEnrollmentPage />
}

function LiveEnrollmentOnlyPage() {
  const { t } = useTranslation()
  const { admin } = useSession()
  // The address can be typed or bookmarked: say who can do this instead of a wizard the server refuses.
  const allowed = admin != null && ENROLLMENT_ISSUE_ROLES.has(admin.role)
  const apiBase = useMemo(resolveApiBase, [])
  return (
    <div className="pb-8" data-spot="enrollment">
      <div className="px-4 pt-4 sm:px-6">
        <Link to="/devices" className="text-[13px] font-medium text-ink-3 hover:text-ink">← {t('nav.devices')}</Link>
      </div>
      <PageHeader title={t('enroll.title')} subtitle={allowed ? t('enroll.subtitle') : ''} />
      {!allowed
        ? <p data-testid="enroll-no-access" className="px-4 text-[13px] text-ink-2 sm:px-6">{t('enroll.noAccess')}</p>
        : apiBase
        ? <EnrollmentWizard base={apiBase} />
        : <div className="mx-4 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink sm:mx-6">{t('live.unavailable')}</div>}
    </div>
  )
}

function SampleEnrollmentPage() {
  const { t } = useTranslation()
  const toast = useToast()
  const releases = useReleases()
  const agent = latestAgent(releases.releases)
  const [list, setList] = useState<Token[]>(seed)
  const [sel, setSel] = useState(seed[0].id)
  const [creating, setCreating] = useState(false)
  const { ask: askConfirm, dialog: confirmDialog } = useConfirmDialog()
  const apiBase = useMemo(resolveApiBase, [])
  const [source, setSource] = useState<'sample' | 'live'>(apiBase ? 'live' : 'sample')
  const headerActions = (
    <Segmented label={t('live.toggle')} value={source} onChange={setSource}
      options={[{ value: 'sample', label: t('live.sample') }, { value: 'live', label: t('live.live') }]} />
  )
  const tk = list.find((x) => x.id === sel)
  const revoke = async () => {
    if (!tk || !(await askConfirm(t('enroll.revokeConfirm'), { danger: true, title: t('enroll.revoke'), confirmLabel: t('enroll.revoke') }))) return
    setList((s) => s.map((x) => (x.id === tk.id ? { ...x, revoked: true } : x)))
    toast({ tone: 'ok', title: t('enroll.revoked') })
  }
  if (source === 'live') {
    return (
      <div className="pb-8" data-spot="enrollment">
        <div className="px-4 pt-4 sm:px-6">
          <Link to="/devices" className="text-[13px] font-medium text-ink-3 hover:text-ink">← {t('nav.devices')}</Link>
        </div>
        <PageHeader title={t('enroll.title')} subtitle={t('enroll.subtitle')} actions={headerActions} />
        {apiBase
          ? <LiveEnrollmentPanel base={apiBase} />
          : <div className="mx-4 mb-4 rounded-card border border-safety/50 bg-safety-soft px-4 py-3 text-[13px] text-safety-ink sm:mx-6">{t('live.unavailable')}</div>}
      </div>
    )
  }
  return (
    <div className="pb-8" data-spot="enrollment">
      <div className="px-4 pt-4 sm:px-6">
        <Link to="/devices" className="text-[13px] font-medium text-ink-3 hover:text-ink">← {t('nav.devices')}</Link>
      </div>
      <PageHeader title={t('enroll.title')} subtitle={t('enroll.subtitle')} actions={<>{headerActions}<Button variant="primary" onClick={() => setCreating(true)}><Plus className="size-4" />{t('enroll.newToken')}</Button></>} />
      <div className="grid grid-cols-1 gap-4 px-4 sm:px-6 2xl:grid-cols-[minmax(0,1fr)_480px]">
        <div className="space-y-4">
          <Card className="overflow-hidden">
            <div className="card-head"><IconTile size="sm" tone="warn"><KeyRound className="size-4" /></IconTile><h2 className="text-[15px] font-semibold">{t('enroll.tokens')}</h2></div>
            <div className="overflow-x-auto">
            <table className="w-full min-w-[540px] text-left text-[14px]">
              <thead className="bg-sunken"><tr className="h-9">
                {(['name', 'group', 'uses', 'expires', 'status'] as const).map((k) => <th key={k} className="px-4 font-normal first:pl-5"><MechLabel>{t('enroll.col.' + k)}</MechLabel></th>)}
              </tr></thead>
              <tbody>
                {list.map((x) => {
                  const st = tokenStatus(x)
                  const on = x.id === sel
                  const g = groupById[x.groupId]
                  return (
                    <tr key={x.id} onClick={() => setSel(x.id)} className={cx('h-14 cursor-pointer border-t border-line transition-colors', on ? 'bg-safety-soft' : 'hover:bg-sunken/60', st !== 'active' && 'text-ink-3')}>
                      <td className="relative pr-4 pl-5">
                        {on && <span className="absolute inset-y-0 left-0 w-[3px] bg-safety" />}
                        <div className={cx('font-medium', st === 'active' && 'text-ink')}>{x.name}</div>
                        <div className="font-mono text-[12px] text-ink-3">{x.code}</div>
                      </td>
                      <td className="px-4">{g.name}<div className="text-[12px] text-ink-3">{siteById[g.siteId].name}</div></td>
                      <td className="px-4">
                        <div className="font-mono text-[13px] tnum">{x.uses}{x.maxUses ? ' / ' + x.maxUses : ''}</div>
                        {x.maxUses && <div className="mt-1 h-1 w-20 overflow-hidden rounded-full bg-sunken"><div className={cx('h-full', x.uses >= x.maxUses ? 'bg-safety' : 'bg-graphite')} style={{ width: Math.min(100, (x.uses / x.maxUses) * 100) + '%' }} /></div>}
                      </td>
                      <td className="px-4 tnum text-[12px]">{x.expiresAt === null ? t('enroll.noExpiry') : fmtAgo(x.expiresAt)}</td>
                      <td className="px-4"><span className="flex items-center gap-2"><Led tone={TONE[st]} size={7} />{t('enroll.status.' + st)}</span></td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
            </div>
          </Card>
          <AgentAccess agent={agent} onDownload={() => agent && releases.download(agent.id)} />
          {tk && <Recent tk={tk} />}
        </div>
        <AnimatePresence mode="wait" initial={false}>
          <motion.div key={tk?.id ?? 'none'} initial={{ opacity: 0, y: 6 }} animate={{ opacity: 1, y: 0 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick, ease: snap }}>
            {tk ? <QrPanel tk={tk} onRevoke={() => void revoke()} agentVersion={agent?.version} /> : <Card className="p-10 text-center text-ink-3">{t('enroll.empty')}</Card>}
          </motion.div>
        </AnimatePresence>
      </div>
      <NewToken open={creating} onClose={() => setCreating(false)} onCreate={(x) => { setList((s) => [x, ...s]); setSel(x.id); setCreating(false); toast({ tone: 'ok', title: t('enroll.form.created', { name: x.name }) }) }} />
      {confirmDialog}
    </div>
  )
}

function QrPanel({ tk, onRevoke, agentVersion }: { tk: Token; onRevoke: () => void; agentVersion?: string }) {
  const { t } = useTranslation()
  const toast = useToast()
  const st = tokenStatus(tk)
  const active = st === 'active'
  const payload = useMemo(() => JSON.stringify(qrPayload(tk)), [tk])
  const g = groupById[tk.groupId]
  const [showPayload, setShowPayload] = useState(false)
  return (
    <Card className="overflow-hidden">
      <div className="card-head">
        <IconTile size="sm"><QrCodeIcon className="size-4" /></IconTile>
        <h2>{t('enroll.qrTitle')}</h2>
        <span className="ml-auto flex items-center gap-2 text-[13px]"><Led tone={TONE[st]} size={7} />{t('enroll.status.' + st)}</span>
      </div>
      <div className="p-5">
        <p className="mb-3 text-[12px] text-safety-ink">{t('enrollExtra.mockPayload')}</p>
        <div className="flex gap-5">
          <div className={cx('relative shrink-0 rounded-[6px] border border-line bg-white p-1.5', !active && 'opacity-30 grayscale')}>
            <QrCode value={payload} size={208} />
            {!active && <span className="absolute inset-0 flex items-center justify-center"><span className="rounded-[4px] bg-graphite px-2.5 py-1 text-[12px] font-bold tracking-[0.08em] text-on-graphite uppercase">{t('enroll.status.' + st)}</span></span>}
          </div>
          <dl className="min-w-0 flex-1 space-y-2.5 text-[13px]">
            <div><dt className="label-mech">{t('enroll.code')}</dt><dd className="font-mono text-[15px] font-semibold tracking-[0.06em]">{tk.code}</dd></div>
            <div><dt className="label-mech">{t('enroll.target')}</dt><dd className="font-medium">{g.name}</dd><dd className="text-[12px] text-ink-3">{siteById[g.siteId].name} · {t('mode.' + g.mode)}</dd></div>
            <div><dt className="label-mech">{t('enroll.wifi')}</dt><dd className="flex items-center gap-1.5 font-mono"><Wifi className="size-3.5 text-ink-3" />{tk.ssid}</dd><dd className="text-[12px] text-ink-3">{tk.includePw ? t('enroll.pwIncluded') : t('enroll.pwNot')}</dd></div>
            <div><dt className="label-mech">{t('enroll.server')}</dt><dd className="flex items-center gap-1.5 truncate font-mono text-[12px]"><Server className="size-3.5 shrink-0 text-ink-3" />{tk.server.replace('https://', '')}</dd></div>
            <div><dt className="label-mech">{t('enroll.agent')}</dt><dd className="font-mono text-[12px]">{agentVersion ?? "—"}</dd></div>
          </dl>
        </div>
        {tk.includePw && active && <p className="mt-4 flex items-start gap-2 rounded-ctl border border-safety/50 bg-safety-soft px-3 py-2 text-[12px] text-safety-ink"><ShieldAlert className="mt-[1px] size-4 shrink-0" />{t('enroll.confidential')}</p>}
        <div className="mt-4 flex flex-wrap gap-2">
          <Button variant="primary" disabled={!active} onClick={() => toast({ tone: 'info', title: t('enrollExtra.mockAction') })}><Printer className="size-4" />{t('enroll.printSheet')}</Button>
          <Button disabled={!active} onClick={() => { navigator.clipboard?.writeText(tk.server + '/enroll/' + tk.code); toast({ tone: 'ok', title: t('common.copied') }) }}><Copy className="size-4" />{t('enroll.copyLink')}</Button>
          {!tk.revoked && <Button variant="ghost" className="ml-auto text-danger" onClick={onRevoke}><Ban className="size-4" />{t('enroll.revoke')}</Button>}
        </div>
      </div>
      <div className="border-t border-line px-5 py-4">
        <MechLabel>{t('enroll.how')}</MechLabel>
        <ol className="mt-2 space-y-2 text-[13px] text-ink-2">
          {[t('enroll.step1'), t('enroll.step2'), t('enroll.step3', { group: g.name })].map((s, i) => (
            <li key={i} className="flex gap-2.5"><span className="flex size-5 shrink-0 items-center justify-center rounded-full bg-graphite font-mono text-[11px] text-on-graphite">{i + 1}</span>{s}</li>
          ))}
        </ol>
        <p className="mt-3 flex items-start gap-1.5 text-[12px] text-ink-3"><Info className="mt-[1px] size-3.5 shrink-0" />{t('enroll.android8')}</p>
      </div>
      <div className="border-t border-line px-5 py-4">
        <MechLabel>{t('enroll.vendor')}</MechLabel>
        <p className="mt-1 text-[12px] text-ink-3">{t('enroll.vendorHint')}</p>
        <div className="mt-2.5 flex flex-wrap gap-2">
          <Button size="sm" disabled={!active} onClick={() => toast({ tone: 'info', title: t('enrollExtra.mockAction') })}><Download className="size-3.5" />{t('enroll.stagenow')}</Button>
          <Button size="sm" disabled={!active} onClick={() => toast({ tone: 'info', title: t('enrollExtra.mockAction') })}><Download className="size-3.5" />{t('enroll.ezconfig')}</Button>
          <Button size="sm" disabled={!active} onClick={() => toast({ tone: 'info', title: t('enrollExtra.mockAction') })}><Download className="size-3.5" />{t('enrollExtra.adbScriptPreview')}</Button>
          <Button size="sm" variant="ghost" className="ml-auto" onClick={() => setShowPayload(!showPayload)}>{t('enroll.payload')}</Button>
        </div>
        {showPayload && <pre className="mt-3 max-h-48 overflow-auto rounded-ctl border border-line bg-sunken p-3 font-mono text-[11px] leading-relaxed text-ink-2">{JSON.stringify(qrPayload(tk), null, 2)}</pre>}
      </div>
    </Card>
  )
}


function AgentAccess({ agent, onDownload }: { agent: import('../../app/releases').Release | undefined; onDownload: () => void }) {
  const { t } = useTranslation()
  return <Card className="p-5">
    <h2 className="text-[16px] font-semibold">{t('enrollExtra.title')}</h2>
    <p className="mt-1 text-[13px] text-ink-2">{t('enrollExtra.manualHint')}</p>
    <div className="mt-4 flex flex-wrap items-center gap-3 border-y border-line py-3">
      <div className="min-w-[180px] flex-1"><MechLabel>{t('enrollExtra.current')}</MechLabel><p className="font-mono text-[15px]">{agent ? 'Cendoryx Agent v'+agent.version : '—'}</p></div>
      <Button disabled={!agent?.file} onClick={onDownload}><Download className="size-4" />{t('enrollExtra.download')}</Button>
      <Link to="/releases" className="text-[13px] font-semibold text-ink-2 underline underline-offset-2 hover:text-ink">{t('enrollExtra.manage')} →</Link>
    </div>
    {!agent?.file && <p className="mt-2 text-[12px] text-safety-ink">{t('enrollExtra.unavailable')}</p>}
    <MechLabel className="mt-5 block">{t('enrollExtra.requirements')}</MechLabel>
    <ul className="mt-2 space-y-1.5 text-[13px] text-ink-2">{(['req1','req2','req3'] as const).map((k,i)=><li key={k} className="flex gap-2"><span className="font-mono text-safety-ink">0{i+1}</span>{t('enrollExtra.'+k)}</li>)}</ul>
    <MechLabel className="mt-5 block">{t('enrollExtra.methods')}</MechLabel>
    <ul className="mt-2 space-y-1 text-[13px] text-ink-2">{(['qr','vendor','manualMode','adb'] as const).map(k=><li key={k}>• {t('enrollExtra.'+k)}</li>)}</ul>
    <code className="mt-2 block rounded-ctl bg-sunken px-3 py-2 font-mono text-[12px]">{t('enrollExtra.adbCommand')}</code>
    <MechLabel className="mt-5 block">{t('enrollExtra.network')}</MechLabel>
    <dl className="mt-2 space-y-1 text-[12px]"><div><dt className="label-mech">{t('enrollExtra.serverUrl')}</dt><dd className="font-mono">{enrollServer}</dd></div><div><dt className="label-mech">{t('enrollExtra.apkEndpoint')}</dt><dd className="break-all font-mono">{enrollServer}/agent/cendoryx-agent-{agent?.version ?? "—"}.apk</dd></div></dl>
    <p className="mt-2 text-[12px] text-ink-3">{t('enrollExtra.connectivity')}</p>
  </Card>
}

function Recent({ tk }: { tk: Token }) {
  const { t } = useTranslation()
  const rows = recentEnrolled(tk)
  if (!tk.uses) return null
  return (
    <Card className="overflow-hidden">
      <div className="card-head"><IconTile size="sm"><Smartphone className="size-4" /></IconTile><h2 className="text-[15px] font-semibold">{t('enroll.recent')}</h2><span className="ml-auto font-mono text-[12px] text-ink-3">{tk.code}</span></div>
      <ul>
        {rows.map(({ d, at }) => (
          <li key={d.id} className="border-b border-line last:border-0">
            <Link to="/devices/$deviceId" params={{ deviceId: d.id }} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-4 py-2.5 hover:bg-sunken/60 sm:px-5">
              <Smartphone className="size-4 text-ink-3" /><AssetTag id={d.id} /><span className="text-[13px] text-ink-2">{d.model}</span>
              <span className="ml-auto tnum text-[12px] text-ink-3">{fmtAgo(at)}</span>
            </Link>
          </li>
        ))}
      </ul>
    </Card>
  )
}

function NewToken({ open, onClose, onCreate }: { open: boolean; onClose: () => void; onCreate: (t: Token) => void }) {
  const { t } = useTranslation()
  const [name, setName] = useState('')
  const [groupId, setGroupId] = useState(groups[0].id)
  const g = groupById[groupId]
  const [includePw, setIncludePw] = useState(true)
  const [days, setDays] = useState<number | 0>(7)
  const [max, setMax] = useState<number | 0>(50)
  const submit = () => {
    const site = siteById[g.siteId]
    const code = g.siteId.toUpperCase() + '-' + g.name.replace(/[^A-Z]/g, '').slice(0, 2).padEnd(2, 'X') + '-' + Math.random().toString(36).slice(2, 6).toUpperCase()
    onCreate({ id: 'n' + Date.now(), name: name.trim() || g.name, code, groupId, ssid: site.ssid, includePw, server: enrollServer, createdAt: NOW, expiresAt: days ? NOW + days * DAY : null, maxUses: max || null, uses: 0, revoked: false })
    setName('')
  }
  return (
    <Modal open={open} onClose={onClose} title={t('enroll.form.title')} footer={<><Button variant="ghost" onClick={onClose}>{t('common.cancel')}</Button><Button variant="primary" onClick={submit}><Plus className="size-4" />{t('common.create')}</Button></>}>
      <div className="space-y-4">
        <FormRow label={t('enroll.form.name')}><input className={inputCls} value={name} onChange={(e) => setName(e.target.value)} placeholder={t('enroll.form.namePh')} /></FormRow>
        <FormRow label={t('enroll.form.group')}>
          <select className={inputCls} value={groupId} onChange={(e) => setGroupId(e.target.value)}>
            {groups.map((x) => <option key={x.id} value={x.id}>{x.name} — {siteById[x.siteId].name}</option>)}
          </select>
        </FormRow>
        <FormRow label={t('enroll.form.ssid')}><div className="flex h-9 items-center gap-2 rounded-ctl border border-line bg-sunken px-3 font-mono text-[13px]"><Lock className="size-3.5 text-ink-3" />{siteById[g.siteId].ssid}</div></FormRow>
        <label className="flex items-center gap-2 text-[14px]"><input type="checkbox" checked={includePw} onChange={(e) => setIncludePw(e.target.checked)} className="size-4 accent-[var(--graphite)]" />{t('enroll.form.includePw')}</label>
        <FormRow label={t('enroll.form.server')}><div className="flex h-9 items-center rounded-ctl border border-line bg-sunken px-3 font-mono text-[13px]">{enrollServer}</div></FormRow>
        <div className="grid grid-cols-2 gap-3">
          <FormRow label={t('enroll.form.expiry')}>
            <select className={inputCls} value={days} onChange={(e) => setDays(Number(e.target.value))}>
              {[1, 7, 30, 90].map((n) => <option key={n} value={n}>{t('common.days', { n })}</option>)}
              <option value={0}>{t('common.never')}</option>
            </select>
          </FormRow>
          <FormRow label={t('enroll.form.maxUses')}>
            <select className={inputCls} value={max} onChange={(e) => setMax(Number(e.target.value))}>
              {[10, 50, 100, 500].map((n) => <option key={n} value={n}>{fmtNum(n)}</option>)}
              <option value={0}>{t('common.unlimited')}</option>
            </select>
          </FormRow>
        </div>
      </div>
    </Modal>
  )
}

