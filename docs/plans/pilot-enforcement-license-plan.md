# Plan — Pilot Zebra, Enforcement Lengkap, dan Server Lisensi Terpusat

Disusun 2026-11-05. Sumber baseline: [roadmap](../roadmap.md), [ledger custody](custody-hardening-ledger.md),
[ADR 0041](../decisions/0041-policy-rule-schema-and-enforcement.md), [ADR 0008](../decisions/0008-licensing.md),
[runbook emulator/TC22](../runbooks/android-emulator-agent-loop.md), [editions](../editions.md).

## 0. Baseline jujur (per HEAD)

- **Perangkat fisik Zebra TC22 sudah tersedia dan sudah dipakai.** Terverifikasi pada 2026-11-03/04:
  attested enrollment (`mtls-cert`, `trusted_environment`, `verified_boot=0`), mTLS heartbeat asli,
  SPKI pinning, doorbell long-poll (latensi ~3 dtk), kiosk single-app hold (`LOCKED`/`NONE`), forced
  rekey dengan kunci berbeda, dan revocation. Serial uji: `25315524700876`.
- **Policy enforcement (ADR 0041) sudah diimplementasikan untuk 4 rule** — `kiosk`, `camera`, `password`,
  `install` — dan terverifikasi di emulator (35 check) + TC22 (kiosk hold). Yang *belum*: rule selain
  empat itu, kiosk multi-app, editor rule terstruktur di dashboard, dan compliance berkelanjutan.
- **Lisensi: belum ada kode.** Baru ADR 0008 (file bertanda tangan Ed25519, aktivasi online/offline,
  grace → read-only) dan [editions.md](../editions.md). `seat`/kuota masih disembunyikan dari dashboard.

Maka tiga alur kerja di bawah tidak semuanya "membangun dari nol"; sebagian adalah *menuntaskan* yang
sudah setengah jalan.

---

## A. Policy enforcement lengkap ("fully enforced")

Tujuan: setiap rule keamanan di [vision.md §5](../vision.md) punya jalur Device Owner konkret, teruji di
perangkat nyata, diedit dari UI terstruktur (bukan JSON kosong), dan status enforcement/komplain di
dashboard jujur (bukan `applied` yang diklaim tapi tak terverifikasi).

### A1 — Perluas skema rule (server: `internal/policyrules`)

Menambah rule baru ke satu-sumber-kebenaran, masing-masing dengan jalur DPM nyata:

| Rule | Mekanisme Android | Kategori | Catatan |
|---|---|---|---|
| `camera` | `setCameraDisabled` | sudah ada | tetap |
| `password` | `setPasswordQuality` + `setPasswordMinimumLength` | sudah ada | tetap |
| `kiosk` | `setLockTaskPackages` + auto-pin 1 paket | sudah ada | hanya single-app |
| `install` | `DISALLOW_INSTALL_UNKNOWN_SOURCES` | sudah ada | tetap |
| `usb` | `DISALLOW_USB_FILE_TRANSFER`, `DISALLOW_MOUNT_PHYSICAL_MEDIA` | baru (DPM standar) | — |
| `bluetooth` | `DISALLOW_BLUETOOTH`, `DISALLOW_CONFIG_BLUETOOTH`, `DISALLOW_BLUETOOTH_SHARING` | baru (DPM standar) | API-level dicek saat staging |
| `status_bar` | `setStatusBarDisabled` | baru (DPM standar) | — |
| `developer_options` | `DISALLOW_DEBUGGING_FEATURES`, `DISALLOW_ADD_USER`, `DISALLOW_SAFE_BOOT` | baru (DPM standar) | ADB/USB-debug dipisah dari `usb` |
| `screen_capture` | `setScreenCaptureDisabled` (API 34+); API<34 → laporkan `unsupported` | baru (versi-dependent) | jangan klaim palsu di API lama |
| `factory_reset` | `DISALLOW_FACTORY_RESET` (sering no-op) → di bawah 34 butuh OEM (MX/EMDK) | baru (butuh OEM) | jujur: `unsupported` bila perangkat tak dukung |
| `auto_time` | `setAutoTimeRequired` / `DISALLOW_CONFIG_DATE_TIME` | baru (DPM standar) | menegakkan ADR 0032 §4 |

