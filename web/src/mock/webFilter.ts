import { devices, groups, siteById } from './data'
import { DAY, HOUR } from './time'
import { NOW } from './data'

export type RuleMode = 'allow' | 'block'
export type RuleScope = { type: 'tenant' } | { type: 'group'; groupId: string }
export type DomainRule = {
  id: string
  domain: string
  mode: RuleMode
  scope: RuleScope
  hits24h: number
  lastHit: number | null
  addedBy: string
  addedAt: number
}

const ADMINS = ['Rizky Yohanes', 'Dimas Pratama', 'Ayu Pratama']

export const domainRules: DomainRule[] = [
  { id: 'd1', domain: 'sli.co.id', mode: 'allow', scope: { type: 'tenant' }, hits24h: 18420, lastHit: NOW - 2 * 60_000, addedBy: ADMINS[0], addedAt: NOW - 210 * DAY },
  { id: 'd2', domain: 'wms.sli.co.id', mode: 'allow', scope: { type: 'tenant' }, hits24h: 9310, lastHit: NOW - 4 * 60_000, addedBy: ADMINS[0], addedAt: NOW - 210 * DAY },
  { id: 'd3', domain: 'mes.sli.co.id', mode: 'allow', scope: { type: 'tenant' }, hits24h: 3120, lastHit: NOW - 11 * 60_000, addedBy: ADMINS[1], addedAt: NOW - 180 * DAY },
  { id: 'd4', domain: 'docs.google.com', mode: 'allow', scope: { type: 'group', groupId: 'g-sup-ckr' }, hits24h: 412, lastHit: NOW - 40 * 60_000, addedBy: ADMINS[2], addedAt: NOW - 60 * DAY },
  { id: 'd5', domain: 'teams.microsoft.com', mode: 'allow', scope: { type: 'group', groupId: 'g-sup-krw' }, hits24h: 268, lastHit: NOW - 25 * 60_000, addedBy: ADMINS[1], addedAt: NOW - 60 * DAY },
  { id: 'd6', domain: 'bpjs-kesehatan.go.id', mode: 'allow', scope: { type: 'tenant' }, hits24h: 96, lastHit: NOW - 3 * HOUR, addedBy: ADMINS[2], addedAt: NOW - 30 * DAY },
  { id: 'd7', domain: 'tiktok.com', mode: 'block', scope: { type: 'tenant' }, hits24h: 1874, lastHit: NOW - 60_000, addedBy: ADMINS[0], addedAt: NOW - 150 * DAY },
  { id: 'd8', domain: 'facebook.com', mode: 'block', scope: { type: 'tenant' }, hits24h: 1203, lastHit: NOW - 3 * 60_000, addedBy: ADMINS[0], addedAt: NOW - 150 * DAY },
  { id: 'd9', domain: 'freevpn.example', mode: 'block', scope: { type: 'tenant' }, hits24h: 318, lastHit: NOW - 22 * 60_000, addedBy: ADMINS[1], addedAt: NOW - 45 * DAY },
  { id: 'd10', domain: 'betonline.example', mode: 'block', scope: { type: 'tenant' }, hits24h: 74, lastHit: NOW - 2 * HOUR, addedBy: ADMINS[1], addedAt: NOW - 45 * DAY },
  { id: 'd11', domain: 'shopee.co.id', mode: 'block', scope: { type: 'group', groupId: 'g-l1-ckr' }, hits24h: 611, lastHit: NOW - 9 * 60_000, addedBy: ADMINS[2], addedAt: NOW - 20 * DAY },
  { id: 'd12', domain: 'youtube.com', mode: 'block', scope: { type: 'group', groupId: 'g-l3-krw' }, hits24h: 487, lastHit: NOW - 14 * 60_000, addedBy: ADMINS[2], addedAt: NOW - 20 * DAY },
]

export type CategoryKey = 'gambling' | 'adult' | 'streaming' | 'social' | 'games'
export type CategoryState = { key: CategoryKey; blocked: boolean; hits24h: number; devices: number }
export const categories: CategoryState[] = [
  { key: 'gambling', blocked: true, hits24h: 214, devices: 1312 },
  { key: 'adult', blocked: true, hits24h: 158, devices: 1312 },
  { key: 'streaming', blocked: true, hits24h: 2640, devices: 1204 },
  { key: 'social', blocked: false, hits24h: 4871, devices: 1204 },
  { key: 'games', blocked: false, hits24h: 902, devices: 1204 },
]

export const bypass = { privateDns: true, doh: true, lockdown: true, policyName: 'Warehouse Scanner Lockdown', policyVersion: 14 }

export const coveredDevices = devices.filter((d) => d.policyId === 'p-scan' || d.policyId === 'p-line' || d.policyId === 'p-qc' || d.policyId === 'p-veh').length
export const activePolicies = groups.filter((g) => ['p-scan', 'p-line', 'p-qc', 'p-veh'].includes(g.policyId))

export function scopeLabel(scope: RuleScope) {
  return scope.type === 'tenant' ? null : scope.groupId
}
export function scopeGroupName(scope: RuleScope) {
  if (scope.type === 'tenant') return null
  const g = groups.find((x) => x.id === scope.groupId)
  return g ? { name: g.name, site: siteById[g.siteId].name } : null
}
export function blockedToday() {
  const fromRules = domainRules.filter((r) => r.mode === 'block').reduce((a, r) => a + r.hits24h, 0)
  const fromCategories = categories.filter((c) => c.blocked).reduce((a, c) => a + c.hits24h, 0)
  return fromRules + fromCategories
}
export const topBlocked = domainRules.filter((r) => r.mode === 'block').sort((a, b) => b.hits24h - a.hits24h).slice(0, 5)
export const mockAdmins = ADMINS
export { DAY, HOUR }
