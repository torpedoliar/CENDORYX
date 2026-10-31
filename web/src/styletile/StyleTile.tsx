import { useEffect, useState, type ReactNode } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import {
  Battery, Check, ChevronRight, Download, Lock, MapPin, Moon, Play, Plus, RefreshCw, RotateCcw,
  ScanLine, Search, Smartphone, Sun, Trash2, TriangleAlert, User, X,
} from 'lucide-react'
import {
  AssetTag, Badge, BatteryGauge, Button, Card, Led, MechLabel, RollingCounter, Segmented, Wordmark, cx,
} from '../components/ui'
import { usePrefs } from '../lib/prefs'
import { dur, snap } from '../lib/motion'
import { devices, type DeviceStatus } from '../lib/sample'

const statusLed: Record<DeviceStatus, 'online' | 'warning' | 'danger' | 'offline'> = {
  online: 'online', warning: 'warning', danger: 'danger', offline: 'offline',
}

export function StyleTile() {
  return (
    <div className="min-h-screen">
      <TopBar />
      <main className="mx-auto max-w-[1240px] px-6 pb-24">
        <Hero />
        <Section no="01" title="Color" note="Warm paper base. Safety yellow is an accent fill — never text on white. Status follows ISO 3864 safety signs.">
          <Palette />
        </Section>
        <Section no="02" title="Typography" note="Barlow family, inspired by highway signage. JetBrains Mono for anything a technician reads off a label.">
          <Type />
        </Section>
        <Section no="03" title="Controls & status" note="Graphite is the primary action. Yellow is reserved for factory-floor actions and the active state.">
          <Controls />
        </Section>
        <Section no="04" title="Devices" note="Asset tags, battery gauges and LEDs make state readable at a glance. Select rows to see the bulk bar.">
          <DeviceTable />
        </Section>
        <Section no="05" title="Live signals & commands" note="Motion is mechanical: fast, decisive, no bounce. It exists to report state changes.">
          <LiveRow />
        </Section>
        <Section no="06" title="Danger zone" note="Hazard stripes appear only where an action is destructive. Type-to-confirm plus a 5-second undo window.">
          <HazardZone />
        </Section>
        <Section no="07" title="Operator screen" note="The agent on Zebra / Honeywell handhelds: high contrast, glove-sized targets, scan-first login.">
          <AgentPreview />
        </Section>
      </main>
      <footer className="border-t border-line py-6 text-center">
        <MechLabel>Cendoryx Design System · v0.1 · Clean Industrial</MechLabel>
      </footer>
    </div>
  )
}

function TopBar() {
  const p = usePrefs()
  return (
    <header className="sticky top-0 z-20 border-b border-line bg-paper/85 backdrop-blur">
      <div className="mx-auto flex h-14 max-w-[1240px] items-center gap-4 px-6">
        <Wordmark />
        <span className="hidden h-5 w-px bg-line-strong md:block" />
        <MechLabel className="hidden md:block">Style tile</MechLabel>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          <Segmented
            label="Theme"
            value={p.theme}
            onChange={(theme) => p.set({ theme })}
            options={[
              { value: 'light', label: <><Sun className="size-3.5" />Light</> },
              { value: 'dark', label: <><Moon className="size-3.5" />Dark</> },
            ]}
          />
          <Segmented
            label="Table density"
            value={p.density}
            onChange={(density) => p.set({ density })}
            options={[{ value: 'comfortable', label: 'Comfortable' }, { value: 'compact', label: 'Compact' }]}
          />
          <Segmented
            label="Motion"
            value={p.motion}
            onChange={(motion) => p.set({ motion })}
            options={[{ value: 'full', label: 'Motion' }, { value: 'reduced', label: 'Reduced' }]}
          />
        </div>
      </div>
    </header>
  )
}

