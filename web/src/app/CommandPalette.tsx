import { useEffect, useMemo, useRef, useState } from 'react'
import { AnimatePresence, motion } from 'motion/react'
import { CornerDownLeft, Search, Smartphone, UserRound } from 'lucide-react'
import { useNavigate } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'
import { AssetTag, Led, MechLabel, cx } from '../components/ui'
import { devices, operators, type Device, type Operator } from '../mock/data'
import { allNavItems, type NavItem } from './nav'
import { dur, snap } from '../lib/motion'

type Result =
  | { kind: 'device'; d: Device }
  | { kind: 'operator'; o: Operator; holding: Device | undefined }
  | { kind: 'page'; p: NavItem }

const holderIndex = new Map(devices.filter((d) => d.holderId).map((d) => [d.holderId!, d]))

export function CommandPalette({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [q, setQ] = useState('')
  const [active, setActive] = useState(0)
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => { if (open) { setQ(''); setActive(0); setTimeout(() => inputRef.current?.focus(), 10) } }, [open])

  const results = useMemo<Result[]>(() => {
    const s = q.trim().toLowerCase()
    const pages: Result[] = allNavItems
      .filter((p) => !s || t('nav.' + p.key, { defaultValue: p.key }).toLowerCase().includes(s))
      .slice(0, s ? 4 : 6)
      .map((p) => ({ kind: 'page', p }))
    if (!s) return pages
    const ds: Result[] = devices
      .filter((d) => d.id.toLowerCase().includes(s) || d.serial.toLowerCase().includes(s) || (d.imei ?? '').includes(s) || d.model.toLowerCase().includes(s))
      .slice(0, 6)
      .map((d) => ({ kind: 'device', d }))
    const os: Result[] = operators
      .filter((o) => o.emp.toLowerCase().includes(s) || o.name.toLowerCase().includes(s))
      .slice(0, 5)
      .map((o) => ({ kind: 'operator', o, holding: holderIndex.get(o.id) }))
    return [...ds, ...os, ...pages]
  }, [q, t])

  useEffect(() => setActive(0), [q])

  const go = (r: Result | undefined) => {
    if (!r) return
    if (r.kind === 'device') navigate({ to: '/devices/$deviceId', params: { deviceId: r.d.id } })
    else if (r.kind === 'operator') { if (r.holding) navigate({ to: '/devices/$deviceId', params: { deviceId: r.holding.id } }); else return }
    else navigate({ to: r.p.to })
    onClose()
  }

  const onKey = (e: React.KeyboardEvent) => {
    if (e.key === 'ArrowDown') { e.preventDefault(); setActive((a) => Math.min(a + 1, results.length - 1)) }
    else if (e.key === 'ArrowUp') { e.preventDefault(); setActive((a) => Math.max(a - 1, 0)) }
    else if (e.key === 'Enter') { e.preventDefault(); go(results[active]) }
    else if (e.key === 'Escape') onClose()
  }

  let lastKind = ''
  return (
    <AnimatePresence>
      {open && (
        <motion.div className="fixed inset-0 z-50 flex items-start justify-center bg-scrim pt-[12vh]" initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0 }} transition={{ duration: dur.quick }} onMouseDown={onClose}>
          <motion.div
            role="dialog" aria-modal="true" aria-label="Command palette"
            initial={{ opacity: 0, y: -8, scale: 0.99 }} animate={{ opacity: 1, y: 0, scale: 1 }} exit={{ opacity: 0, y: -8 }}
            transition={{ duration: dur.quick, ease: snap }}
            onMouseDown={(e) => e.stopPropagation()}
            className="w-[640px] max-w-[calc(100vw-32px)] overflow-hidden rounded-card border border-line bg-surface shadow-[0_24px_60px_rgba(0,0,0,.25)]"
          >
            <div className="flex items-center gap-3 border-b border-line px-4">
              <Search className="size-[18px] text-ink-3" />
              <input
                ref={inputRef} value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={onKey}
                placeholder={t('cmdk.placeholder')} spellCheck={false}
                className="h-14 flex-1 bg-transparent text-[15px] outline-none placeholder:text-ink-3"
                role="combobox" aria-expanded="true" aria-controls="cmdk-list"
              />
              <kbd className="rounded-[3px] border border-line px-1.5 font-mono text-[11px] text-ink-3">Esc</kbd>
            </div>
            <div id="cmdk-list" role="listbox" className="max-h-[420px] overflow-y-auto p-2">
              {results.length === 0 && <div className="px-3 py-10 text-center text-[14px] text-ink-3">{t('cmdk.noResults', { q })}</div>}
              {results.map((r, i) => {
                const header = r.kind !== lastKind
                lastKind = r.kind
                const on = i === active
                return (
                  <div key={r.kind + i}>
                    {header && <MechLabel className="block px-3 pt-2.5 pb-1.5">{t(r.kind === 'device' ? 'cmdk.devices' : r.kind === 'operator' ? 'cmdk.operators' : 'cmdk.pages')}</MechLabel>}
                    <button
                      role="option" aria-selected={on}
                      onMouseEnter={() => setActive(i)} onClick={() => go(r)}
                      className={cx('relative flex w-full items-center gap-3 rounded-ctl px-3 py-2 text-left text-[14px]', on && 'bg-sunken')}
                    >
                      {on && <span className="absolute inset-y-1.5 left-0 w-[3px] rounded-full bg-safety" />}
                      {r.kind === 'device' && (<>
                        <Smartphone className="size-4 text-ink-3" />
                        <AssetTag id={r.d.id} />
                        <span className="truncate text-ink-2">{r.d.model}</span>
                        <span className="ml-auto flex items-center gap-2 text-[13px] text-ink-3"><Led tone={r.d.status} size={7} />{t('status.' + r.d.status)}</span>
                      </>)}
                      {r.kind === 'operator' && (<>
                        <UserRound className="size-4 text-ink-3" />
                        <span className="font-medium">{r.o.name}</span>
                        <span className="font-mono text-[12px] text-ink-3">{r.o.emp}</span>
                        <span className="ml-auto truncate text-[13px] text-ink-3">{r.holding ? t('cmdk.holding', { id: r.holding.id }) : t('cmdk.notHolding')}</span>
                      </>)}
                      {r.kind === 'page' && (<>
                        <r.p.icon className="size-4 text-ink-3" />
                        <span>{t('nav.' + r.p.key, { defaultValue: r.p.key })}</span>
                      </>)}
                      {on && <CornerDownLeft className={cx('size-3.5 text-ink-3', r.kind === 'page' && 'ml-auto')} />}
                    </button>
                  </div>
                )
              })}
            </div>
            <div className="flex gap-4 border-t border-line bg-sunken px-4 py-2 text-[12px] text-ink-3">
              <span><Kbd>↑</Kbd><Kbd>↓</Kbd> {t('cmdk.navigate')}</span>
              <span><Kbd>↵</Kbd> {t('cmdk.hint')}</span>
              <span><Kbd>Esc</Kbd> {t('cmdk.close')}</span>
            </div>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>
  )
}
function Kbd({ children }: { children: React.ReactNode }) {
  return <kbd className="mr-1 rounded-[3px] border border-line bg-surface px-1 font-mono text-[11px]">{children}</kbd>
}
