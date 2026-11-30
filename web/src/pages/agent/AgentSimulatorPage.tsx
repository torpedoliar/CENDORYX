import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { AnimatePresence, motion } from 'motion/react'
import { ArrowRight, CircleAlert, CircleCheck, RotateCcw, ScanLine, ShieldX, UserX, Wifi, WifiOff } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { AssetTag, Badge, Button, Card, Led, MechLabel, Segmented, cx } from '../../components/ui'
import { PageHeader } from '../../components/ui2'
import { NOW, devices, groupById, operators, shiftAt, siteById, tenant, type Operator } from '../../mock/data'
import { fmtTime } from '../../lib/format'
import { dur, snap } from '../../lib/motion'
import { useToast } from '../../app/toast'
import { DeviceFrame, KioskPreview, SystemBar, WALL } from '../kiosk/KioskPreview'
import { kioskProfiles } from '../kiosk/kioskModel'
import { BlockedScreen, EndShiftSheet, EndedScreen, EnrollScreen, ErrorScreen, LoginScreen, RemoteConsentScreen, SuccessScreen } from './AgentScreens'

type Screen =
  | { k: 'login' }
  | { k: 'success'; op: Operator; at: number; prevDevice?: string }
  | { k: 'error'; title: string; body: string }
  | { k: 'kiosk'; op: Operator; since: number; confirmEnd?: boolean }
  | { k: 'ended' }
  | { k: 'enroll' }
  | { k: 'blocked'; kind: 'app' | 'site' }
  | { k: 'remote' }
type Preview = 'enroll' | 'blockedApp' | 'blockedSite' | 'remote'
type Ev = { id: number; at: number; type: 'login' | 'logout' | 'login_rejected' | 'session_closed'; text: string; queued: boolean }
type Scenario = 'valid' | 'holding' | 'wrongSite' | 'unknown'

/** Shared · Login devices that are free right now — the simulator plays one of them. */
const candidates = devices.filter((d) => d.mode === 'shared_login' && !d.holderId && d.status !== 'offline').slice(0, 6)

