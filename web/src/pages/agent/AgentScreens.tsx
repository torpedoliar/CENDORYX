import { useEffect, useState } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import { Ban, Check, Delete, Info, LogOut, MonitorUp, ScanLine, X } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { cx } from '../../components/ui'
import { dur, snap } from '../../lib/motion'
import { fmtTime } from '../../lib/format'

/** Operator-facing agent screens. Fixed colours (≥ 7:1 contrast), glove-sized targets (design-system §8). */
const C = { bg: '#F6F5F2', ink: '#1A1C1E', ink2: '#4D5156', ink3: '#6B6F75', line: '#CBC8BF', safety: '#FFC20E', ok: '#2E7D32', danger: '#C62828', graphite: '#1F2328' }
const BARS = [3, 1, 2, 1, 3, 2, 1, 1, 3, 1, 2, 3, 1, 2, 1, 3, 1, 2]
const fade = { initial: { opacity: 0 }, animate: { opacity: 1 }, exit: { opacity: 0 }, transition: { duration: dur.quick, ease: snap } }

export type LoginProps = {
  lang: 'en' | 'id'; groupName: string; shift: number; offline: boolean; scanning: boolean
  allowLangToggle: boolean; onLang: (l: 'en' | 'id') => void
  onScan: () => void; onManual: (emp: string) => void
}

