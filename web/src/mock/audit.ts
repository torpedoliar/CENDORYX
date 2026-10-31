import { rng } from './rng'
import { tokens } from './admin'
import { NOW, devices, groupById, groups, operators, policies, siteById, sites, type Operator, type SiteId } from './data'
import { DAY, HOUR, MIN } from './time'

/* ── Types ──────────────────────────────────────────────────────────── */
export type ActorKind = 'admin' | 'agent' | 'system'
export type AuditResult = 'success' | 'denied' | 'failed'
export type RoleKey = 'owner' | 'admin' | 'security' | 'helpdesk'
export type ServiceKey = 'policyEngine' | 'retention' | 'enrollment' | 'sealer' | 'scheduler'
export type SettingKey = 'auditRetention' | 'consoleIdle' | 'webFilter' | 'notifications' | 'enrollServer'
export type AuditAction =
  | 'policy_publish' | 'policy_applied' | 'remote_wipe' | 'wipe_ack'
  | 'token_create' | 'token_revoke' | 'operator_login' | 'setting_change'
  | 'access_denied' | 'agent_sync' | 'chain_seal' | 'retention_check'
export type AuditRange = 'today' | 'd7' | 'd30'

export type AuditActor =
  | { kind: 'admin'; name: string; role: RoleKey }
  | { kind: 'agent'; agentId: string; deviceId: string }
  | { kind: 'system'; service: ServiceKey }

export type AuditTarget =
  | { kind: 'device'; deviceId: string }
  | { kind: 'policy'; policyId: string; groupId: string }
  | { kind: 'token'; code: string; groupId: string }
  | { kind: 'operator'; operatorId: string }
  | { kind: 'setting'; setting: SettingKey }
  | { kind: 'service'; service: ServiceKey }

/** Two aligned mono columns: the same field before and after an admin change. */
export type AuditDiff = { field: string; before: string; after: string }
export type AuditMeta = { endpoint: string; durationMs: number; client: string }

export type AuditEntry = {
  id: string
  seq: number
  at: number
  actor: AuditActor
  action: AuditAction
  target: AuditTarget | null
  siteId: SiteId | null
  result: AuditResult
  ip: string
  requestId: string
  idemKey: string
  hash: string
  prevHash: string
  meta: AuditMeta
  diff?: AuditDiff[]
}

/* ── Constants ──────────────────────────────────────────────────────── */
export const AUDIT_SEED = 20261031
export const AUDIT_DAYS = 30
/** Audit retention shown in the integrity banner (years). */
export const AUDIT_RETENTION_YEARS = 7

export const AUDIT_ACTORS: ActorKind[] = ['admin', 'agent', 'system']
export const AUDIT_ACTIONS: AuditAction[] = [
  'policy_publish', 'policy_applied', 'remote_wipe', 'wipe_ack',
  'token_create', 'token_revoke', 'operator_login', 'setting_change',
  'access_denied', 'agent_sync', 'chain_seal', 'retention_check',
]
export const SETTING_KEYS: SettingKey[] = ['auditRetention', 'consoleIdle', 'webFilter', 'notifications', 'enrollServer']

const ADMINS: { name: string; role: RoleKey }[] = [
  { name: 'Rizky Yohanes', role: 'owner' },
  { name: 'Dimas Pratama', role: 'admin' },
  { name: 'Sari Wulandari', role: 'admin' },
  { name: 'Nadia Kusuma', role: 'security' },
  { name: 'Bagus Hartono', role: 'helpdesk' },
]

const ENDPOINT: Record<AuditAction, string> = {
  policy_publish: 'POST /v1/policies/{id}/publish',
  policy_applied: 'POST /v1/agent/{id}/policy-ack',
  remote_wipe: 'POST /v1/devices/{tag}/wipe',
  wipe_ack: 'POST /v1/agent/{id}/wipe-ack',
  token_create: 'POST /v1/enrollment/tokens',
  token_revoke: 'DELETE /v1/enrollment/tokens/{code}',
  operator_login: 'POST /v1/agent/{id}/operator-login',
  setting_change: 'PATCH /v1/settings/{key}',
  access_denied: 'POST /v1/auth/authorize',
  agent_sync: 'POST /v1/agent/{id}/sync',
  chain_seal: 'POST /v1/audit/seal',
  retention_check: 'GET /v1/audit/retention',
}

const POLICY_FIELDS: [field: string, before: string, after: string][] = [
  ['camera', 'true', 'false'],
  ['usb.fileTransfer', 'true', 'false'],
  ['devOptions', 'true', 'false'],
  ['kiosk.apps', '3', '4'],
  ['location.intervalMin', '0', '15'],
  ['web.blockedCategories', '3', '4'],
  ['minAndroidApi', '30', '33'],
  ['screenLock', 'none', 'pin6'],
  ['statusBar', 'visible', 'hidden'],
  ['screenshot', 'true', 'false'],
]

