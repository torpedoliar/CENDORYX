import { operators, type Operator, type SiteId } from '../../mock/data'

export type ImportRow = { line: number; emp: string; name: string; dept: string; site: string; lang: string; status: 'new' | 'update' | 'error'; errors: string[]; errArg?: string }
const SITE: Record<string, SiteId> = { CKR: 'ckr', KRW: 'krw', SBY: 'sby' }

export function parseCsv(text: string): string[][] {
  const rows: string[][] = []
  let row: string[] = [], cell = '', q = false
  for (let i = 0; i < text.length; i++) {
    const c = text[i]
    if (q) {
      if (c === '"' && text[i + 1] === '"') { cell += '"'; i++ }
      else if (c === '"') q = false
      else cell += c
    } else if (c === '"') q = true
    else if (c === ',' || c === ';') { row.push(cell); cell = '' }
    else if (c === '\n' || c === '\r') { if (c === '\r' && text[i + 1] === '\n') i++; row.push(cell); rows.push(row); row = []; cell = '' }
    else cell += c
  }
  if (cell || row.length) { row.push(cell); rows.push(row) }
  return rows.filter((r) => r.some((x) => x.trim()))
}

export function validate(text: string): ImportRow[] {
  const rows = parseCsv(text)
  if (!rows.length) return []
  const head = rows[0].map((h) => h.trim().toLowerCase())
  const col = (r: string[], k: string) => (r[head.indexOf(k)] ?? '').trim()
  const seen = new Set<string>()
  const byEmp = new Map(operators.map((o) => [o.emp, o]))
  return rows.slice(1).map((r, i) => {
    const emp = col(r, 'employee_id').toUpperCase(), name = col(r, 'name'), dept = col(r, 'department'), site = col(r, 'site').toUpperCase(), lang = col(r, 'preferred_language').toLowerCase()
    const errors: string[] = []
    let errArg: string | undefined
    if (!/^EMP-\d{4,6}$/.test(emp)) errors.push('emp')
    if (!name) errors.push('name')
    if (!SITE[site]) { errors.push('site'); errArg = site || '—' }
    if (lang && lang !== 'en' && lang !== 'id') errors.push('lang')
    if (emp && seen.has(emp)) errors.push('dupFile')
    seen.add(emp)
    return { line: i + 2, emp, name, dept, site, lang, errors, errArg, status: errors.length ? 'error' : byEmp.has(emp) ? 'update' : 'new' }
  })
}

export function toOperator(r: ImportRow): Operator {
  return { id: 'op-' + r.emp.slice(4), emp: r.emp, name: r.name, siteId: SITE[r.site], dept: r.dept || 'Warehouse', lang: (r.lang || null) as Operator['lang'] }
}

/** A realistic sample: mostly new hires, a few updates, and typical mistakes. */
export function sampleCsv() {
  const ex = operators.slice(0, 3)
  const lines = [
    'employee_id,name,department,site,active,preferred_language',
    'EMP-12001,Andika Putra,Warehouse,CKR,yes,id',
    'EMP-12002,Melati Sari,Receiving,CKR,yes,id',
    'EMP-12003,Yusuf Hamdani,Production,KRW,yes,',
    'EMP-12004,Larasati Dewi,Quality,KRW,yes,en',
    'EMP-12005,Galih Ramadhan,Logistics,SBY,yes,id',
    ex[0].emp + ',' + ex[0].name + ',Logistics,CKR,yes,id',
    ex[1].emp + ',' + ex[1].name + ',' + ex[1].dept + ',' + ex[1].siteId.toUpperCase() + ',yes,en',
    'EMP-12006,,Warehouse,CKR,yes,id',
    'EMP-12007,Rahmat Hidayat,Warehouse,BDG,yes,id',
    '12008,Sinta Maharani,Production,KRW,yes,id',
    'EMP-12009,Bima Saputra,Warehouse,SBY,yes,jp',
    'EMP-12001,Andika Putra,Warehouse,CKR,yes,id',
    'EMP-12010,"Ni Luh Ayu, S.T.",Quality,KRW,yes,id',
    ex[2].emp + ',' + ex[2].name + ',' + ex[2].dept + ',' + ex[2].siteId.toUpperCase() + ',yes,',
  ]
  return lines.join('\n')
}
export const template = 'employee_id,name,department,site,active,preferred_language\nEMP-10001,Budi Santoso,Warehouse,CKR,yes,id\n'
