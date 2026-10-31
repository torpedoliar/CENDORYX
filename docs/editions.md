# Edisi & Lisensi — Cendoryx

**Status:** Usulan awal (2026-10-30). Harga perlu divalidasi pasar.

Lisensi dihitung **per Device (Seat)**. Android dan Windows memakai Seat yang sama.

## Edisi

| Fitur | Essential | Professional | Enterprise |
|---|:-:|:-:|:-:|
| Enrollment QR, inventaris, status online | ✓ | ✓ | ✓ |
| Remote action (lock, reboot, wipe, pesan) | ✓ | ✓ | ✓ |
| Policy keamanan | ✓ | ✓ | ✓ |
| Allowlist / blocklist aplikasi | ✓ | ✓ | ✓ |
| Kiosk single-app | ✓ | ✓ | ✓ |
| Alert dasar (offline, baterai) | ✓ | ✓ | ✓ |
| Audit log | 30 hari | 1 tahun | Tanpa batas |
| Kiosk multi-app + launcher bermerek |  | ✓ | ✓ |
| App Catalog + silent install/update |  | ✓ | ✓ |
| Kontrol website (domain filter) |  | ✓ | ✓ |
| **Shift Mode + Custody report** |  | ✓ | ✓ |
| **OEMConfig Zebra / Honeywell, StageNow** |  | ✓ | ✓ |
| Lokasi GPS + riwayat |  | ✓ | ✓ |
| File push, laporan lanjutan, export |  | ✓ | ✓ |
| Agent Windows |  | ✓ | ✓ |
| **Remote view / control** |  |  | ✓ |
| Geofence |  |  | ✓ |
| Multi-site dengan admin per site |  |  | ✓ |
| SSO / LDAP (saat tersedia) |  |  | ✓ |
| Support prioritas + SLA |  |  | ✓ |

Alasan: fitur khas pabrik (Shift Mode, OEMConfig) ada di **Professional**, supaya edisi yang paling cocok untuk pasar utama tidak terlalu mahal. Enterprise untuk pelanggan besar/multi-site.

## Model deployment × tipe lisensi

| | Bulanan | Tahunan | Perpetual |
|---|:-:|:-:|:-:|
| **Cloud (SaaS)** | ✓ | ✓ (diskon ±17%, "2 bulan gratis") | — |
| **On-Premises** | — | ✓ | ✓ (+ maintenance tahunan 20–22%) |

- On-prem bulanan tidak ditawarkan (biaya instalasi/support tidak sebanding).
- Perpetual: berlaku selamanya untuk versi yang dirilis sebelum `maintenance_until`.
- Minimum pembelian on-prem: usulan 50 Seat.
- **Trial:** Cloud 30 hari, 10 Device, fitur Enterprise.

## Harga indikatif (perlu validasi)
Pembanding pasar (Hexnode, Scalefusion, SOTI, 42Gears): kira-kira USD 1–5 / device / bulan.

| Edisi | Cloud / device / bulan |
|---|---|
| Essential | Rp 20.000 |
| Professional | Rp 40.000 |
| Enterprise | Rp 65.000 |

Perpetual on-prem: usulan ≈ 30× harga bulanan per Seat.

## Partner (reseller / MSP)
- Partner membeli Seat dengan diskon (usulan 20–35% tergantung volume) dan menjualnya ke Tenant-nya.
- Dashboard Partner: kelola banyak Tenant, alokasikan Seat, lihat pemakaian.