const SETTING_FIELDS: Record<SettingKey, [field: string, before: string, after: string][]> = {
  auditRetention: [['audit.retentionYears', '6', '7']],
  consoleIdle: [['console.idleMinutes', '15', '10']],
  webFilter: [['web.privateDnsBlocked', 'false', 'true'], ['web.dohBlocked', 'false', 'true']],
  notifications: [['notify.smtpEnabled', 'false', 'true'], ['notify.telegramEnabled', 'false', 'true']],
  enrollServer: [['enrollment.server', 'https://mdm-old.sli.co.id', 'https://mdm.sli.co.id']],
}

const OPS_BY_SITE: Record<SiteId, Operator[]> = {
  ckr: operators.filter((o) => o.siteId === 'ckr'),
  krw: operators.filter((o) => o.siteId === 'krw'),
  sby: operators.filter((o) => o.siteId === 'sby'),
}

const AREA = ['WH', 'RC', 'L1', 'L3', 'QC', 'PK', 'SH', 'SV'] as const
const GENESIS = '0'.repeat(64)
const HEX = '0123456789abcdef'
const ID_CHARS = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'

type Rng = ReturnType<typeof rng>
type Draft = Omit<AuditEntry, 'id' | 'seq' | 'prevHash'>

/* ── Helpers ────────────────────────────────────────────────────────── */
function hex(r: Rng, bytes: number) {
  let s = ''
  for (let i = 0; i < bytes * 2; i++) s += HEX[Math.floor(r.next() * 16)]
  return s
}
function code(r: Rng, len: number) {
  let s = ''
  for (let i = 0; i < len; i++) s += ID_CHARS[Math.floor(r.next() * ID_CHARS.length)]
  return s
}
function clientOf(actor: AuditActor) {
  return actor.kind === 'admin' ? 'web · Chrome 131' : actor.kind === 'agent' ? 'agent · 1.4.2' : 'worker · cron'
}
function mk(
  r: Rng,
  init: {
    at: number; action: AuditAction; actor: AuditActor; target: AuditTarget | null
    siteId: SiteId | null; result: AuditResult; ip: string; diff?: AuditDiff[]
  },
): Draft {
  return {
    ...init,
    requestId: 'req_' + code(r, 12),
    idemKey: 'idem_' + code(r, 18),
    hash: hex(r, 32),
    meta: { endpoint: ENDPOINT[init.action], durationMs: r.int(38, 1900), client: clientOf(init.actor) },
  }
}
function pickDiff(r: Rng, pool: [string, string, string][], max: number): AuditDiff[] {
  const left = [...pool]
  const out: AuditDiff[] = []
  const n = Math.min(left.length, r.int(1, max))
  while (out.length < n && left.length) {
    const [field, before, after] = left.splice(Math.floor(r.next() * left.length), 1)[0]
    out.push({ field, before, after })
  }
  return out
}

/* ── Per-actor event builders ───────────────────────────────────────── */
function adminEvent(r: Rng, at: number): Draft {
  const person = r.pick(ADMINS)
  let action: AuditAction = r.weighted([
    ['policy_publish', 22], ['token_create', 14], ['setting_change', 14],
    ['access_denied', 12], ['token_revoke', 8], ['remote_wipe', 8],
  ] as const)
  // Helpdesk may read, not change: every write attempt is recorded as denied.
  if (person.role === 'helpdesk') action = 'access_denied'
  const actor: AuditActor = { kind: 'admin', name: person.name, role: person.role }
  const officeSite = r.pick(sites).id
  const ip = r.chance(0.18)
    ? '100.64.' + r.int(8, 12) + '.' + r.int(2, 250)
    : '10.' + siteById[officeSite].net + '.6.' + r.int(12, 72)

  if (action === 'policy_publish' || action === 'access_denied') {
    const policy = r.pick(policies)
    const pool = groups.filter((g) => g.policyId === policy.id)
    const group = pool.length ? r.pick(pool) : r.pick(groups)
    return mk(r, {
      at, action, actor, ip,
      target: { kind: 'policy', policyId: policy.id, groupId: group.id },
      siteId: group.siteId,
      result: action === 'access_denied' ? 'denied' : r.chance(0.96) ? 'success' : 'failed',
      diff: action === 'access_denied' ? undefined : pickDiff(r, POLICY_FIELDS, 4),
    })
  }
  if (action === 'token_create') {
    const group = r.pick(groups)
    return mk(r, {
      at, action, actor, ip,
      target: { kind: 'token', code: group.siteId.toUpperCase() + '-' + r.pick(AREA) + '-' + code(r, 4), groupId: group.id },
      siteId: group.siteId, result: 'success',
    })
  }
  if (action === 'token_revoke') {
    const token = r.pick(tokens)
    return mk(r, {
      at, action, actor, ip,
      target: { kind: 'token', code: token.code, groupId: token.groupId },
      siteId: groupById[token.groupId].siteId, result: r.chance(0.95) ? 'success' : 'failed',
    })
  }
  if (action === 'remote_wipe') {
    const device = r.pick(devices)
    return mk(r, {
      at, action, actor, ip,
      target: { kind: 'device', deviceId: device.id },
      siteId: device.siteId, result: r.chance(0.9) ? 'success' : 'failed',
    })
  }
  const setting = r.pick(SETTING_KEYS)
  return mk(r, {
    at, action: 'setting_change', actor, ip,
    target: { kind: 'setting', setting }, siteId: null,
    result: r.chance(0.95) ? 'success' : 'failed',
    diff: pickDiff(r, SETTING_FIELDS[setting], 2),
  })
}