Aturan: rule tanpa jalur penerapan konkret **tidak** masuk skema (konsisten ADR 0041). Rule yang
versi-dependent atau butuh OEM dilaporkan `unsupported` dengan alasan, bukan dijalankan setengah.

### A2 — Enforcement agent (agent-android: `AndroidPolicyApplier`)

- `PolicyRules.parse` → rencana per rule; payload salah/nama tak dikenal = `UnsupportedRule` (`unsupported`).
- `applyAll`: idempoten, per-item, reset ke default platform untuk kategori yang hilang (sudah ada pola ini).
- Hasil per rule `savePolicyApply` (satu `commit()`) **sebelum** heartbeat (sudah ada pola ini).
- Tambahkan **re-assert berkala**: pada boot + setiap N heartbeat, terapkan ulang restriction yang
  seharusnya sticky (DPM restriction umumnya persisten, tetapi re-assert + report menutup kasus
  perangkat diutak-atik / restriction lepas lewat jalur OEM). Laporan non-komplian masuk `policy_apply_state`.

### A3 — Kiosk multi-app

- `setLockTaskPackages` dengan **banyak paket** (tanpa auto-pin — keputusan lama dipertahankan).
- Sediakan **launcher kiosk** (layar grid berlabel, khas DESIG N "Clean Industrial") yang mendaftar
  paket allowlist; perangkat dikunci ke launcher ini. Paket yang belum terinstal = `failed` (jujur).
- Jangan klaim multi-app "berjalan" sampai hold + pergantian antar aplikasi teruji di TC22.

### A4 — Dashboard & compliance

- **Editor rule terstruktur** di panel Policies live (bukan editor JSON mentah): daftar rule berbentuk
  form (toggle/option per rule), validasi server tetap menjadi gerbang terakhir.
- Detail perangkat: pisahkan "policy diterima" vs "diterapkan", badge `applied/partial/pending`, dan
  daftar `unsupported/failed` + alasan (sebagian sudah ada — lengkapi untuk rule baru).
- **Compliance**: tetap jujur — `applied` adalah klaim klien, bukan bukti kriptografis (ADR 0038). Jangan
  menampilkan "patuh" tanpa verifikasi berkelanjutan.

### A5 — Uji & DoD

- JVM unit: parser + level `applied/partial/pending` + batas wire + persist-gagal hentikan pass + reset
  default + re-assert.
- PG/httpapi: draft/publish menolak rule tak dikenal; kolom enforcement tersimpan; batas 400.
- Emulator: setiap rule baru `applied` terverifikasi lewat `dumpsys` (mis. `no_camera`, `DISALLOW_USB_FILE_TRANSFER`).
- **TC22 fisik**: tiap rule diterapkan, dan yang butuh OEM dilaporkan `unsupported` dengan alasan nyata.

---

## B. Pilot perangkat Zebra & OEMConfig/StageNow

Tujuan: dari "satu TC22 terverifikasi" menjadi "staging berulang + pengukuran berbasis data untuk
keputusan transport + kelola MX". Ini menghidupkan Fase 2.

### B1 — Kunci signing rilis (keputusan pemilik, ±½ hari teknis setelah diputuskan)

- Putuskan kustodi kunci (HSM/KMS vs file + offline). Hitung checksum SHA-256 cert signing,
  masukkan ke `PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM` payload QR (anti DPC tiruan).
- CI menolak build rilis bila checksum tak cocok. Lihat [release-keys.md](../runbooks/release-keys.md).

### B2 — StageNow (staging tanpa seam debug / massal)

