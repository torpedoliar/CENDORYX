# Log Brainstorming — Cendoryx

> **Control with Confidence**

| | |
|---|---|
| **Tanggal** | 2026-10-30 (21:59 – 23:50 WIB) |
| **Peserta** | Pemilik produk (developer tunggal) + asisten AI |
| **Status** | Brainstorming awal **selesai**. Proyek masuk **Fase D — Mockup Frontend**. |

Dokumen ini adalah **ringkasan seluruh keputusan**. Detail ada di dokumen yang ditautkan.

---

## Ringkasan satu halaman

**Cendoryx** adalah platform MDM untuk **perangkat milik perusahaan**, fokus **pabrik** (Zebra & Honeywell) tetapi
**universal** untuk semua merek. Mendukung **Android 8.0+** sekarang dan **Windows 10/11 Pro** berikutnya. Tersedia sebagai **SaaS
(server di Indonesia)** dan **On-Premises** (bisa 100% offline), dari satu codebase. Dijual per perangkat:
**bulanan, tahunan, atau perpetual**, melalui penjualan langsung maupun **partner/reseller**.

Pembeda utama: **Shift Mode** (operator login dengan nomor ID card pegawai, laporan "HP dipegang siapa"),
**integrasi Zebra/Honeywell**, **on-prem offline**, dan desain **"Clean Industrial"**.

---

## Sesi 1 — Arah produk
| Pertanyaan | Jawaban | Konsekuensi |
|---|---|---|
| Internal atau produk? | **Produk SaaS** | Multi-tenant sejak awal (ADR 0005) |
| Platform | **Android dulu**, Windows menyusul | Roadmap Fase 1 Android, Fase 5 Windows |
| Fitur | **Semua**, termasuk kontrol akses aplikasi & website | Filter website via VPN lokal (ADR 0007) |
| Pendekatan Android | **Agent sendiri** | Kotlin Device Owner, APK di-host sendiri (ADR 0006) |
| Tim | **Dikerjakan sendiri**, stack direkomendasikan asisten | Monorepo, satu bahasa backend (ADR 0001) |

## Sesi 2 — Pasar & bisnis
| Pertanyaan | Jawaban | Konsekuensi |
|---|---|---|
| Target pasar | **Pabrik**, tapi all-rounder | Prinsip "factory-first, universal-always" |
| Kepemilikan perangkat | **Milik perusahaan**; BYOD menyusul | Enrollment Device Owner via QR |
| Merek | **Semua merek** | Fitur inti hanya API Android standar |
| Tech stack | Minta yang terbaru & bagus | **Go + React + Kotlin + NATS + PostgreSQL** (architecture.md) |
| Windows | **Pro** | AppLocker tersedia |
| Lisensi | **Bulanan / tahunan + perpetual** | Lisensi Ed25519 (ADR 0008) |
| Deployment | **On-Premises + SaaS terpusat** | Backend Go single binary (ADR 0002) |

## Sesi 3 — Detail pabrik
| Pertanyaan | Jawaban | Konsekuensi |
|---|---|---|
| Merek rugged | Mayoritas **Zebra**, juga **Honeywell**; tetap universal | OEMConfig, StageNow, DataWedge |
| Perangkat bergantian | Ya, **opsi per shift** | Shift Mode (ADR 0009) |
| Jaringan | **Internet + LAN lokal** | NATS/MQTT, agent bisa ke server lokal (ADR 0004) |
| Integrasi | **Belum dulu** | AD/LDAP/ERP ditunda |
| Skala | **1.000 device** per pelanggan | On-prem 4 vCPU / 8 GB / 100 GB |
| Reseller | **Ya** | Hierarki Partner → Tenant |
| Bahasa | **English default**, bisa diganti | i18n EN + ID |
| Android minimum | **8.0** | minSdk 26, fitur menyesuaikan versi |
| Nama | **Cendoryx — "Control with Confidence"** | |

## Sesi 4 — Shift Mode & edisi
| Pertanyaan | Jawaban | Konsekuensi |
|---|---|---|
| Login operator | **Nomor ID card pegawai** | Scan barcode atau ketik; validasi offline |
| Data operator | **Manual + impor**, plus **mode tanpa login** | 3 mode: Dedicated / Shared-Login / Shared-Anonymous |
| Saat ganti shift | **Laporan pemakaian saja** | Tanpa wipe atau docking wajib |
| Laporan "dipegang siapa" | **Penting** | Custody history + "last holder" |
| Edisi | Diserahkan ke asisten | **Essential / Professional / Enterprise** (editions.md) |

## Sesi 5 — Operasional
| Pertanyaan | Jawaban | Konsekuensi |
|---|---|---|
| Kanal alert | **Email + Telegram** | Interface `Notifier` (ADR 0010) |
| Role admin | **Setuju** | Owner, Admin, Operator Manager, Helpdesk, Viewer |
| Retensi data | **5–7 tahun** | Default 5, maks 7; tabel partisi bulanan |
| Region | **Indonesia** + **On-Premises** | |
| Perangkat uji | **Belum ada** | Emulator API 26 & 34; Zebra fisik sebelum Fase 2 |
| Legal | **Aman** (ditangani pemilik) | |
| Identitas visual | **Menyusul** | Logo placeholder |

