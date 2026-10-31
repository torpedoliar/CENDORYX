import { NOW, deviceCustody, devices, operatorById, operators, type Device, type Operator, type Session, type ShiftNo } from '../../mock/data'

export const HOUR = 3600_000
export const DAY = 24 * HOUR

/** Midnight (WIB) of the day containing ts. */
export function dayStart(ts: number) {
  const d = new Date(ts + 7 * HOUR)
  return Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate()) - 7 * HOUR
}

export type Row = { d: Device; s: Session }

/** All sessions overlapping [from, to). */
export function sessionsIn(list: Device[], from: number, to: number): Row[] {
  const out: Row[] = []
  for (const d of list) for (const s of deviceCustody(d)) if (s.start < to && (s.end ?? NOW) > from) out.push({ d, s })
  return out
}

export type Answer =
  | { kind: 'device'; d: Device; at: number; session: Session | null; previous: Session | null }
  | { kind: 'operator'; o: Operator; at: number; held: Row | null; recent: Row[] }
  | { kind: 'none'; q: string }

const holderSessions = new Map<string, Row[]>()
function sessionsOf(opId: string): Row[] {
  if (!holderSessions.size) {
    for (const d of devices) for (const s of deviceCustody(d)) if (s.operatorId) {
      const arr = holderSessions.get(s.operatorId) ?? []
      arr.push({ d, s })
      holderSessions.set(s.operatorId, arr)
    }
    holderSessions.forEach((a) => a.sort((x, y) => y.s.start - x.s.start))
  }
  return holderSessions.get(opId) ?? []
}

export function whoHeld(q: string, at: number): Answer {
  const s = q.trim().toLowerCase()
  const d = devices.find((x) => x.id.toLowerCase() === s || x.serial.toLowerCase() === s || x.imei === s) ?? devices.find((x) => x.id.toLowerCase().includes(s))
  if (d) {
    const list = deviceCustody(d)
    const session = list.find((x) => x.start <= at && (x.end ?? NOW) >= at) ?? null
    const previous = session ? null : [...list].filter((x) => (x.end ?? NOW) < at).sort((a, b) => b.start - a.start)[0] ?? null
    return { kind: 'device', d, at, session, previous }
  }
  const o = operators.find((x) => x.emp.toLowerCase() === s) ?? operators.find((x) => x.emp.toLowerCase().includes(s) || x.name.toLowerCase().includes(s))
  if (o) {
    const all = sessionsOf(o.id)
    return { kind: 'operator', o, at, held: all.find((r) => r.s.start <= at && (r.s.end ?? NOW) >= at) ?? null, recent: all.slice(0, 4) }
  }
  return { kind: 'none', q }
}

export function durationLabel(s: Session) {
  const ms = (s.end ?? NOW) - s.start
  return Math.floor(ms / HOUR) + 'h ' + String(Math.round((ms % HOUR) / 60_000)).padStart(2, '0') + 'm'
}

export function shiftOf(s: Session): ShiftNo { return s.shift }
export const opName = (s: Session) => (s.operatorId ? operatorById[s.operatorId] : null)

/** Pick example queries that produce an interesting answer. */
export function examples() {
  const held = devices.find((d) => d.mode === 'shared_login' && d.holderId && d.status === 'online')!
  const op = operatorById[held.holderId!]
  const lost = devices.find((d) => d.mode === 'shared_login' && d.status === 'offline' && deviceCustody(d).length > 1) ?? devices[0]
  return [held.id, op.emp, lost.id]
}