function Hero() {
  return (
    <section className="blueprint relative mt-8 overflow-hidden rounded-card border border-line">
      <div className="bg-linear-to-r from-paper via-paper/90 to-paper/40 px-10 py-14">
        <MechLabel className="text-safety-ink">Mobile Device Management · Android · Windows</MechLabel>
        <h1 className="mt-3 font-display text-[64px] leading-[0.95] font-semibold tracking-[0.01em] uppercase">
          Control with<br />confidence.
        </h1>
        <p className="mt-5 max-w-[520px] text-[17px] text-ink-2">
          A calm, precise interface for running thousands of rugged devices across the factory floor.
          Ninety percent quiet. Ten percent safety signal.
        </p>
        <div className="mt-7 flex gap-2.5">
          <Button variant="primary" size="lg"><Plus className="size-4" />Enroll devices</Button>
          <Button size="lg"><Download className="size-4" />Download agent</Button>
        </div>
      </div>
      <div className="absolute top-0 right-0 h-full w-2.5 hazard opacity-90" aria-hidden />
    </section>
  )
}

function Section({ no, title, note, children }: { no: string; title: string; note: string; children: ReactNode }) {
  return (
    <section className="mt-16">
      <div className="mb-5 flex items-end gap-4 border-b border-line pb-3">
        <span className="font-mono text-[13px] text-safety-ink">{no}</span>
        <h2 className="font-display text-[30px] leading-none font-semibold tracking-[0.02em] uppercase">{title}</h2>
        <p className="ml-auto hidden max-w-[460px] text-right text-[13px] text-ink-3 lg:block">{note}</p>
      </div>
      {children}
    </section>
  )
}

function Swatch({ name, token, hex, className, text = 'text-ink' }: { name: string; token: string; hex: string; className: string; text?: string }) {
  return (
    <div className="overflow-hidden rounded-card border border-line bg-surface">
      <div className={cx('flex h-20 items-end p-3', className, text)}>
        <span className="font-mono text-[12px] opacity-80">{hex}</span>
      </div>
      <div className="px-3 py-2.5">
        <div className="text-[14px] font-semibold">{name}</div>
        <div className="font-mono text-[12px] text-ink-3">{token}</div>
      </div>
    </div>
  )
}
function Palette() {
  return (
    <div className="space-y-6">
      <div>
        <MechLabel>Surfaces & ink</MechLabel>
        <div className="mt-2.5 grid grid-cols-2 gap-3 md:grid-cols-6">
          <Swatch name="Paper" token="--paper" hex="#F6F5F2" className="bg-paper" />
          <Swatch name="Surface" token="--surface" hex="#FFFFFF" className="bg-surface" />
          <Swatch name="Sunken" token="--sunken" hex="#EFEEEA" className="bg-sunken" />
          <Swatch name="Line" token="--line-strong" hex="#CBC8BF" className="bg-line-strong" />
          <Swatch name="Ink 2" token="--ink-2" hex="#4D5156" className="bg-ink-2" text="text-surface" />
          <Swatch name="Graphite" token="--graphite" hex="#1F2328" className="bg-graphite" text="text-on-graphite" />
        </div>
      </div>
      <div>
        <MechLabel>Signal — ISO 3864</MechLabel>
        <div className="mt-2.5 grid grid-cols-2 gap-3 md:grid-cols-5">
          <Swatch name="Safety · Accent / Warning" token="--safety" hex="#FFC20E" className="bg-safety" text="text-on-safety" />
          <Swatch name="Safe · Online" token="--ok" hex="#2E7D32" className="bg-ok" text="text-white" />
          <Swatch name="Danger · Stop" token="--danger" hex="#C62828" className="bg-danger" text="text-white" />
          <Swatch name="Information" token="--info" hex="#1565C0" className="bg-info" text="text-white" />
          <Swatch name="Idle · Offline" token="--idle" hex="#9A9EA4" className="bg-idle" text="text-white" />
        </div>
      </div>
    </div>
  )
}