## Sesi 6 — Desain UI / UX / Motion
| Pertanyaan | Jawaban | Konsekuensi |
|---|---|---|
| Urutan pengerjaan | **Frontend dulu**, mockup jadi acuan | Fase D sebelum Fase 0 backend |
| Arah visual | **B + C → "Clean Industrial"** | 90% tenang, 10% industrial (ADR 0011) |
| Tema default | **Terang**, gelap opsional | |
| Kepadatan tabel | **Bisa diubah** | Comfortable 44 px / Compact 34 px |
| Navigasi | **Sidebar kiri** | |
| Bentuk mockup | **React yang bisa diklik** | Mockup = frontend produksi |
| Layar prioritas | Overview, Devices + detail, Shift Login, Kiosk Builder, Custody Report | |
| Review style tile | **"Mantab"**, jadikan patokan | **Design system v1.0 disetujui** (ADR 0012) |

## Sesi 7 — Detail desain layar
| Pertanyaan | Jawaban | Konsekuensi |
|---|---|---|
| Peta site di Overview | **Peta geografis** | MapLibre; on-prem offline memakai **PMTiles Indonesia** (ADR 0013) |
| Kiosk launcher | Sesuai best practice | **Grid tile besar berlabel** + header logo + status strip |
| Custody Report | Sesuai best practice | **Cari "siapa pegang?" → Timeline Gantt → Tabel/export** |
| Bahasa layar agent | Sesuai best practice | **Policy per Group** + preferensi bahasa per operator |

## Sesi 8 — Distribusi APK dan pembaruan
| Kebutuhan | Keputusan UI / batas saat ini |
|---|---|
| Referensi | Halaman rilis APK dan unduhan aplikasi esimko.com; pola upload, riwayat rilis, catatan, unduhan |
| Enrollment | Ada panel prasyarat, metode QR/teknisi/vendor, endpoint, dan unduhan APK agent stabil bila biner tersedia |
| Rilis | Upload APK, versi, versionCode, catatan, Pilot/Stabil, wajib/opsional, hash SHA-256, riwayat, unduh |
| Pembaruan dari Aplikasi | Sakelar pembaruan otomatis per aplikasi; rilis stabil mengikuti jendela perawatan, Pilot manual |
| Rollout | Progres bertahap di mockup hanya simulasi; backend/agent diperlukan untuk update perangkat sungguhan |
| Kebenaran data | Rilis contoh tidak memiliki biner dan tidak dapat diunduh; APK upload hanya bertahan selama tab browser terbuka |

Detail keamanan dan operasional: [ADR 0015](decisions/0015-apk-releases.md). QR saat ini juga contoh dengan nilai placeholder.

### Inti patokan desain v1.0
- **Warna:** latar putih hangat, tombol utama grafit, aksen **kuning safety** (hanya isian, bukan teks), status ISO 3864.
- **Font:** Barlow / Barlow Condensed / JetBrains Mono, dibundel ke aplikasi untuk on-prem offline.
- **Komponen khas:** LED status, Asset Tag, Battery Gauge, Rolling Counter, Command Timeline, Segmented Progress, Hazard Zone, Bulk Action Bar.
- **Motion:** "mekanis & presisi", 120–360 ms, easing `snap`, tanpa bounce, bisa dimatikan.
- **Layar operator:** kontras ≥ 7:1, tombol 56–64 px (bisa dipakai dengan sarung tangan), umpan balik warna + getar + bunyi.

---

## Hal penting yang tidak boleh dilupakan
1. ⚠️ **Kunci signing APK agent** wajib disimpan aman dan dibackup sejak build pertama. Jika hilang, semua perangkat harus di-factory reset untuk update.
2. **On-prem harus bisa 100% offline**, termasuk font, aktivasi lisensi, dan validasi login operator.
3. **Fitur inti tidak boleh bergantung pada fitur khusus merek tertentu.** Zebra/Honeywell hanya nilai tambah.
4. **UU PDP:** consent untuk lokasi, audit log, dan retensi yang bisa diatur.
5. Beli **minimal 1 perangkat Zebra** (seri TC, boleh bekas) sebelum Fase 2.

## Yang masih terbuka
Lihat [open-questions.md](open-questions.md): desain teknis backend/agent (keamanan APK, pendaftaran nyata, update agent, offline, operasional on-prem) dan logo final.

---

## Peta dokumen
| Dokumen | Isi |
|---|---|
| [vision.md](vision.md) | Masalah, pasar, prinsip, ruang lingkup, daftar fitur |
| [architecture.md](architecture.md) | Diagram sistem, modul server, tech stack, keamanan, sizing |
| [editions.md](editions.md) | Edisi, tipe lisensi, harga indikatif, partner |
| [glossary.md](glossary.md) | Bahasa domain (Tenant, Device, Operator, Custody, Role, …) |
| [roadmap.md](roadmap.md) | Fase D → 0 → 6 |
| [design/design-system.md](design/design-system.md) | **Patokan desain v1.0** |
| [design/reference/style-tile-v1.0.html](design/reference/style-tile-v1.0.html) | Snapshot visual (double-click untuk membuka) |
| [decisions/](decisions/README.md) | ADR 0001–0016 |
| [open-questions.md](open-questions.md) | Keputusan tertunda |
| [dev-environment.md](dev-environment.md) | Tool & perangkat uji |

## Langkah berikutnya
Mockup frontend dan fondasi backend sudah ada. Urutan kerja berikutnya: **autentikasi admin + middleware tenant**, lalu **satu endpoint baca nyata (`devices`)** dengan sqlc, dan menyambungkan halaman Devices/Overview ke API. Setelah itu barulah mutasi (policy publish, enrollment token), audit log, agent Android, dan CI.

Lihat [roadmap](roadmap.md) dan [audit 2026-10-31](audits/2026-10-31-audit.md).