export function LoginScreen(p: LoginProps) {
  const { i18n } = useTranslation()
  const tl = i18n.getFixedT(p.lang)
  const [keypad, setKeypad] = useState(false)
  return (
    <div className="relative flex h-full flex-col" style={{ background: C.bg, color: C.ink }}>
      <AnimatePresence mode="wait" initial={false}>
        {keypad ? (
          <motion.div key="kp" {...fade} className="flex h-full flex-col">
            <Keypad lang={p.lang} onCancel={() => setKeypad(false)} onSubmit={(v) => { setKeypad(false); p.onManual(v) }} />
          </motion.div>
        ) : (
          <motion.div key="scan" {...fade} className="flex h-full flex-col px-5 pt-5 pb-4">
            <div className="flex items-start gap-2">
              <div className="min-w-0 flex-1 text-[11px] font-semibold tracking-[0.1em] uppercase" style={{ color: C.ink3 }}>{tl('agent.groupShift', { group: p.groupName, n: p.shift })}</div>
              {p.allowLangToggle && (
                <div className="flex overflow-hidden rounded-[6px] border-2 text-[11px] font-bold" style={{ borderColor: C.line }}>
                  {(['en', 'id'] as const).map((l) => (
                    <button key={l} onClick={() => p.onLang(l)} className="px-2 py-1 uppercase" style={l === p.lang ? { background: C.graphite, color: '#fff' } : undefined}>{l}</button>
                  ))}
                </div>
              )}
            </div>
            <div className="mt-1 font-display text-[30px] leading-tight font-semibold">{tl('agent.start')}</div>
            <p className="mt-1 text-[14px]" style={{ color: C.ink2 }}>{tl('agent.scanHint')}</p>
            <div className="relative mt-4 flex h-32 items-center justify-center overflow-hidden rounded-[10px] border-2 border-dashed bg-white" style={{ borderColor: C.line }}>
              <div className="flex gap-[3px]" aria-hidden>{BARS.map((w, i) => <span key={i} className="h-12" style={{ width: w * 2, background: C.ink }} />)}</div>
              {p.scanning && (
                <span className="absolute inset-x-0 top-0 h-full" style={{ animation: 'scan-sweep 550ms linear 2' }}>
                  <span className="block h-[3px]" style={{ background: C.danger, boxShadow: '0 0 12px ' + C.danger }} />
                </span>
              )}
            </div>
            {p.offline && (
              <div className="mt-3 flex items-center gap-2 rounded-[8px] px-3 py-2 text-[12px] font-semibold" style={{ background: '#FFF4CC', color: '#8A5A00' }}>
                <Info className="size-4 shrink-0" />{tl('agent.offline')}
              </div>
            )}
            <div className="mt-auto space-y-2.5">
              <button onClick={p.onScan} disabled={p.scanning}
                className="flex h-16 w-full items-center justify-center gap-2.5 rounded-[10px] text-[18px] font-bold tracking-[0.04em] uppercase active:translate-y-px disabled:opacity-80"
                style={{ background: C.safety, color: C.ink }}>
                <ScanLine className="size-6" />{p.scanning ? tl('agent.scanning') : tl('agent.scanBtn')}
              </button>
              <button onClick={() => setKeypad(true)} className="h-14 w-full rounded-[10px] border-2 bg-white text-[16px] font-semibold" style={{ borderColor: C.line }}>{tl('agent.manual')}</button>
              <p className="text-center text-[11px]" style={{ color: C.ink3 }}>{tl('agent.triggerHint')}</p>
            </div>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  )
}

function Keypad({ lang, onCancel, onSubmit }: { lang: 'en' | 'id'; onCancel: () => void; onSubmit: (v: string) => void }) {
  const { i18n } = useTranslation()
  const tl = i18n.getFixedT(lang)
  const [v, setV] = useState('')
  const press = (k: string) => setV((s) => (s.length < 6 ? s + k : s))
  return (
    <div className="flex h-full flex-col px-4 pt-4 pb-3">
      <div className="text-[13px] font-semibold" style={{ color: C.ink2 }}>{tl('agent.enterId')}</div>
      <div className="mt-2 flex h-14 items-center rounded-[10px] border-2 bg-white px-3 font-mono text-[22px] tracking-[0.08em]" style={{ borderColor: C.ink }}>
        <span style={{ color: C.ink3 }}>EMP-</span><span>{v}</span><span className="ml-0.5 h-6 w-[2px]" style={{ background: C.ink, animation: 'led-busy 1s steps(1) infinite' }} />
      </div>
      <div className="mt-3 grid flex-1 grid-cols-3 gap-2">
        {['1', '2', '3', '4', '5', '6', '7', '8', '9'].map((k) => (
          <button key={k} onClick={() => press(k)} className="rounded-[10px] border-2 bg-white font-display text-[26px] font-semibold active:bg-[#EFEEEA]" style={{ borderColor: C.line }}>{k}</button>
        ))}
        <button onClick={() => setV((s) => s.slice(0, -1))} aria-label="Delete" className="flex items-center justify-center rounded-[10px] border-2 bg-white" style={{ borderColor: C.line }}><Delete className="size-6" /></button>
        <button onClick={() => press('0')} className="rounded-[10px] border-2 bg-white font-display text-[26px] font-semibold" style={{ borderColor: C.line }}>0</button>
        <button onClick={() => v.length >= 4 && onSubmit('EMP-' + v)} disabled={v.length < 4} className="rounded-[10px] text-[18px] font-bold disabled:opacity-40" style={{ background: C.safety, color: C.ink }}>{tl('agent.ok')}</button>
      </div>
      <button onClick={onCancel} className="mt-2 h-11 text-[14px] font-semibold" style={{ color: C.ink2 }}>{tl('agent.cancel')}</button>
    </div>
  )
}

export function SuccessScreen({ lang, name, emp, shift, at, offline, prevDevice, onContinue }: { lang: 'en' | 'id'; name: string; emp: string; shift: number; at: number; offline: boolean; prevDevice?: string; onContinue: () => void }) {
  const { i18n } = useTranslation()
  const tl = i18n.getFixedT(lang)
  useEffect(() => { const id = setTimeout(onContinue, 2600); return () => clearTimeout(id) }, [onContinue])
  return (
    <button onClick={onContinue} className="flex h-full w-full flex-col items-center justify-center px-6 text-center text-white" style={{ background: C.ok }}>
      <motion.span initial={{ scale: 0.6 }} animate={{ scale: 1 }} transition={{ duration: dur.base, ease: snap }} className="flex size-20 items-center justify-center rounded-full bg-white" style={{ color: C.ok }}>
        <Check className="size-11" strokeWidth={3} />
      </motion.span>
      <div className="mt-5 text-[12px] font-semibold tracking-[0.1em] uppercase opacity-85">{tl('agent.welcome', { n: shift, time: fmtTime(at) })}</div>
      <div className="mt-1 font-display text-[32px] leading-tight font-semibold">{name}</div>
      <div className="font-mono text-[14px] opacity-90">{emp}</div>
      {prevDevice && <div className="mt-4 rounded-[8px] bg-white/15 px-3 py-2 text-[12px]">{tl('agent.prevEnded', { device: prevDevice })}</div>}
      {offline && <div className="mt-3 rounded-[8px] bg-black/20 px-3 py-2 text-[12px]">{tl('agent.verifiedOffline')}</div>}
      <span className="mt-8 text-[12px] opacity-70">{tl('agent.tapContinue')}</span>
      <span className="absolute inset-x-0 bottom-0 h-1 origin-left bg-white/50" style={{ animation: 'grow-x 2.6s linear forwards' }} />
    </button>
  )
}

export function ErrorScreen({ lang, title, body, onRetry }: { lang: 'en' | 'id'; title: string; body: string; onRetry: () => void }) {
  const { i18n } = useTranslation()
  const tl = i18n.getFixedT(lang)
  return (
    <motion.div initial={{ x: 0 }} animate={{ x: [0, -8, 8, -6, 6, 0] }} transition={{ duration: 0.36 }} className="flex h-full flex-col items-center justify-center px-6 text-center text-white" style={{ background: C.danger }}>
      <span className="flex size-20 items-center justify-center rounded-full bg-white" style={{ color: C.danger }}><X className="size-11" strokeWidth={3} /></span>
      <div className="mt-5 font-display text-[28px] leading-tight font-semibold uppercase">{title}</div>
      <p className="mt-2 text-[14px] opacity-95">{body}</p>
      <button onClick={onRetry} className="mt-8 h-14 w-full rounded-[10px] bg-white text-[16px] font-bold uppercase" style={{ color: C.danger }}>{tl('agent.tryAgain')}</button>
    </motion.div>
  )
}

export function EndShiftSheet({ lang, name, since, onConfirm, onCancel }: { lang: 'en' | 'id'; name: string; since: number; onConfirm: () => void; onCancel: () => void }) {
  const { i18n } = useTranslation()
  const tl = i18n.getFixedT(lang)
  const ms = Date.now() - since
  const durLabel = Math.floor(ms / 3600_000) + 'h ' + String(Math.max(1, Math.round((ms % 3600_000) / 60_000))).padStart(2, '0') + 'm'
  return (
    <motion.div className="absolute inset-0 z-10 flex items-end bg-black/50" {...fade}>
      <motion.div initial={{ y: 40 }} animate={{ y: 0 }} transition={{ duration: dur.base, ease: snap }} className="w-full rounded-t-[16px] p-5" style={{ background: C.bg, color: C.ink }}>
        <div className="flex items-center gap-2 font-display text-[24px] font-semibold uppercase"><LogOut className="size-6" />{tl('agent.endTitle')}</div>
        <p className="mt-1 text-[14px]" style={{ color: C.ink2 }}>{tl('agent.endBody', { name: name.split(' ')[0], dur: durLabel })}</p>
        <button onClick={onConfirm} className="mt-5 h-14 w-full rounded-[10px] text-[16px] font-bold uppercase text-white" style={{ background: C.graphite }}>{tl('agent.endConfirm')}</button>
        <button onClick={onCancel} className="mt-2 h-12 w-full rounded-[10px] border-2 bg-white text-[15px] font-semibold" style={{ borderColor: C.line }}>{tl('agent.endCancel')}</button>
      </motion.div>
    </motion.div>
  )
}

export function EndedScreen({ lang, onDone }: { lang: 'en' | 'id'; onDone: () => void }) {
  const { i18n } = useTranslation()
  const tl = i18n.getFixedT(lang)
  useEffect(() => { const id = setTimeout(onDone, 2200); return () => clearTimeout(id) }, [onDone])
  return (
    <button onClick={onDone} className={cx('flex h-full w-full flex-col items-center justify-center px-6 text-center')} style={{ background: C.graphite, color: '#ECEAE5' }}>
      <span className="flex size-16 items-center justify-center rounded-full" style={{ background: C.safety, color: C.ink }}><LogOut className="size-8" /></span>
      <div className="mt-5 font-display text-[28px] font-semibold uppercase">{tl('agent.ended')}</div>
      <p className="mt-2 text-[14px] opacity-80">{tl('agent.endedBody')}</p>
    </button>
  )
}

const ENROLL_STEPS = ['owner', 'server', 'identity', 'policy', 'ready'] as const

/** Screen 15 — enrollment progress after the QR scan (design-system §12). */
export function EnrollScreen({ lang, org, onDone }: { lang: 'en' | 'id'; org: string; onDone: () => void }) {
  const { i18n } = useTranslation()
  const tl = i18n.getFixedT(lang)
  const [step, setStep] = useState(0)
  useEffect(() => {
    if (step >= ENROLL_STEPS.length) return
    const id = setTimeout(() => setStep((s) => s + 1), 900)
    return () => clearTimeout(id)
  }, [step])
  const done = step >= ENROLL_STEPS.length
  return (
    <div className="flex h-full flex-col px-5 pt-6 pb-4" style={{ background: C.bg, color: C.ink }}>
      <div className="font-display text-[28px] leading-tight font-semibold">{done ? tl('agent.enrollDone') : tl('agent.enrollTitle')}</div>
      <p className="mt-1 text-[14px]" style={{ color: C.ink2 }}>{tl('agent.enrollBody', { org })}</p>
      <ol className="mt-5 space-y-2.5">
        {ENROLL_STEPS.map((k, i) => {
          const state = i < step ? 'done' : i === step ? 'active' : 'todo'
          return (
            <li key={k} className="flex items-center gap-3 rounded-[10px] border-2 bg-white px-3 py-3 text-[15px] font-semibold" style={{ borderColor: state === 'active' ? C.ink : C.line, color: state === 'todo' ? C.ink3 : C.ink }}>
              <span className="flex size-7 shrink-0 items-center justify-center rounded-full text-[13px] font-bold"
                style={state === 'done' ? { background: C.ok, color: '#fff' } : state === 'active' ? { background: C.safety, color: C.ink } : { border: '2px solid ' + C.line }}>
                {state === 'done' ? <Check className="size-4" strokeWidth={3} /> : i + 1}
              </span>
              {tl(`agent.enrollStep.${k}`)}
            </li>
          )
        })}
      </ol>
      <div className="mt-auto">
        <button onClick={onDone} disabled={!done} className="h-16 w-full rounded-[10px] text-[18px] font-bold tracking-[0.04em] uppercase disabled:opacity-40" style={{ background: C.safety, color: C.ink }}>{tl('agent.ok')}</button>
      </div>
    </div>
  )
}

/** Screen 18 — an app or website stopped by policy. Calm, not alarming: it is policy, not a fault. */
export function BlockedScreen({ lang, kind, org, target, onBack }: { lang: 'en' | 'id'; kind: 'app' | 'site'; org: string; target: string; onBack: () => void }) {
  const { i18n } = useTranslation()
  const tl = i18n.getFixedT(lang)
  return (
    <div className="flex h-full flex-col px-5 pt-8 pb-4" style={{ background: C.bg, color: C.ink }}>
      <span className="flex size-16 items-center justify-center rounded-[12px]" style={{ background: C.graphite, color: C.safety }}><Ban className="size-9" strokeWidth={2.5} /></span>
      <div className="mt-5 font-display text-[28px] leading-tight font-semibold">{kind === 'app' ? tl('agent.blockedApp') : tl('agent.blockedSite')}</div>
      <p className="mt-2 text-[15px]" style={{ color: C.ink2 }}>
        {kind === 'app' ? tl('agent.blockedAppBody', { app: target, org }) : tl('agent.blockedSiteBody', { host: target, org })}
      </p>
      <p className="mt-4 rounded-[8px] border-2 bg-white px-3 py-2.5 text-[13px]" style={{ borderColor: C.line, color: C.ink2 }}>{tl('agent.blockedHelp')}</p>
      <div className="mt-auto">
        <button onClick={onBack} className="h-16 w-full rounded-[10px] text-[17px] font-bold tracking-[0.04em] uppercase" style={{ background: C.safety, color: C.ink }}>{tl('agent.blockedBack')}</button>
      </div>
    </div>
  )
}

/** Screen 19 — consent before IT may view the screen; a persistent bar while sharing. */
export function RemoteConsentScreen({ lang, admin, onDone }: { lang: 'en' | 'id'; admin: string; onDone: () => void }) {
  const { i18n } = useTranslation()
  const tl = i18n.getFixedT(lang)
  const [sharing, setSharing] = useState(false)
  if (sharing) {
    return (
      <div className="flex h-full flex-col" style={{ background: C.bg, color: C.ink }}>
        <div className="flex items-center gap-2 px-4 py-3 text-[14px] font-bold" style={{ background: C.safety, color: C.ink }}>
          <MonitorUp className="size-5" /><span className="flex-1">{tl('agent.remoteActive')}</span>
        </div>
        <div className="flex flex-1 items-center justify-center px-6 text-center text-[14px]" style={{ color: C.ink3 }}>{admin}</div>
        <div className="px-5 pb-4">
          <button onClick={onDone} className="h-14 w-full rounded-[10px] text-[16px] font-bold uppercase text-white" style={{ background: C.graphite }}>{tl('agent.remoteStop')}</button>
        </div>
      </div>
    )
  }
  return (
    <div className="flex h-full flex-col px-5 pt-8 pb-4" style={{ background: C.bg, color: C.ink }}>
      <span className="flex size-16 items-center justify-center rounded-[12px]" style={{ background: C.graphite, color: C.safety }}><MonitorUp className="size-9" /></span>
      <div className="mt-5 font-display text-[28px] leading-tight font-semibold">{tl('agent.remoteTitle')}</div>
      <p className="mt-2 text-[15px]" style={{ color: C.ink2 }}>{tl('agent.remoteBody', { admin })}</p>
      <p className="mt-4 rounded-[8px] border-2 bg-white px-3 py-2.5 text-[13px]" style={{ borderColor: C.line, color: C.ink2 }}>{tl('agent.remoteNote')}</p>
      <div className="mt-auto space-y-2.5">
        <button onClick={() => setSharing(true)} className="h-16 w-full rounded-[10px] text-[18px] font-bold tracking-[0.04em] uppercase" style={{ background: C.safety, color: C.ink }}>{tl('agent.remoteAllow')}</button>
        <button onClick={onDone} className="h-14 w-full rounded-[10px] border-2 bg-white text-[16px] font-semibold" style={{ borderColor: C.line }}>{tl('agent.remoteDeny')}</button>
      </div>
    </div>
  )
}