function Type() {
  const rows: [string, string, ReactNode][] = [
    ['Display', 'Barlow Condensed 600 · 48', <span className="font-display text-[48px] leading-none font-semibold uppercase">1,248 devices online</span>],
    ['Heading', 'Barlow 600 · 22', <span className="text-[22px] font-semibold">Warehouse Scanners — Cikarang Plant</span>],
    ['Body', 'Barlow 400 · 15', <span className="text-[15px] text-ink-2">Policy applied to 214 devices. 3 devices are offline and will receive it when they reconnect.</span>],
    ['Label', 'Barlow 600 · 11 · caps', <span className="flex gap-6"><MechLabel>Serial no.</MechLabel><MechLabel>Shift 2</MechLabel><MechLabel>Site: Cikarang</MechLabel></span>],
    ['Data', 'JetBrains Mono · 13', <span className="font-mono text-[13px]">IMEI 356938035643809 · 2026-10-30 22:41:07 WIB</span>],
  ]
  return (
    <Card>
      {rows.map(([n, spec, sample], i) => (
        <div key={n} className={cx('grid grid-cols-[160px_1fr] items-center gap-6 px-5 py-4', i > 0 && 'border-t border-line')}>
          <div>
            <div className="text-[14px] font-semibold">{n}</div>
            <div className="font-mono text-[11px] text-ink-3">{spec}</div>
          </div>
          <div className="min-w-0 truncate">{sample}</div>
        </div>
      ))}
    </Card>
  )
}

function Controls() {
  return (
    <div className="grid gap-4 md:grid-cols-[1.4fr_1fr]">
      <Card className="p-5">
        <MechLabel>Buttons</MechLabel>
        <div className="mt-3 flex flex-wrap items-center gap-2.5">
          <Button variant="primary"><Check className="size-4" />Apply policy</Button>
          <Button><RefreshCw className="size-4" />Sync now</Button>
          <Button variant="safety"><ScanLine className="size-4" />Scan ID card</Button>
          <Button variant="ghost">Cancel</Button>
          <Button variant="danger"><Trash2 className="size-4" />Wipe</Button>
          <Button disabled>Disabled</Button>
        </div>
        <div className="mt-6 flex flex-wrap items-center gap-3">
          <label className="flex h-9 w-72 items-center gap-2 rounded-ctl border border-line-strong bg-surface px-3 focus-within:border-ink">
            <Search className="size-4 text-ink-3" />
            <input className="w-full bg-transparent text-[14px] outline-none placeholder:text-ink-3" placeholder="Search serial, IMEI, employee ID…" />
            <kbd className="rounded-[3px] border border-line px-1.5 font-mono text-[11px] text-ink-3">Ctrl K</kbd>
          </label>
          <Toggle />
        </div>
      </Card>
      <Card className="p-5">
        <MechLabel>Status</MechLabel>
        <div className="mt-3 grid grid-cols-2 gap-x-6 gap-y-3 text-[14px]">
          <span className="flex items-center gap-2.5"><Led tone="online" live />Online</span>
          <span className="flex items-center gap-2.5"><Led tone="warning" />Attention</span>
          <span className="flex items-center gap-2.5"><Led tone="danger" />Violation</span>
          <span className="flex items-center gap-2.5"><Led tone="offline" />Offline</span>
          <span className="flex items-center gap-2.5"><Led tone="busy" />Working…</span>
          <span className="flex items-center gap-2.5"><Led tone="info" />Info</span>
        </div>
        <div className="mt-5 flex flex-wrap gap-2">
          <Badge tone="ok">Compliant</Badge>
          <Badge tone="warn">Low battery</Badge>
          <Badge tone="danger">Policy violation</Badge>
          <Badge tone="info">Kiosk</Badge>
          <Badge>Shared · Login</Badge>
        </div>
      </Card>
    </div>
  )
}
function Toggle() {
  const [on, setOn] = useState(true)
  return (
    <button role="switch" aria-checked={on} onClick={() => setOn(!on)} className="flex items-center gap-2.5 text-[14px]">
      <span className={cx('relative h-[22px] w-10 rounded-full border transition-colors duration-[160ms]', on ? 'border-graphite bg-graphite' : 'border-line-strong bg-sunken')}>
        <motion.span
          className={cx('absolute top-[2px] size-4 rounded-full', on ? 'bg-safety' : 'border border-line-strong bg-surface')}
          animate={{ left: on ? 20 : 2 }}
          transition={{ duration: dur.quick, ease: snap }}
        />
      </span>
      Disable camera
    </button>
  )
}

