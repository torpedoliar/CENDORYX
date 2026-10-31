export type DeviceStatus = 'online' | 'warning' | 'danger' | 'offline'

export type Device = {
  id: string
  model: string
  os: string
  status: DeviceStatus
  statusNote: string
  site: string
  group: string
  holder: { name: string; emp: string } | null
  battery: number
  charging: boolean
  seen: string
}

export const devices: Device[] = [
  { id: 'ZBR-TC52-00417', model: 'Zebra TC52', os: 'Android 11', status: 'online', statusNote: 'Compliant', site: 'Cikarang Plant', group: 'Warehouse Scanners', holder: { name: 'Budi Santoso', emp: 'EMP-10482' }, battery: 82, charging: false, seen: 'now' },
  { id: 'ZBR-TC21-00933', model: 'Zebra TC21', os: 'Android 10', status: 'warning', statusNote: 'Low battery', site: 'Cikarang Plant', group: 'Warehouse Scanners', holder: { name: 'Siti Rahmawati', emp: 'EMP-10217' }, battery: 14, charging: false, seen: '2m ago' },
  { id: 'HON-CT45-00128', model: 'Honeywell CT45', os: 'Android 11', status: 'online', statusNote: 'Compliant', site: 'Cikarang Plant', group: 'Receiving Dock', holder: null, battery: 57, charging: true, seen: 'now' },
  { id: 'ZBR-MC33-00051', model: 'Zebra MC3300', os: 'Android 8.1', status: 'danger', statusNote: 'Policy violation', site: 'Karawang Plant', group: 'Line 3 Assembly', holder: { name: 'Agus Prasetyo', emp: 'EMP-09876' }, battery: 66, charging: false, seen: 'now' },
  { id: 'SMG-XC6-00310', model: 'Samsung XCover6 Pro', os: 'Android 14', status: 'offline', statusNote: 'Offline 3h', site: 'Karawang Plant', group: 'Supervisors', holder: { name: 'Dewi Lestari', emp: 'EMP-11003' }, battery: 41, charging: false, seen: '3h ago' },
  { id: 'HON-EDA52-00702', model: 'Honeywell EDA52', os: 'Android 12', status: 'online', statusNote: 'Compliant', site: 'Cikarang Plant', group: 'Line 1 Packing', holder: { name: 'Rizky Hidayat', emp: 'EMP-10755' }, battery: 93, charging: false, seen: 'now' },
]
