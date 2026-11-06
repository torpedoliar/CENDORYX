# Rencana Lanjutan — T yang masih bisa dikerjakan

Dibuat dari audit Turn 21 (komit `3ebe51b`/`527386f`). Skor saat ini 32/40 (80%).
Tujuan: menutup sisa capacity/DoD yang **tidak terblokir** oleh hardware/toolchain/konsen,
lalu naikkan skor hanya dengan bukti.

## Status ringkas

| T | Sisa yang bisa dilanjutkan | Blokir? |
|---|---|---|
| T12 | E2E forward-path web filter | Kode selesai; tinggal bukti (env emulator) |
| T13 | a. Settings alert-channel/offline threshold; b. Kiosk builder → policy; c. chart Reports live; **d. RuleEditor belum ekspos `web_filter`/`location`/`wifi`** | Tidak (murni web + API) |
| T15 | OEMConfig spike | Bisa di TC22 (25315524700876) dgn restore; butuh kehati-hatian |
| T16 | MSI | Terblokir: **dotnet SDK tidak terpasang** + WiX tidak ada |
| T17 | Remote view | Terblokir: konsen MediaProjection (tidak ada API silent capture untuk DO standar) |
| T10 | Bukti lokasi di perangkat | Retry konsen emulator (`appops`/`pm grant`) |

---

## P0 — T12: bukti E2E forward-path (web filter)

**State:** `DnsFilterVpnService` sudah lengkap: establish → blokir (NXDOMAIN sintetis,
sudah terbukti `unknown host`) → forward query ke DNS jaringan lewat socket ter-proteksi.
Bug akar `DatagramPacket` offset/length tertukar sudah diperbaiki (`f7f779e`), compile +
JVM test hijau. Row 18 tetap 0 karena bukti "domain yang diizinkan tetap ter-resolve"
belum diambil ulang.

**Langkah:**

1. Pulihkan emulator 5554 (atau pakai 5556) — `adb kill-server && adb start-server`,
   `emulator -avd <name> -no-snapshot-load`; pastikan `adb shell echo alive` OK.
2. Pasang APK agent std (build `:app:assembleDebug`) ke emulator; enroll via
   `server/dev/e2e-emulator.ps1` (atau jalur mTLS bila enrollment memakai client cert).
3. Terapkan policy berisi `web_filter {mode: "blocklist", domains: ["blocked.example"]}`
   (jalur §7/§8 ledger, atau POST policy draft + publish via API).
4. Bukti **blokir**: `adb shell` → `nslookup blocked.example` → `unknown host`.
5. Bukti **izinkan**: `nslookup www.google.com` → A record kembali (bukan hang).
6. Setelah proof: `adb shell dumpsys connectivity | grep -i vpn` untuk mencatat tun aktif;
   berhentikan VPN (`ACTION_STOP`) agar flag `webFilterActive` kembali false (jujur).

**DoD:** dua perintah `nslookup` di atas dengan output terekam; row 18 naik ke **1** bila
keduanya hijau (blokir + izinkan). Skor 32 → 33.

**Estimasi:** 30–60 menit (mayoritas waktu = pulihkan emulator).

---

## P1 — T13.a: Settings → API (alert channel + offline threshold)

**State:** `SettingsPage.tsx` murni state lokal (`tenant` dari mock); menyimpan admin
hanya di memori. Server has no runtime route untuk setting alert/offline — semuanya env
(`CENDORYX_ALERT_EMAIL_TO`, `CENDORYX_ALERT_TELEGRAM_CHAT_ID`, ambang offline konstanta
global). Jadi "live" butuh sisi server dulu.

**Langkah:**

1. Migrasi baru (append-only, setelah 0032): tabel `tenant_settings` (tenant_id PK/FK
   RLS row-level, `smtp_*`, `telegram_*`, `offline_threshold_minutes`, `updated_by`,
   `updated_at` non-null).