function DeviceTable() {
  const { density } = usePrefs()
  const [sel, setSel] = useState<string[]>([])
  const row = density === 'compact' ? 'h-[34px]' : 'h-[44px]'
  const all = sel.length === devices.length
  const toggle = (id: string) => setSel((s) => (s.includes(id) ? s.filter((x) => x !== id) : [...s, id]))
  const actions: [typeof Lock, string][] = [[Lock, 'Lock'], [RotateCcw, 'Reboot'], [Smartphone, 'Install app'], [MapPin, 'Move group']]
  return (
    <Card className="relative overflow-hidden pb-16">
      <table className="w-full text-left text-[14px]">
        <thead className="bg-sunken">
          <tr className="h-9 border-b border-line">
            <th className="w-10 pl-4"><Check3 on={all} onClick={() => setSel(all ? [] : devices.map((d) => d.id))} label="Select all" /></th>
            {['Device', 'Status', 'Holder', 'Site / group', 'Battery', 'Last seen'].map((h) => (
              <th key={h} className="px-3 font-normal"><MechLabel>{h}</MechLabel></th>
            ))}
            <th className="w-10" />
          </tr>
        </thead>
        <tbody>
          {devices.map((d) => {
            const on = sel.includes(d.id)
            return (
              <tr key={d.id} className={cx(row, 'group border-b border-line transition-colors duration-[120ms]', on ? 'bg-safety-soft' : 'hover:bg-sunken/60')}>
                <td className="relative pl-4">
                  {on && <span className="absolute inset-y-0 left-0 w-[3px] bg-safety" />}
                  <Check3 on={on} onClick={() => toggle(d.id)} label={'Select ' + d.id} />
                </td>
                <td className="px-3">
                  <div className="flex items-center gap-3">
                    <AssetTag id={d.id} />
                    <span className="text-ink-2">{d.model}</span>
                    {density === 'comfortable' && <span className="font-mono text-[12px] text-ink-3">{d.os}</span>}
                  </div>
                </td>
                <td className="px-3"><span className="flex items-center gap-2"><Led tone={statusLed[d.status]} live={d.status === 'online'} />{d.statusNote}</span></td>
                <td className="px-3">
                  {d.holder ? (
                    <span className="flex items-center gap-2">
                      <span>{d.holder.name}</span>
                      <span className="font-mono text-[12px] text-ink-3">{d.holder.emp}</span>
                    </span>
                  ) : <span className="text-ink-3">— Unassigned</span>}
                </td>
                <td className="px-3 text-ink-2">
                  {d.site}{density === 'comfortable' && <span className="text-ink-3"> · {d.group}</span>}
                </td>
                <td className="px-3"><BatteryGauge level={d.battery} charging={d.charging} /></td>
                <td className="px-3 font-mono text-[12px] text-ink-2">{d.seen}</td>
                <td className="pr-3"><ChevronRight className="size-4 text-ink-3 opacity-0 transition-opacity group-hover:opacity-100" /></td>
              </tr>
            )
          })}
        </tbody>
      </table>
      <div className="absolute inset-x-4 bottom-3 flex h-[46px] items-center justify-center text-[13px] text-ink-3">
        Select one or more rows to open the bulk action bar.
      </div>
      <AnimatePresence>
        {sel.length > 0 && (
          <motion.div
            initial={{ y: 56, opacity: 0 }}
            animate={{ y: 0, opacity: 1 }}
            exit={{ y: 56, opacity: 0 }}
            transition={{ duration: dur.quick, ease: snap }}
            className="absolute inset-x-4 bottom-3 flex items-center gap-3 rounded-card bg-graphite px-4 py-2 text-on-graphite shadow-[0_8px_24px_rgba(0,0,0,.18)]"
          >
            <span className="font-display text-[22px] leading-none font-semibold text-safety tnum dark:text-[#8A5A00]">{sel.length}</span>
            <span className="text-[14px] opacity-80">selected</span>
            <div className="ml-auto flex gap-1">
              {actions.map(([Icon, l]) => (
                <button key={l} className="inline-flex h-8 items-center gap-1.5 rounded-ctl px-3 text-[13px] font-semibold hover:bg-white/10 dark:hover:bg-black/10">
                  <Icon className="size-4" />{l}
                </button>
              ))}
              <button onClick={() => setSel([])} aria-label="Clear selection" className="inline-flex size-8 items-center justify-center rounded-ctl hover:bg-white/10 dark:hover:bg-black/10"><X className="size-4" /></button>
            </div>
          </motion.div>
        )}
      </AnimatePresence>
    </Card>
  )
}
function Check3({ on, onClick, label }: { on: boolean; onClick: () => void; label: string }) {
  return (
    <button
      role="checkbox" aria-checked={on} aria-label={label} onClick={onClick}
      className={cx('flex size-4 items-center justify-center rounded-[3px] border transition-colors duration-[120ms]', on ? 'border-graphite bg-graphite text-safety' : 'border-line-strong bg-surface')}
    >
      {on && <Check className="size-3" strokeWidth={3.5} />}
    </button>
  )
}

