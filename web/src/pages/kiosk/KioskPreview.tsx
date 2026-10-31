import { useEffect, useMemo, useRef, useState } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import { BatteryMedium, LogOut, Wifi } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { LogoMark, cx } from '../../components/ui'
import { dur, snap } from '../../lib/motion'
import { fmtTime } from '../../lib/format'
import { appById, type KioskConfig } from './kioskModel'

const WALL: Record<KioskConfig['wallpaper'], { bg: string; ink: string; tile: string; tileInk: string; line: string }> = {
  paper: { bg: '#F6F5F2', ink: '#1A1C1E', tile: '#FFFFFF', tileInk: '#1A1C1E', line: '#E3E1DB' },
  graphite: { bg: '#1F2328', ink: '#ECEAE5', tile: '#2A2F35', tileInk: '#ECEAE5', line: '#3A3F45' },
  blueprint: { bg: '#F6F5F2', ink: '#1A1C1E', tile: '#FFFFFF', tileInk: '#1A1C1E', line: '#E3E1DB' },
}

/**
 * Pixel-faithful preview of the agent's kiosk launcher (ADR 0013 §2).
 * Uses fixed hex colours on purpose: the device screen does not follow the dashboard theme.
 */
export function KioskPreview({ cfg, tablet, lang, tenantShort }: { cfg: KioskConfig; tablet: boolean; lang: 'en' | 'id'; tenantShort: string }) {
  const { t, i18n } = useTranslation()
  const tl = (k: string, o?: Record<string, unknown>) => i18n.getFixedT(lang)(k, o)
  const [page, setPage] = useState(0)
  const [opening, setOpening] = useState<string | null>(null)
  const [now, setNow] = useState(Date.now())
  useEffect(() => { const id = setInterval(() => setNow(Date.now()), 15000); return () => clearInterval(id) }, [])
  const w = WALL[cfg.wallpaper]
  const cols = tablet ? cfg.columns + 1 : cfg.columns
  const size = !tablet && cfg.tile === 'l' && cfg.columns > 2 ? 'm' : cfg.tile
  const tileH = size === 'l' ? (tablet ? 104 : 118) : tablet ? 84 : 96
  // Tiles per page = columns × rows that actually fit the body height (gap 10, padding 14).
  const bodyRef = useRef<HTMLDivElement>(null)
  const [bodyH, setBodyH] = useState(0)
  useEffect(() => {
    const el = bodyRef.current
    if (!el) return
    const ro = new ResizeObserver(() => setBodyH(el.clientHeight))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  const rowsFit = bodyH ? Math.max(1, Math.floor((bodyH - 28 + 10) / (tileH + 10))) : 3
  const per = cols * rowsFit
  const apps = cfg.apps.map((id) => appById[id]).filter(Boolean)
  const pages = Math.max(1, Math.ceil(apps.length / per))
  const p = Math.min(page, pages - 1)
  const shown = apps.slice(p * per, p * per + per)
  useEffect(() => setPage(0), [cfg.columns, cfg.apps.length, tablet, per])
  const single = cfg.mode === 'single' && apps[0]

  const frame = tablet ? { w: 560, h: 380, r: 22, bezel: 14 } : { w: 290, h: 560, r: 30, bezel: 10 }
  const open = (name: string) => { setOpening(name); setTimeout(() => setOpening(null), 900) }
  void t

  return (
    <div className="mx-auto" style={{ width: frame.w + frame.bezel * 2 }}>
      <div className="relative bg-[#26292D] shadow-[0_18px_40px_rgba(0,0,0,.22)]" style={{ borderRadius: frame.r + frame.bezel, padding: frame.bezel }}>
        {!tablet && <div className="flex justify-center pb-1.5"><span className="h-1 w-14 rounded-full bg-[#3A3E43]" /></div>}
        {!tablet && <span className="absolute top-24 -left-[3px] h-14 w-[4px] rounded-l bg-[#FFC20E]" title="Scan trigger" />}
        <div className="relative flex flex-col overflow-hidden" style={{ width: frame.w, height: frame.h, borderRadius: frame.r - 8, background: w.bg, color: w.ink }}>
          {cfg.wallpaper === 'blueprint' && <div className="blueprint pointer-events-none absolute inset-0 opacity-70" />}
          {/* system bar (locked) */}
          <div className="relative flex h-6 shrink-0 items-center justify-between bg-[#1F2328] px-3 text-[10px] text-white/80">
            <span className="font-mono">{cfg.strip.clock ? fmtTime(now) : ''}</span>
            <span className="flex items-center gap-1.5">
              {cfg.strip.wifi && <Wifi className="size-3" />}
              {cfg.strip.battery && <><BatteryMedium className="size-3.5" /><span className="font-mono">82%</span></>}
            </span>
          </div>
          {/* header */}
          <div className="relative flex shrink-0 items-center gap-2 px-3.5 py-2.5" style={{ borderBottom: '1px solid ' + w.line }}>
            {cfg.showLogo && (
              <span className="flex size-7 items-center justify-center rounded-[5px] bg-[#1F2328] font-display text-[11px] font-semibold text-white" title={tl('kiosk.exitHow')}>{tenantShort}</span>
            )}
            <span className="min-w-0 flex-1">
              <span className="block truncate font-display text-[17px] leading-tight font-semibold uppercase">{cfg.headerTitle || '—'}</span>
              {cfg.strip.operator && <span className="block truncate text-[10px] opacity-70">Budi Santoso · EMP-10482 · {tl('shell.shift', { n: 1 })}</span>}
            </span>
            <span className="opacity-40"><LogoMark size={16} /></span>
          </div>

          {/* body */}
          <div ref={bodyRef} className="relative min-h-0 flex-1">
            {single ? (
              <SingleApp id={single.id} lang={lang} />
            ) : apps.length === 0 ? (
              <div className="flex h-full items-center justify-center px-6 text-center text-[12px] opacity-60">{tl('kiosk.empty')}</div>
            ) : (
              <AnimatePresence mode="wait" initial={false}>
                <motion.div key={p + ':' + cols} initial={{ opacity: 0, x: 12 }} animate={{ opacity: 1, x: 0 }} exit={{ opacity: 0, x: -12 }} transition={{ duration: dur.quick, ease: snap }}
                  className="grid content-start gap-2.5 p-3.5" style={{ gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))` }}>
                  {shown.map((a) => (
                    <motion.button layout key={a.id} onClick={() => open(lang === 'id' ? a.nameId : a.name)} transition={{ duration: dur.base, ease: snap }}
                      className="flex flex-col items-center justify-center gap-2 rounded-[10px] text-center active:scale-[0.97]"
                      style={{ background: w.tile, color: w.tileInk, border: '1px solid ' + w.line, height: tileH, padding: 8 }}>
                      <span className="flex items-center justify-center rounded-[9px] text-white" style={{ background: a.tone, width: size === 'l' ? 46 : 38, height: size === 'l' ? 46 : 38 }}>
                        <a.icon style={{ width: size === 'l' ? 24 : 20, height: size === 'l' ? 24 : 20 }} strokeWidth={2.2} />
                      </span>
                      <span className={cx('leading-tight font-semibold', size === 'l' ? 'text-[13px]' : 'text-[12px]')}>{lang === 'id' ? a.nameId : a.name}</span>
                    </motion.button>
                  ))}
                </motion.div>
              </AnimatePresence>
            )}
            <AnimatePresence>
              {opening && (
                <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick }} className="absolute inset-0 flex items-center justify-center bg-black/55 text-[13px] font-semibold text-white">
                  {tl('kiosk.opening', { app: opening })}
                </motion.div>
              )}
            </AnimatePresence>
          </div>

          {/* footer: pager + end shift */}
          {!single && pages > 1 && (
            <div className="relative flex shrink-0 justify-center gap-1.5 pb-2">
              {Array.from({ length: pages }, (_, i) => (
                <button key={i} aria-label={tl('kiosk.page', { n: i + 1, m: pages })} onClick={() => setPage(i)} className={cx('h-1.5 rounded-full transition-all duration-[160ms]', i === p ? 'w-5 bg-[#FFC20E]' : 'w-1.5')} style={i === p ? undefined : { background: w.line }} />
              ))}
            </div>
          )}
          {cfg.strip.endShift && (
            <div className="relative shrink-0 p-3 pt-1">
              <button className="flex h-11 w-full items-center justify-center gap-2 rounded-[9px] text-[13px] font-bold tracking-[0.04em] uppercase" style={{ border: '2px solid ' + w.line, background: w.tile, color: w.tileInk }}>
                <LogOut className="size-4" />{tl('kiosk.endShift')}
              </button>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

function SingleApp({ id, lang }: { id: string; lang: 'en' | 'id' }) {
  const a = appById[id]
  const rows = useMemo(() => ['PO-24-10-3381', 'PO-24-10-3379', 'PO-24-10-3374', 'PO-24-10-3370'], [])
  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center gap-2 px-3.5 py-2.5 text-white" style={{ background: a.tone }}>
        <a.icon className="size-4" /><span className="text-[13px] font-semibold">{lang === 'id' ? a.nameId : a.name}</span>
        <span className="ml-auto rounded-[3px] bg-white/20 px-1.5 py-0.5 font-mono text-[9px] tracking-wider">KIOSK</span>
      </div>
      <div className="flex-1 space-y-2 p-3">
        {rows.map((r, i) => (
          <div key={r} className="flex items-center gap-2 rounded-[8px] border border-black/10 bg-white px-3 py-2.5 text-[#1A1C1E]">
            <span className="font-mono text-[11px]">{r}</span>
            <span className="ml-auto h-1.5 w-12 overflow-hidden rounded-full bg-[#EFEEEA]"><span className="block h-full bg-[#2E7D32]" style={{ width: 90 - i * 22 + '%' }} /></span>
          </div>
        ))}
      </div>
    </div>
  )
}