2. Store: `GetTenantSettings`/`UpsertTenantSettings` + grant kolom di `dev/app-role.sql`.
3. HTTP: `GET /v1/settings` (read, semua role) + `PUT /v1/settings` (write, `settings`
   capability — role owner/admin), origin-guard seperti policy/enrollment (ADR 0044).
4. Wiring server: sweeper offline memakai `offline_threshold_minutes` bila di-set,
   fallback konstanta global; notifikasi baca channel dari tabel bila terisi (bukan hanya env).
5. Web: `SettingsPage` masuk mode "api" (pola `resolveApiBase` + `useSession` seperti
   PoliciesPage/ReportsPage) — GET saat mount, PUT saat save, label `settings.localOnly`
   diganti "tersimpan ke server" saat mode api. Demo mode tetap default mock.

**DoD:** `PUT` tertulis → `GET` terbaca → sweeper memakai ambang baru (tes PG + HTTP);
label demo tetap untuk mode tanpa API. Row 37 bisa naik bertahap 0,5 → (bertambah).
Bagian admins/RBAC editor bisa tetap read-only di fase ini (pengelolaan user/role adalah
backlog terpisah, belum ada tabel user selain admin bootstrap).

**Estimasi:** 3–5 jam (server + web). Potongan terbesar yang tersisa di T13.

---

## P1 — T13.b: Kiosk builder → policy (deduplicated ke API policy)

**State:** `KioskBuilderPage.tsx` murni mock (`kioskModel.ts`). Tetapi API policy sudah
ada (`savePolicyDraft`/`publishPolicy` + rule `kiosk {allowlist:[]}`). Jadi builder bisa
"publish" profil kiosk sebagai draft policy `kiosk` lalu `publishPolicy`.

**Langkah:**

1. Add helper di `lib/api.ts` bila belum ada: baca list policy (sudah ada
   `fetchPolicies`), lalu `savePolicyDraft` + `publishPolicy`.
2. Mapping `KioskConfig` → rule JSON `{ kiosk: { allowlist: [pkgs] } }`.
3. `KioskBuilderPage` mode api: tombol Publish → save draft (rev dari detail) + publish;
   mewakili "Kiosk builder → policy" live. Preview tetap memakai data lokal sebagai kanvas
   visual (bukan sumber kebenaran).

**DoD:** Publish dari builder menghasilkan policy `kiosk` tersimpan/publish (bukti HTTP
atau tampil di PoliciesPage mode api). Satu alur baru E2E (sesuai DoD T13).

**Estimasi:** 2–3 jam.

---

## P1 — T13.c: chart Reports dari API

**State:** `ReportsPage.tsx` sudah campuran: `fetchUsageReport` live (custody), tapi chart
kepatuhan (`reportFor`) dan `scheduledReports` masih mock. `fetchDevices` + `fetchCommandSummary`
sudah ada di `api.ts`.

**Langkah:**

1. Wire occupancy/device lodge data dari `fetchDevices` (connection_state/battery) ke
   chart ringkas "sentimeter perangkat" di ReportsPage mode api.
2. Data CSV/scheduled-report tetap mock pelabelan (obyek `ScheduledReport`), dengan banner
   "demo" saat `resolveApiBase() === null`, dan sumber live saat tersambung.