function LiveRow() {
  return (
    <div className="grid gap-4 lg:grid-cols-3">
      <LiveCounter />
      <CommandTimeline />
      <BulkProgress />
    </div>
  )
}
function LiveCounter() {
  const [n, setN] = useState(1248)
  useEffect(() => {
    const t = setInterval(() => setN((v) => Math.max(1190, Math.min(1290, v + Math.round((Math.random() - 0.45) * 9)))), 2200)
    return () => clearInterval(t)
  }, [])
  const minis: [string, number, 'warning' | 'danger' | 'offline'][] = [['Attention', 37, 'warning'], ['Violation', 6, 'danger'], ['Offline', 21, 'offline']]
  return (
    <Card className="p-5">
      <div className="flex items-center gap-2"><Led tone="online" live /><MechLabel>Devices online · live</MechLabel></div>
      <RollingCounter value={n} className="mt-3 font-display text-[64px] font-semibold" />
      <div className="mt-1 flex items-center gap-3 text-[13px] text-ink-3">
        <span className="font-mono">of 1,312 enrolled</span>
        <span className="h-3 w-px bg-line-strong" />
        <span>Rolling digits, 360 ms</span>
      </div>
      <div className="mt-5 grid grid-cols-3 border-t border-line pt-4 text-[13px]">
        {minis.map(([l, v, t]) => (
          <div key={l}>
            <div className="flex items-center gap-1.5 text-ink-3"><Led tone={t} size={7} />{l}</div>
            <div className="font-display text-[26px] font-semibold tnum">{v}</div>
          </div>
        ))}
      </div>
    </Card>
  )
}

const STEPS = ['Queued', 'Sent', 'Acknowledged', 'Succeeded'] as const
function CommandTimeline() {
  const [step, setStep] = useState(3)
  const [stamps, setStamps] = useState<string[]>(['22:41:07', '22:41:07', '22:41:09', '22:41:12'])
  const run = () => {
    setStep(0)
    const base = new Date()
    const fmt = (ms: number) => new Date(base.getTime() + ms).toTimeString().slice(0, 8)
    setStamps([fmt(0), '', '', ''])
    ;[600, 1500, 2600].forEach((t, i) =>
      setTimeout(() => {
        setStep(i + 1)
        setStamps((s) => s.map((v, j) => (j === i + 1 ? fmt(t) : v)))
      }, t),
    )
  }
  return (
    <Card className="p-5">
      <div className="flex items-center justify-between">
        <MechLabel>Command · Lock device</MechLabel>
        <Button size="sm" onClick={run}><Play className="size-3.5" />Replay</Button>
      </div>
      <div className="mt-2"><AssetTag id="ZBR-TC52-00417" /></div>
      <ol className="relative mt-5">
        {STEPS.map((s, i) => {
          const done = i <= step
          const current = i === step && step < 3
          return (
            <li key={s} className="relative flex gap-3 pb-4 last:pb-0">
              {i < STEPS.length - 1 && (
                <span className="absolute top-4 left-[7px] h-[calc(100%-8px)] w-[2px] bg-line">
                  <motion.span
                    className="block w-full bg-ok"
                    initial={false}
                    animate={{ height: i < step ? '100%' : '0%' }}
                    transition={{ duration: dur.base, ease: snap }}
                  />
                </span>
              )}
              <span className={cx(
                'relative z-10 mt-0.5 flex size-4 items-center justify-center rounded-full border-2 transition-colors duration-[160ms]',
                done && !current ? 'border-ok bg-ok text-white' : current ? 'border-safety bg-surface' : 'border-line-strong bg-surface',
              )}>
                {done && !current && <Check className="size-2.5" strokeWidth={4} />}
                {current && <span className="size-1.5 rounded-full bg-safety" style={{ animation: 'led-busy 700ms linear infinite' }} />}
              </span>
              <div className="flex flex-1 items-baseline justify-between">
                <span className={cx('text-[14px]', done ? 'font-medium text-ink' : 'text-ink-3')}>{s}</span>
                <span className="font-mono text-[12px] text-ink-3">{stamps[i] || '—'}</span>
              </div>
            </li>
          )
        })}
      </ol>
    </Card>
  )
}

