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

## Penguncian di server (keputusan owner 2026-12-25)

Fitur Professional ditolak server pada lisensi Essential yang berlaku atau dalam masa tenggang, di API, kebijakan, pendaftaran PC Windows, dan data dari perangkat. Layar menampilkan "Tersedia di edisi Professional". Professional, Enterprise, masa coba, lisensi v2 lama, dan pemasangan tanpa lisensi tidak berubah. Lisensi kedaluwarsa atau dicabut mengikuti aturan baca-saja seperti sebelumnya. Bila status lisensi belum bisa dibaca, tambahan atau perubahan fitur berbayar dijawab 503 "status lisensi belum bisa dibaca, coba lagi"; membaca, mengurangi, mematikan, dan perubahan lain tetap jalan. Pada lisensi kedaluwarsa, dibatalkan, tidak sah, atau belum ada, layar dan server menyebut sebab itu, bukan nama edisi.

Turun edisi tidak menghapus data: kebijakan yang sudah terbit tetap berlaku dan boleh dikurangi atau dimatikan, PC Windows terdaftar tetap terkelola, operator boleh dinonaktifkan dan dihapus, grup bersama boleh tetap atau dikembalikan ke mode khusus. Naik edisi langsung membuka fitur (muat ulang halaman).

| Fitur | Edisi terendah | Terkunci sebelum 0.4.0 ini | Sekarang di Essential |
|---|---|---|---|
| Kiosk multi-app + launcher bermerek | Professional | tidak | tidak bisa ditambah atau diubah |
| App Catalog + silent install | Professional | unggah, setujui untuk kiosk, pasang | ditambah: prasyarat kiosk baru |
| Kontrol website | Professional | tidak | tidak bisa dinyalakan atau ditambah |
| Shift Mode + Custody report | Professional | kelola operator | ditambah: grup bersama baru, laporan custody dan pemakaian |
| OEMConfig Zebra / Honeywell | Professional | tidak | `oem_config`, dan `managed_config` untuk paket `*oemconfig*` |
| Lokasi GPS + riwayat | Professional | tidak | tidak bisa dinyalakan; riwayat tidak ditampilkan; titik tanpa kebijakan lokasi ditolak |
| File push | Professional | ya | tetap |
| Export | Professional | tidak | tombol CSV laporan dikunci (CSV dibuat di browser) |
| Agent Windows | Professional | tidak | PC baru ditolak saat mendaftar |
| Remote view / control, Geofence | Enterprise | ya | tetap (menghentikan sesi remote selalu boleh) |

Belum jelas di dokumen ini, jadi perilakunya dibiarkan:

- Lama simpan audit log (30 hari / 1 tahun): belum dijelaskan apakah catatan lama disembunyikan atau dihapus.
- "Laporan lanjutan": tidak disebut laporan mana. Laporan pilot tetap bisa dibaca.
- Managed configuration untuk aplikasi selain OEMConfig: tidak disebut di tabel edisi.
- "Multi-site dengan admin per site": admin per site belum ada di produk.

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