- Buat profil StageNow 5.22 untuk TC22: install APK rilis + MDM enrollment ke DPC Cendoryx (server,
  token, pin). Verifikasi wizard "MDM enrollment" versi yang dipakai.
- Hasilkan QR/barcode (atau .bin); ulangi staging dari factory reset sebagai proof keterulangan.
- DoD: perangkat muncul enrolled (`mtls-cert`, attestation `trusted_environment`), heartbeat mTLS di
  jaringan nyata (`-DeviceServer`, tanpa adb reverse).

### B3 — OEMConfig / MX (Zebra)

- Daftarkan **Zebra OEMConfig Powered by MX** (15.x, Android 11+; bukan legacy `common` yang tak
  kompatibel Android 13+) dan kirim managed config untuk setting MX yang dibutuhkan.
- **Spike**: menjadikan server Cendoryx pengirim managed configuration lewat
  `DevicePolicyManager.setApplicationRestrictions` ke paket OEMConfig (saat ini jalur ini butuh EMM
  pihak ketiga — batas jujur tercatat di runbook).
- Ini membuka rule `factory_reset` (FRP/MX) dan profil OEM lanjutan.

### B4 — Pengukuran transport (R1/R3 dari [agent-hardening](../runbooks/agent-hardening.md))

- **R1 Doze**: lewat OEMConfig/MX (Power Manager) masukkan `id.cendoryx.agent` ke pengecualian
  battery-optimization; `adb shell dumpsys deviceidle force-idle`, kirim `message`, ukur p50/p95 (10×).
  Kriteria: p95 <10 dtk → long-poll cukup (tanpa MQTT); 10–60 dtk → long-poll + sinkron; >60 dtk →
  buka kembali ADR 0031 (MQTT).
- **R3 latensi**: pakai kueri di runbook; ambil angka di akhir pilot 2 minggu.

### B5 — Inventaris & harga rugged (Fase 1)

- Heartbeat tambahan: battery cycle count / health (API 34 `EXTRA_CYCLE_COUNT` atau intent OEM Zebra).
- Sinkronkan model/OS/patch (sebagian ada) — tutup "inventaris lengkap" yang masih separuh.

---

## C. Server lisensi terpusat + enforcement lisensi di server distribusi

Tujuan: satu **Cendoryx Central** (a.k.a. Portal Pusat) yang (1) menerbitkan lisensi bertanda tangan,
(2) memonitor semua server distribusi (on-prem + VPS SaaS) yang terdaftar, (3) melihat lisensi + tenant/
perusahaan penyewa per server, dan (4) mencatat aktivitas (jenis sertifikat yang di-deploy, subscribe/
perpetual, dll). Ini menggabungkan Fase 3 + Fase 6, dimulai dari lapisan **enforcement** dulu.

### C1 — Enforcement lisensi di server distribusi (server/ — wajib dulu)

Tanpa ini, lisensi hanyalah dokumen. Modul `internal/license`:

- Parse + verifikasi file lisensi Ed25519 (public key tertanam) — field: instance ID, seat, edisi,
  tipe (monthly/annual/perpetual), expiry, `maintenance_until` (ADR 0008).
- Hitung **seat** = perangkat terdaftar aktif; tolak enrollment melebihi seat.
- Edisi gating (Essential/Professional/Enterprise) mematikan fitur (mis. Shift Mode & OEMConfig hanya
  Professional+; remote view hanya Enterprise).
- Expiry → grace period → **read-only** (policy perangkat tetap berlaku; admin tak bisa mutasi).
- Aktivasi online (kunci lisensi → central) dan offline (file/QR terikat Instance ID).
- Dashboard: tampilkan seat terpakai/tersisa + edisi + status lisensi (ganti "kuota tersembunyi" hari ini).

### C2 — Instance registry & telemetri (central + server distribusi)

- Setiap instance distribusi **mendaftar** ke Central: Instance ID, platform (SaaS/on-prem), versi,
  edisi, kontak, region.