type Seg = 'done' | 'fail' | 'run' | 'wait'
function BulkProgress() {
  const N = 40
  const [segs, setSegs] = useState<Seg[]>(() => Array.from({ length: N }, (_, i) => (i < 31 ? 'done' : i === 31 ? 'fail' : i < 35 ? 'run' : 'wait')))
  const run = () => {
    setSegs(Array(N).fill('wait'))
    let i = 0
    const t = setInterval(() => {
      setSegs((s) => s.map((v, j) => (j < i - 2 ? (v === 'run' ? (j % 17 === 9 ? 'fail' : 'done') : v) : j < i ? 'run' : v)))
      i++
      if (i > N + 3) clearInterval(t)
    }, 70)
  }
  const count = (k: Seg) => segs.filter((s) => s === k).length
  const color: Record<Seg, string> = { done: 'bg-ok', fail: 'bg-danger', run: 'bg-safety', wait: 'bg-sunken border border-line' }
  const legend: [Seg, string][] = [['done', 'Done'], ['run', 'Running'], ['fail', 'Failed'], ['wait', 'Queued']]
  return (
    <Card className="p-5">
      <div className="flex items-center justify-between">
        <MechLabel>Install · WMS Scanner 4.2.0</MechLabel>
        <Button size="sm" onClick={run}><Play className="size-3.5" />Replay</Button>
      </div>
      <div className="mt-2 text-[14px] text-ink-2">Group <b className="font-semibold text-ink">Warehouse Scanners</b> · {N} devices</div>
      <div className="mt-5 flex gap-[3px]" role="progressbar" aria-valuemin={0} aria-valuemax={N} aria-valuenow={count('done')}>
        {segs.map((s, i) => (
          <span key={i} className={cx('h-6 flex-1 rounded-[2px] transition-colors duration-[120ms]', color[s])} style={s === 'run' ? { animation: 'led-busy 700ms linear infinite' } : undefined} />
        ))}
      </div>
      <div className="mt-4 grid grid-cols-4 text-[13px]">
        {legend.map(([k, l]) => (
          <div key={k}>
            <div className="flex items-center gap-1.5 text-ink-3"><span className={cx('size-2 rounded-[2px]', color[k])} />{l}</div>
            <div className="font-display text-[24px] font-semibold tnum">{count(k)}</div>
          </div>
        ))}
      </div>
    </Card>
  )
}