function agentEvent(r: Rng, at: number): Draft {
  const device = r.pick(devices)
  const actor: AuditActor = { kind: 'agent', agentId: 'AGT-' + device.id.slice(-5), deviceId: device.id }
  const action = r.weighted([
    ['operator_login', 44], ['agent_sync', 28], ['policy_applied', 20], ['wipe_ack', 6],
  ] as const)
  if (action === 'operator_login') {
    const holder = r.pick(OPS_BY_SITE[device.siteId])
    return mk(r, {
      at, action, actor, ip: device.ip,
      target: { kind: 'operator', operatorId: holder.id },
      siteId: device.siteId, result: r.chance(0.96) ? 'success' : 'failed',
    })
  }
  if (action === 'agent_sync') {
    return mk(r, {
      at, action, actor, ip: device.ip,
      target: { kind: 'device', deviceId: device.id },
      siteId: device.siteId, result: r.chance(0.88) ? 'success' : 'failed',
    })
  }
  if (action === 'wipe_ack') {
    return mk(r, {
      at, action, actor, ip: device.ip,
      target: { kind: 'device', deviceId: device.id },
      siteId: device.siteId, result: r.chance(0.9) ? 'success' : 'failed',
    })
  }
  return mk(r, {
    at, action, actor, ip: device.ip,
    target: { kind: 'policy', policyId: device.policyId, groupId: device.groupId },
    siteId: device.siteId, result: r.chance(0.94) ? 'success' : 'failed',
  })
}

function systemEvent(r: Rng, at: number): Draft {
  const action = r.weighted([['chain_seal', 50], ['retention_check', 22], ['token_revoke', 12]] as const)
  if (action === 'chain_seal') {
    const actor: AuditActor = { kind: 'system', service: 'sealer' }
    return mk(r, {
      at, action, actor, ip: '10.0.0.6',
      target: { kind: 'service', service: 'sealer' }, siteId: null, result: 'success',
    })
  }
  if (action === 'retention_check') {
    const actor: AuditActor = { kind: 'system', service: 'retention' }
    return mk(r, {
      at, action, actor, ip: '10.0.0.7',
      target: { kind: 'setting', setting: 'auditRetention' }, siteId: null,
      result: r.chance(0.97) ? 'success' : 'failed',
    })
  }
  const token = r.pick(tokens)
  const actor: AuditActor = { kind: 'system', service: 'enrollment' }
  return mk(r, {
    at, action, actor, ip: '10.0.0.8',
    target: { kind: 'token', code: token.code, groupId: token.groupId },
    siteId: groupById[token.groupId].siteId, result: 'success',
  })
}

function build(r: Rng, at: number): Draft {
  const kind = r.weighted([['admin', 46], ['agent', 38], ['system', 16]] as const)
  return kind === 'admin' ? adminEvent(r, at) : kind === 'agent' ? agentEvent(r, at) : systemEvent(r, at)
}

/* ── The log: newest first, one entry every few minutes for 30 days ──── */
export const auditEntries: AuditEntry[] = (() => {
  const r = rng(AUDIT_SEED)
  const drafts: Draft[] = []
  const floor = NOW - AUDIT_DAYS * DAY
  let t = NOW - r.int(2, 11) * MIN
  while (t > floor && drafts.length < 400) {
    const age = NOW - t
    const gap = age < DAY ? r.int(16, 84) : age < 7 * DAY ? r.int(70, 240) : r.int(140, 520)
    drafts.push(build(r, t))
    t -= gap * MIN
  }
  return drafts.map((draft, i) => {
    const seq = drafts.length - i
    return {
      ...draft,
      seq,
      id: 'evt_' + String(seq).padStart(6, '0'),
      prevHash: drafts[i + 1] ? drafts[i + 1].hash : GENESIS,
    }
  })
})()

export const auditById = Object.fromEntries(auditEntries.map((e) => [e.id, e])) as Record<string, AuditEntry>
export const auditTotal = auditEntries.length
/** Newest three links of the sample chain, for the integrity banner. */
export const auditChainHead = auditEntries.slice(0, 3)
export const auditFirstAt = auditEntries.length ? auditEntries[auditEntries.length - 1].at : NOW
export const auditLastAt = auditEntries.length ? auditEntries[0].at : NOW

/** Jakarta (UTC+7, no DST) start of the day that contains ts. */
function jakartaDayStart(ts: number) {
  const d = new Date(ts + 7 * HOUR)
  return Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate()) - 7 * HOUR
}

export const AUDIT_RANGE_START: Record<AuditRange, number> = {
  today: jakartaDayStart(NOW),
  d7: NOW - 7 * DAY,
  d30: NOW - AUDIT_DAYS * DAY,
}