export function AgentSimulatorPage() {
  const { t, i18n } = useTranslation()
  const toast = useToast()
  const [deviceId, setDeviceId] = useState(candidates[0]?.id ?? devices[0].id)
  const d = devices.find((x) => x.id === deviceId)!
  const g = groupById[d.groupId]
  const kiosk = kioskProfiles.find((k) => k.groupIds.includes(g.id)) ?? kioskProfiles[0]
  const shift = shiftAt(NOW)

  const [screen, setScreen] = useState<Screen>({ k: 'login' })
  const [scanning, setScanning] = useState(false)
  const [offline, setOffline] = useState(false)
  const [allowLang, setAllowLang] = useState(true)
  const [beep, setBeep] = useState(true)
  const [lang, setLang] = useState<'en' | 'id'>((i18n.language as 'en' | 'id') ?? 'en')
  const [events, setEvents] = useState<Ev[]>([])
  const seq = useRef(0)
  const used = useRef(new Set<string>())

  const pools = useMemo(() => {
    const here = operators.filter((o) => o.siteId === d.siteId && !devices.some((x) => x.holderId === o.id))
    const holding = devices.filter((x) => x.siteId === d.siteId && x.mode === 'shared_login' && x.holderId && x.id !== d.id)
    const elsewhere = operators.filter((o) => o.siteId !== d.siteId)
    return { here, holding, elsewhere }
  }, [d])

  const log = useCallback((type: Ev['type'], text: string) => {
    setEvents((s) => [{ id: ++seq.current, at: Date.now(), type, text, queued: offline }, ...s].slice(0, 30))
  }, [offline])

  // reconnect → flush queued events
  const prevOffline = useRef(offline)
  useEffect(() => {
    if (prevOffline.current && !offline) {
      const n = events.filter((e) => e.queued).length
      if (n) { setEvents((s) => s.map((e) => ({ ...e, queued: false }))); toast({ tone: 'ok', title: t('sim.flushed', { n }) }) }
    }
    prevOffline.current = offline
  }, [offline, events, t, toast])

  const feedback = (ok: boolean) => {
    if (!beep) return
    try {
      const ctx = new AudioContext()
      const tone = (f: number, at: number, len: number) => { const o = ctx.createOscillator(); const gn = ctx.createGain(); o.frequency.value = f; o.type = 'square'; gn.gain.value = 0.04; o.connect(gn).connect(ctx.destination); o.start(ctx.currentTime + at); o.stop(ctx.currentTime + at + len) }
      if (ok) tone(1760, 0, 0.09); else { tone(220, 0, 0.12); tone(220, 0.18, 0.12) }
    } catch { /* audio not available */ }
  }

  const loginAs = (op: Operator, prevDevice?: string) => {
    const at = Date.now()
    feedback(true)
    if (op.lang && allowLang) setLang(op.lang)
    setScreen({ k: 'success', op, at, prevDevice })
    if (prevDevice) log('session_closed', `${prevDevice} · ${op.emp} — closed by login elsewhere`)
    log('login', `${op.emp} ${op.name} → ${d.id} · Shift ${shift}`)
  }
  const reject = (title: string, body: string, emp: string) => {
    feedback(false)
    setScreen({ k: 'error', title, body })
    log('login_rejected', `${emp} → ${d.id} · ${title}`)
  }

  const tl = i18n.getFixedT(lang)
  const run = (sc: Scenario) => {
    if (screen.k !== 'login') { toast({ tone: 'info', title: t('sim.busy') }); return }
    setScanning(true)
    setTimeout(() => {
      setScanning(false)
      if (sc === 'valid') {
        const op = pools.here.find((o) => !used.current.has(o.id)) ?? pools.here[0]
        used.current.add(op.id)
        loginAs(op)
      } else if (sc === 'holding') {
        const other = pools.holding[used.current.size % pools.holding.length]
        const op = operators.find((o) => o.id === other.holderId)!
        loginAs(op, other.id)
      } else if (sc === 'wrongSite') {
        const op = pools.elsewhere[3]
        reject(tl('agent.errSite'), tl('agent.errSiteBody', { name: op.name, site: siteById[op.siteId].name, here: siteById[d.siteId].name }), op.emp)
      } else {
        reject(tl('agent.errUnknown'), tl('agent.errUnknownBody', { emp: 'EMP-99999' }), 'EMP-99999')
      }
    }, 1100)
  }
  const manual = (emp: string) => {
    const op = operators.find((o) => o.emp === emp)
    if (!op) return reject(tl('agent.errUnknown'), tl('agent.errUnknownBody', { emp }), emp)
    if (op.siteId !== d.siteId) return reject(tl('agent.errSite'), tl('agent.errSiteBody', { name: op.name, site: siteById[op.siteId].name, here: siteById[d.siteId].name }), emp)
    const holding = devices.find((x) => x.holderId === op.id && x.id !== d.id)
    loginAs(op, holding?.id)
  }
  const endShift = () => {
    if (screen.k !== 'kiosk') return
    log('logout', `${screen.op.emp} ${screen.op.name} ← ${d.id}`)
    setScreen({ k: 'ended' })
  }
  const toKiosk = useCallback(() => setScreen((s) => (s.k === 'success' ? { k: 'kiosk', op: s.op, since: s.at } : s)), [])
  const toLogin = useCallback(() => { setScreen({ k: 'login' }); setLang((i18n.language as 'en' | 'id') ?? 'en') }, [i18n.language])
  const reset = () => { setScreen({ k: 'login' }); setEvents([]); used.current.clear(); setLang((i18n.language as 'en' | 'id') ?? 'en') }

  const preview = (p: Preview) => {
    if (screen.k === 'kiosk' || screen.k === 'success') { toast({ tone: 'info', title: t('sim.busy') }); return }
    setScreen(p === 'enroll' ? { k: 'enroll' } : p === 'remote' ? { k: 'remote' } : { k: 'blocked', kind: p === 'blockedApp' ? 'app' : 'site' })
  }
  const previewing = screen.k === 'enroll' || screen.k === 'blocked' || screen.k === 'remote'

  const trigger = screen.k === 'login' ? () => run('valid') : undefined
  const op = screen.k === 'kiosk' ? screen.op : null

  return (
    <div className="pb-8">
      <PageHeader title={t('sim.title')} subtitle={t('sim.subtitle')} actions={<Badge tone="warn">{t('sim.preview')}</Badge>} />
      <div className="mx-6 mb-4 flex items-center gap-2 rounded-card border border-safety/50 bg-safety-soft px-4 py-2.5 text-[13px] text-safety-ink" role="note">
        <CircleAlert aria-hidden className="size-4 shrink-0" />
        <span>{t('sim.previewNotice')}</span>
      </div>
      <div className="grid gap-4 px-6 xl:grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)]">
        {/* controls */}
        <div className="space-y-4">
          <Card className="p-5">
            <MechLabel>{t('sim.device')}</MechLabel>
            <div className="mt-2 space-y-1.5">
              {candidates.map((c) => (
                <button key={c.id} onClick={() => { setDeviceId(c.id); reset() }} aria-pressed={c.id === deviceId}
                  className={cx('flex w-full items-center gap-2.5 rounded-ctl border px-3 py-2 text-left', c.id === deviceId ? 'border-graphite ring-1 ring-graphite' : 'border-line hover:border-line-strong')}>
                  <AssetTag id={c.id} /><span className="truncate text-[13px] text-ink-2">{c.model}</span>
                  <span className="ml-auto truncate text-[12px] text-ink-3">{groupById[c.groupId].name}</span>
                </button>
              ))}
            </div>
            <div className="mt-4 grid grid-cols-2 gap-3">
              <div className="flex flex-col gap-1.5">
                <MechLabel>{t('sim.network')}</MechLabel>
                <Segmented label={t('sim.network')} value={offline ? 'off' : 'on'} onChange={(v) => setOffline(v === 'off')}
                  options={[{ value: 'on', label: <><Wifi className="size-3.5" />{t('sim.online')}</> }, { value: 'off', label: <><WifiOff className="size-3.5" />{t('sim.offline')}</> }]} />
              </div>
              <div className="flex flex-col gap-2 pt-5 text-[13px]">
                <Check label={t('sim.langToggle')} on={allowLang} onChange={setAllowLang} />
                <Check label={t('sim.sound')} on={beep} onChange={setBeep} />
              </div>
            </div>
          </Card>
          <Card className="p-5">
            <MechLabel>{t('sim.scenarios')}</MechLabel>
            <div className="mt-2 grid gap-2">
              <ScenarioBtn icon={<CircleCheck className="size-4 text-ok" />} label={t('sim.scenario.valid')} onClick={() => run('valid')} disabled={screen.k !== 'login'} kbd="trigger" />
              <ScenarioBtn icon={<CircleAlert className="size-4 text-safety-ink" />} label={t('sim.scenario.holding')} onClick={() => run('holding')} disabled={screen.k !== 'login'} />
              <ScenarioBtn icon={<ShieldX className="size-4 text-danger" />} label={t('sim.scenario.wrongSite')} onClick={() => run('wrongSite')} disabled={screen.k !== 'login'} />
              <ScenarioBtn icon={<UserX className="size-4 text-danger" />} label={t('sim.scenario.unknown')} onClick={() => run('unknown')} disabled={screen.k !== 'login'} />
            </div>
            <div className="mt-4 rounded-ctl border border-line bg-sunken px-3 py-2.5 text-[12px] text-ink-2">
              <span className="label-mech">{t('sim.feedback')}</span>
              <p className="mt-1">{t('sim.feedbackBody')}</p>
            </div>
          </Card>
          <Card className="p-5">
            <MechLabel>{t('sim.otherScreens')}</MechLabel>
            <div className="mt-2 grid gap-2">
              {(['enroll', 'blockedApp', 'blockedSite', 'remote'] as const).map((p) => (
                <button key={p} onClick={() => preview(p)} className="flex items-center gap-2.5 rounded-ctl border border-line bg-surface px-3 py-2.5 text-left text-[14px] hover:border-line-strong">
                  <span className="flex-1">{t(`sim.screen.${p}`)}</span>
                  {p !== 'enroll' && <Badge tone="warn">{t('sim.preview')}</Badge>}
                </button>
              ))}
              {previewing && <Button size="sm" variant="ghost" onClick={toLogin}>{t('sim.backToLogin')}</Button>}
            </div>
            <p className="mt-3 text-[12px] text-ink-3">{t('sim.otherHint')}</p>
          </Card>
        </div>

        {/* device */}
        <div className="flex flex-col items-center">
          {screen.k === 'kiosk' ? (
            <div className="relative">
              <KioskPreview cfg={kiosk.config} tablet={false} lang={lang} tenantShort={tenant.short} offline={offline}
                operator={{ name: screen.op.name, emp: screen.op.emp, shift }} onEndShift={() => setScreen({ ...screen, confirmEnd: true })} />
              <AnimatePresence>
                {screen.confirmEnd && (
                  <div className="pointer-events-none absolute inset-0 flex justify-center">
                    <div className="pointer-events-auto relative mt-[36px] h-[560px] w-[290px] overflow-hidden rounded-[22px]">
                      <EndShiftSheet lang={lang} name={screen.op.name} since={screen.since} onConfirm={endShift} onCancel={() => setScreen({ ...screen, confirmEnd: false })} />
                    </div>
                  </div>
                )}
              </AnimatePresence>
            </div>
          ) : (
            <DeviceFrame tablet={false} bg={WALL.paper.bg} ink={WALL.paper.ink} onTrigger={trigger}>
              <SystemBar offline={offline} />
              <div className="relative min-h-0 flex-1">
                <AnimatePresence mode="wait" initial={false}>
                  <motion.div key={screen.k} className="absolute inset-0" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick, ease: snap }}>
                    {screen.k === 'login' && <LoginScreen lang={lang} groupName={g.name} shift={shift} offline={offline} scanning={scanning} allowLangToggle={allowLang} onLang={setLang} onScan={() => run('valid')} onManual={manual} />}
                    {screen.k === 'success' && <SuccessScreen lang={lang} name={screen.op.name} emp={screen.op.emp} shift={shift} at={screen.at} offline={offline} prevDevice={screen.prevDevice} onContinue={toKiosk} />}
                    {screen.k === 'error' && <ErrorScreen lang={lang} title={screen.title} body={screen.body} onRetry={() => setScreen({ k: 'login' })} />}
                    {screen.k === 'ended' && <EndedScreen lang={lang} onDone={toLogin} />}
                    {screen.k === 'enroll' && <EnrollScreen lang={lang} org={tenant.name} onDone={toLogin} />}
                    {screen.k === 'blocked' && <BlockedScreen lang={lang} kind={screen.kind} org={tenant.short} target={screen.kind === 'app' ? 'YouTube' : 'social.example.com'} onBack={toLogin} />}
                    {screen.k === 'remote' && <RemoteConsentScreen lang={lang} admin="Rina (IT Helpdesk)" onDone={toLogin} />}
                  </motion.div>
                </AnimatePresence>
              </div>
            </DeviceFrame>
          )}
          <div className="mt-3 flex items-center gap-2 text-[12px] text-ink-3">
            <AssetTag id={d.id} /><span>{siteById[d.siteId].name} · {g.name}</span>
          </div>
          {op && <div className="mt-1 text-[12px] text-ink-3">{t('sim.pref', { l: op.lang ? op.lang.toUpperCase() : t('sim.prefNone') })}</div>}
        </div>

        {/* event log */}
        <Card className="flex flex-col overflow-hidden">
          <div className="flex items-center gap-2 border-b border-line px-5 py-3">
            <h2 className="text-[15px] font-semibold">{t('sim.events')}</h2>
            <Button size="sm" variant="ghost" className="ml-auto" onClick={reset}><RotateCcw className="size-3.5" />{t('sim.reset')}</Button>
          </div>
          <p className="border-b border-line px-5 py-2 text-[12px] text-ink-3">{t('sim.eventsHint')}</p>
          <ol className="max-h-[520px] flex-1 overflow-y-auto">
            {events.length === 0 && <li className="flex items-center gap-2 px-5 py-8 text-[13px] text-ink-3"><ScanLine className="size-4" />{t('sim.noEvents')}</li>}
            <AnimatePresence initial={false}>
              {events.map((e) => (
                <motion.li key={e.id} layout initial={{ opacity: 0, y: -8 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: dur.quick, ease: snap }} className="flex gap-3 border-b border-line px-5 py-2.5">
                  <span className="mt-1.5"><Led tone={e.type === 'login' ? 'online' : e.type === 'logout' ? 'offline' : e.type === 'session_closed' ? 'warning' : 'danger'} size={7} /></span>
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <span className="font-mono text-[12px] font-semibold">{e.type}</span>
                      {e.queued ? <Badge tone="warn">{t('sim.queued')}</Badge> : <Badge tone="ok">{t('sim.sent')}</Badge>}
                      <span className="ml-auto font-mono text-[11px] text-ink-3">{fmtTime(e.at, true)}</span>
                    </div>
                    <div className="mt-0.5 truncate font-mono text-[12px] text-ink-2">{e.text}</div>
                  </div>
                </motion.li>
              ))}
            </AnimatePresence>
          </ol>
          <Link to="/custody" className="flex items-center gap-1.5 border-t border-line px-5 py-3 text-[13px] font-medium text-ink-2 hover:text-ink">{t('sim.openCustody')}<ArrowRight className="size-3.5" /></Link>
        </Card>
      </div>
    </div>
  )
}

function ScenarioBtn({ icon, label, onClick, disabled, kbd }: { icon: ReactNode; label: string; onClick: () => void; disabled?: boolean; kbd?: string }) {
  return (
    <button onClick={onClick} disabled={disabled} className="flex items-center gap-2.5 rounded-ctl border border-line bg-surface px-3 py-2.5 text-left text-[14px] hover:border-line-strong disabled:opacity-45">
      {icon}<span className="flex-1">{label}</span>{kbd && <span className="h-3 w-1.5 rounded-l bg-safety" title="Side scan trigger" />}
    </button>
  )
}
function Check({ label, on, onChange }: { label: string; on: boolean; onChange: (v: boolean) => void }) {
  return (
    <label className="flex cursor-pointer items-center gap-2">
      <input type="checkbox" checked={on} onChange={(e) => onChange(e.target.checked)} className="size-4 accent-[var(--graphite)]" />{label}
    </label>
  )
}