function HazardZone() {
  const target = 'ZBR-MC33-00051'
  const [typed, setTyped] = useState('')
  const [pending, setPending] = useState<number | null>(null)
  const [done, setDone] = useState(false)
  useEffect(() => {
    if (pending === null) return
    if (pending <= 0) { setPending(null); setDone(true); return }
    const t = setTimeout(() => setPending(pending - 1), 1000)
    return () => clearTimeout(t)
  }, [pending])
  const reset = () => { setTyped(''); setDone(false); setPending(null) }
  const fade = { initial: { opacity: 0, y: 6 }, animate: { opacity: 1, y: 0 }, exit: { opacity: 0 }, transition: { duration: dur.quick, ease: snap } }
  return (
    <div className="overflow-hidden rounded-card border border-line bg-surface">
      <div className="hazard h-2" aria-hidden />
      <div className="grid gap-6 p-6 md:grid-cols-[1fr_380px]">
        <div>
          <div className="flex items-center gap-2 text-danger"><TriangleAlert className="size-5" /><span className="text-[18px] font-semibold">Factory reset & wipe</span></div>
          <p className="mt-2 max-w-[520px] text-[14px] text-ink-2">
            Erases all data and removes the device from management until it is re-enrolled. This cannot be reversed
            once the device acknowledges the command.
          </p>
          <ul className="mt-4 space-y-1.5 text-[13px] text-ink-2">
            <li className="flex items-center gap-2"><User className="size-4 text-ink-3" />Last holder: Agus Prasetyo · <span className="font-mono">EMP-09876</span></li>
            <li className="flex items-center gap-2"><Battery className="size-4 text-ink-3" />Battery 66% · online now</li>
          </ul>
        </div>
        <div className="rounded-card border border-line bg-sunken p-4">
          <AnimatePresence mode="wait" initial={false}>
            {done ? (
              <motion.div key="done" {...fade}>
                <div className="flex items-center gap-2 text-[14px] font-semibold"><Led tone="busy" />Wipe command sent</div>
                <p className="mt-1 text-[13px] text-ink-3">Waiting for device acknowledgement…</p>
                <Button size="sm" className="mt-3" onClick={reset}>Reset demo</Button>
              </motion.div>
            ) : pending !== null ? (
              <motion.div key="undo" {...fade}>
                <div className="flex items-center justify-between">
                  <span className="text-[14px] font-semibold">Sending wipe in <span className="font-mono tnum">{pending}s</span></span>
                  <Button size="sm" variant="primary" onClick={() => setPending(null)}><RotateCcw className="size-3.5" />Undo</Button>
                </div>
                <div className="mt-3 h-1.5 overflow-hidden rounded-full bg-line">
                  <motion.div className="h-full bg-danger" initial={{ width: '100%' }} animate={{ width: '0%' }} transition={{ duration: 5, ease: 'linear' }} />
                </div>
              </motion.div>
            ) : (
              <motion.div key="form" {...fade}>
                <label htmlFor="wipe-confirm" className="text-[13px] text-ink-2">Type <span className="font-mono font-medium text-ink">{target}</span> to confirm</label>
                <input
                  id="wipe-confirm"
                  value={typed}
                  onChange={(e) => setTyped(e.target.value.toUpperCase())}
                  spellCheck={false}
                  autoComplete="off"
                  className="mt-2 h-9 w-full rounded-ctl border border-line-strong bg-surface px-3 font-mono text-[13px] outline-none focus:border-danger"
                  placeholder={target}
                />
                <Button variant="danger" className="mt-3 w-full" disabled={typed !== target} onClick={() => setPending(5)}>
                  <Trash2 className="size-4" />Wipe device
                </Button>
              </motion.div>
            )}
          </AnimatePresence>
        </div>
      </div>
    </div>
  )
}