**DoD:** minimal satu chart (`usage`/`devices`) me-render dari API nyata, bukan
`reportFor`; demo-mode tetap memakai mock. (Bisa digabung dengan T13.b sebagai "satu alur
baru" untuk DoD T13 bila kekurangan waktu.)

**Estimasi:** 1–2 jam.

---

## P2 — T13.d: RuleEditor ekspos `web_filter` + `location` + `wifi`

**Temuan audit:** server `policyrules` sudah memvalidasi `web_filter` (T12) dan `location`
(T10); agent `PolicyRules.parse` sudah membaca keduanya. Tapi web `RuleEditor.KNOWN_RULES`
hanya berisi 11 rule lama (`auto_time`…`usb`) dan **tidak** mendaftarkan `web_filter`,
`location`, `wifi`. Artinya policy yang memuat rule ini jatuh ke "unknown rule" (JSON mentah)
di editor live — sebuah mismatch "feature yang belum terimplementasi" yang langsung muncul
setelah T12.

**Langkah:**

1. Tambah `web_filter` ke `KNOWN_RULES` + editor terstruktur kecil: `mode` (off/blocklist/
   allowlist) + textarea `domains` (satu host per baris, tanpa wildcard/scheme/port —
   validasi ringan mirror `validDomain` server).
2. Tambah `location` editor: toggle + interval (bila skema agent memakai interval; jika
   opt-in bool saja, sediakan toggle).
3. `wifi` didefer ke T15/T12-berikutnya karena validator server belum punya rule `wifi`
   (jangan tambah di web dulu — server tetap validator).

**DoD:** draft policy dengan `web_filter` tak lagi muncul di panel "unknown rule"; payload
masih lolos validasi server (tes: save draft → 200, bukan 400 naming the rule).

**Estimasi:** 1 jam. Nilai tinggi kualitas: menutup celah T12 di UI.

---

## Terblokir (butuh keputusan/hardware pemilik — dicatat, bukan dikerjakan paksa)

### T15 — OEMConfig/StageNow
Spike `setApplicationRestrictions` ke paket Zebra OEMConfig Powered by MX dari rule
`oem_config` **bisa** dicoba di TC22 (`25315524700876`, hidup). Persyaratan: (1) set
restriction, (2) baca balik bahwa terbaca, (3) **pulihkan** di `finally`. StageNow tetap ½
sampai staging manual pemilik. Risiko: menyentuh perangkat fisik; lakukan hanya dengan
izin pemilik dan protokol restore eksplisit. **Jangan dikerjakan otomatis tanpa go-ahead.**

### T16 — MSI Windows
Blokir nyata: `dotnet --version` → "No .NET SDKs were found" dan WiX tool tidak terpasang.
Untuk melanjutkan butuh: (1) instal .NET SDK, (2) `dotnet tool install --global wix`
(atau WiX Toolset v3/v4), (3) build `.wixproj` untuk `agent-windows`. Inti agent (enroll+
heartbeat+command+inventory) sudah selesai (`c5c5ce4`); MSI hanya baris 36.

### T17 — Remote view
Tidak ada API Android untuk tangkapan layar diam/silent bagi Device Owner standar;
MediaProjection butuh konsen pengguna. Opsi tetap: (a) Zebra MX `DisplayInspect`/peripheral
(jalur OEM — selaras T15), (b) terima keterbatasan & dokumentasikan sebagai keputusan produk,
(c) tangkapan atas-permintaan lewat command yang meminta operator memasang/konfirmasi.
Butuh keputusan pemilik, bukan kerja malam.

### T10 — Lokasi
Pipeline server + agent lengkap (`dd57037`); tersisa bukti `geo fix` memicu alert. Retry
konsen lokasi emulator: `adb shell appops set <pkg> FINE_LOCATION allow` +
`pm grant ... android.permission.ACCESS_FINE_LOCATION`, lalu `telnet localhost 5554` →
`geo fix`. Murah; coba hanya bila emulator sudah pulih (berbarengan T12).

---

## Urutan eksekusi yang disarankan

1. **T12 E2E** (pulihkan emulator → nslookup blokir+izinkan) — menutup row 18, skor 33.
2. **T13.d** (`web_filter` di RuleEditor) — murah, menutup celah T12 di UI.
3. **T13.b + T13.c** (kiosk builder → policy + satu chart live) — memenuhi DoD T13
   "satu alur baru E2E", row 37 naik.
4. **T13.a** (Settings → API) — potongan terbesar; bisa jadi turn tersendiri.
5. T15/T16/T17/T10 — tunda sampai pemilik membuka blokir (hardware/toolchain/konsen/izin).

Target realistis setelah langkah 1–3: **33–34/40 (83–85%)** dengan bukti; sisanya terblokir
oleh keputusan/hardware pemilik.