- **Phone-home** (online saja; gzip JSON/proto): seat terpakai, jumlah device/alert/shift, status
  lisensi, versi software, uptime. On-prem berinternet → periodik; on-prem 100% offline → tidak ada
  live telemetri (hanya tersinkron saat operator mengaktivasi lewat file/QR).

### C3 — Central (komponen baru `central/` — monorepo, binary Go sendiri)

- **Perintah API/halaman pemilik**: registrasi server, daftar server, status/last-seen, peta lisensi,
  event aktivitas.
- **Otoritas lisensi**: terbitkan/cabut/perpanjang lisensi; audit setiap perubahan (subscribe,
  perpetual, perubahan seat, deploy jenis sertifikat PKI).
- **Monitoring per server**: ikhtisar health, drift lisensi (lokal ≠ terbitan), alert bila server
  hilang kontak melebihi ambang.

### C4 — Billing & customer portal (menyusul)

- Akun pelanggan, langganan (monthly/annual/perpetual), invoice — Xendit/Midtrans/Stripe (region ID).
- Dashboard partner (multi-tenant) & white-label — tahap akhir komersial.

> Catatan desain: Central adalah **surface operasional pemilik** dahulu (monitor + otoritas lisensi),
> bukan langsung portal self-service publik. Portal self-service pelanggan/partner ditambahkan belakangan.

---

## Urutan & dependensi

```
A (policy lengkap) ──────────────┐
B (pilot Zebra/OEMConfig) ───────┼──► pilot pertama di klocker dengan kebijakan+staging nyata
C1 (enforcement lisensi) ────────┤
C2 (telemetri) ──────────────────┴──► C3 (Central) → C4 (billing/portal)
```

Rekomendasi prioritas:

1. **A dulu** — paling tinggi leverage, risiko rendah, dan "fully enforced" kebanyakan tinggal
   menyelesaikan pola yang sudah ada (4 rule + pola apply idempoten) ke rule baru.
2. **B berjalan paralel** — B1 (kunci signing) butuh keputusan pemilik; B4 (Doze/latensi) bisa jalan
   sekarang karena TC22 sudah di USB.
3. **C1 menyusul** — lisensi baru bermakna setelah perangkat benar-benar bisa dihitung seat-nya (A+B
   stabil); C2→C4 dibangun setelah C1.

Karena B4 (Doze) dan A saling independen, keduanya bisa dikerjakan serentak dengan dua worktree
(pola yang sudah dipakai di workplan-parallel).

## Keputusan yang perlu dikonfirmasi (dengan default rekomendasi)

1. **Kustodi kunci signing rilis** (B1) — default: cloud KMS/HSM; ini milik pemilik.
2. **On-prem 100% offline** — default: aktivasi via file/QR terikat Instance ID, *tanpa* live
   telemetri; monitor hanya saat konek. Alternatif: wajib phone-home periodik (mengorbankan
   "sungguh offline").
3. **Lingkup Central (C3)** — default: surface operasional pemilik dulu; self-service pelanggan
   belakangan.
4. **Prioritas alur kerja** — default: A → B (paralel) → C1 → C2/C3 → C4.

## Estimasi (single developer, jujur)

| Alur | Isi | Estimasi |
|---|---|---|
| A | rule baru + re-assert + editor UI + uji | ±1–2 minggu |
| B | kunci signing (setelah keputusan), StageNow, OEMConfig spike, Doze/latensi | ±1–3 minggu (spike OEMConfig paling tak tentu) |
| C1 | enforcement lisensi di server + dashboard | ±1 minggu |
| C2–C3 | registry + telemetri + Central | ±2–4 minggu (komponen baru) |
| C4 | billing + portal | menunggu C1–C3 stabil; skala komersial |

Batas nyata: B3 (OEMConfig managed-config dari server kita) dan B1 (kustodi kunci) membutuhkan
keputusan/validasi di luar kode; C2/C3 adalah komponen Go baru yang paling besar.