type AgentState = 'idle' | 'scanning' | 'ok'
const BARS = [3, 1, 2, 1, 3, 2, 1, 1, 3, 1, 2, 3, 1, 2, 1, 3, 1, 2]
function AgentPreview() {
  const [state, setState] = useState<AgentState>('idle')
  const scan = () => {
    if (state !== 'idle') return
    setState('scanning')
    setTimeout(() => setState('ok'), 1100)
  }
  return (
    <div className="grid items-center gap-10 md:grid-cols-[auto_1fr]">
      <div className="mx-auto w-[300px] rounded-[30px] border-[10px] border-[#26292D] bg-[#26292D] shadow-[0_18px_40px_rgba(0,0,0,.22)]">
        <div className="flex justify-center pb-1"><span className="h-1 w-14 rounded-full bg-[#3A3E43]" /></div>
        <div className="relative h-[540px] overflow-hidden rounded-[18px] bg-[#F6F5F2] text-[#1A1C1E]">
          <div className="flex items-center justify-between bg-[#1F2328] px-4 py-2 text-[11px] text-white/80">
            <span className="font-mono">07:02</span>
            <span className="font-semibold tracking-[0.1em]">CENDORYX</span>
            <span className="font-mono">82%</span>
          </div>
          <AnimatePresence mode="wait" initial={false}>
            {state === 'ok' ? (
              <motion.div
                key="ok"
                initial={{ opacity: 0 }}
                animate={{ opacity: 1 }}
                exit={{ opacity: 0 }}
                transition={{ duration: dur.quick, ease: snap }}
                className="flex h-[calc(100%-32px)] flex-col items-center justify-center bg-[#2E7D32] px-6 text-center text-white"
              >
                <motion.span
                  initial={{ scale: 0.6 }} animate={{ scale: 1 }} transition={{ duration: dur.base, ease: snap }}
                  className="flex size-20 items-center justify-center rounded-full bg-white text-[#2E7D32]"
                ><Check className="size-11" strokeWidth={3} /></motion.span>
                <div className="mt-5 text-[13px] font-semibold tracking-[0.1em] opacity-80">SHIFT 1 · STARTED 07:02</div>
                <div className="mt-1 font-display text-[34px] leading-tight font-semibold">Budi Santoso</div>
                <div className="font-mono text-[14px] opacity-90">EMP-10482</div>
                <button onClick={() => setState('idle')} className="mt-10 h-12 w-full rounded-[10px] bg-white/15 text-[15px] font-semibold">Reset demo</button>
              </motion.div>
            ) : (
              <motion.div key="idle" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick }} className="flex h-[calc(100%-32px)] flex-col px-5 pt-6 pb-5">
                <div className="text-[11px] font-semibold tracking-[0.1em] text-[#6B6F75]">WAREHOUSE SCANNERS · SHIFT 1</div>
                <div className="mt-1 font-display text-[30px] leading-tight font-semibold">Start your shift</div>
                <p className="mt-1 text-[14px] text-[#4D5156]">Scan the barcode on your employee ID card.</p>
                <div className="relative mt-5 flex h-36 items-center justify-center overflow-hidden rounded-[10px] border-2 border-dashed border-[#CBC8BF] bg-white">
                  <div className="flex gap-[3px]" aria-hidden>
                    {BARS.map((w, i) => <span key={i} className="h-14 bg-[#1A1C1E]" style={{ width: w * 2 }} />)}
                  </div>
                  {state === 'scanning' && (
                    <span className="absolute inset-x-0 top-0 h-full" style={{ animation: 'scan-sweep 550ms linear 2' }}>
                      <span className="block h-[3px] bg-[#C62828] shadow-[0_0_12px_#C62828]" />
                    </span>
                  )}
                </div>
                <div className="mt-auto space-y-2.5">
                  <button
                    onClick={scan}
                    disabled={state === 'scanning'}
                    className="flex h-16 w-full items-center justify-center gap-2.5 rounded-[10px] bg-[#FFC20E] text-[18px] font-bold tracking-[0.04em] text-[#1A1C1E] active:translate-y-px disabled:opacity-80"
                  >
                    <ScanLine className="size-6" />{state === 'scanning' ? 'SCANNING…' : 'SCAN ID CARD'}
                  </button>
                  <button className="h-14 w-full rounded-[10px] border-2 border-[#CBC8BF] bg-white text-[16px] font-semibold">Enter ID manually</button>
                </div>
              </motion.div>
            )}
          </AnimatePresence>
        </div>
      </div>
      <div className="max-w-[460px] space-y-4 text-[14px] text-ink-2">
        <Spec k="Contrast" v="≥ 7:1 on all operator text — readable under factory lighting." />
        <Spec k="Targets" v="Primary 64 px, secondary 56 px. Usable with work gloves." />
        <Spec k="Input" v="Hardware scan trigger (DataWedge / Honeywell) or on-screen button; manual keypad fallback." />
        <Spec k="Feedback" v="Three channels on success: full-screen green, vibration, beep. Failure is red + double buzz." />
        <Spec k="Modes" v="Shared – Login shows this screen. Shared – Anonymous and Dedicated go straight to the kiosk launcher." />
        <Button variant="safety" onClick={scan}><ScanLine className="size-4" />Simulate a scan</Button>
      </div>
    </div>
  )
}
function Spec({ k, v }: { k: string; v: string }) {
  return (
    <div className="grid grid-cols-[96px_1fr] gap-3 border-b border-line pb-3">
      <MechLabel className="pt-0.5">{k}</MechLabel>
      <span>{v}</span>
    </div>
  )
}
