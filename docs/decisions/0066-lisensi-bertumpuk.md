# ADR 0066: Lisensi bertumpuk (paket seat) — format v3, 0.3.0

- Status: Diusulkan (desain), 2026-12-21. Belum ada kode.
- Sumber keputusan pemilik: `memory/license-multipackage.md` (Q22–Q28, 2026-12-18).
- Di luar cakupan 0.3.0 (rencana lanjutan): (b) modul tambahan berbayar, (c) edisi per kelompok perangkat.
  Skema dan API di bawah menyisakan ruang untuk keduanya: `kind` adalah string tertutup, `packages[]`
  entri punya `package_id` stabil, dan `extra`/field tak dikenal ditolak di v3 (bukan dibuang), jadi
  `kind: "module"` atau `scope` per perangkat bisa ditambah sebagai v3.1 aditif di masa depan.

## 1. Konteks dan kondisi sekarang

Lisensi saat ini = satu payload v2 bertanda tangan Ed25519 untuk satu instalasi:

- Format: `server/internal/license/license.go:39` (`Payload`: format_version, instance_id,
  instance_key_fingerprint, key_id, seats, edition, term, issued_at, expires_at, maintenance_until);
  kanonik = `json.Marshal` struct, diverifikasi di `license.go:163`; validasi `license.go:196`;
  evaluasi `Evaluate` `license.go:259`; fitur per edisi `HasFeature` `license.go:280`.
- Lisensi Server (LS) menerbitkan satu baris `license_issued` per panggilan:
  `POST /v1/installations/{id}/licenses` `server/internal/licenseserver/server.go:748`,
  tanda tangan `Authority.SignLicenseV2` `authority.go:699`, simpan `PGStore.IssueLicense`
  `store.go:994` dan `MemStore.IssueLicense` `memstore.go:684`; trial dicek di `trialVerdict`
  `types.go:1700`; status turunan `computeAuthoritativeLicenseState` `types.go:1196`;
  void = `POST /v1/licenses/{id}/revoke` `server.go:994`; rekey `RekeyInstallation` `store.go:901`/`memstore.go:632`.
- Check-in: `handleInstallationCheckIn` `server.go:1923` mengirim `latest_license.signed_file` (atau
  revoked). MDM mengirim `CheckInPayload` `types.go:913` termasuk `server_version`, `installed_issued_at`.
- Penerapan di MDM: `Lifecycle.check/check` `lifecycle.go:560`, `ApplySignedLicense` `lifecycle.go:239`,
  penolakan penggantian `CheckReplacementFloor` `lifecycle.go:502`, high-water mark jam
  `lifecycle.go:188` + `store.AdvanceLicenseHighWaterMark` `store/license.go:263`; resolusi efektif
  `store.ResolveEffectiveLicense` `store/license.go:325`; gate tulis baca-saja di
  `httpapi/handler.go:514-545`; `GET /v1/license` `httpapi/license.go:217`; seat dicek saat
  enroll `store/enroll.go:447` (`checkSeat`) dengan advisory lock `cendoryx.seat:instance`.
- Tabel: central `license_issued` `server/migrations-central/0002_license_server.sql:103`;
  MDM `instance_license` singleton `server/migrations/0046_instance_license.sql:4`.
- UI: kartu MDM `web/src/pages/settings/LicenseCard.tsx:38`; wizard LS `server/internal/licenseserver/ui/app.js:2579`
  (`KINDS`: Baru/Perpanjang/Tambah seat/Ubah edisi/Trial) dan submit `app.js:2847`. "Tambah seat"
  saat ini menerbitkan lisensi baru yang **menggantikan** total seat lama.
- Reminder yang ada: hanya alert `license.server_unreachable` bila LS tak terjangkau dan habis ≤30 hari
  (`store/backup_health.go:147`) lewat antrean `alert_notification` (Email/Telegram, migrasi
  `0024_alert_notification.sql`).

Kebutuhan: beberapa paket per instalasi; seat total = jumlah seat paket aktif; edisi efektif dari paket
dasar; trial terpisah; void per paket; MDM lama tetap v2.

## 2. Keputusan dan alternatif yang ditolak

1. **Satu SET bertanda tangan** (`format_version: 3`) memuat seluruh paket aktif instalasi. MDM hanya
   menerima set utuh; tidak ada berkas per paket.
2. **Nomor urut monotonik `sequence`** per instalasi. Set baru selalu `sequence+1` (terbit, tambah,
   perpanjang, void, rekey, trial). MDM menolak `sequence <= terpasang`.
3. **Edisi efektif dari paket dasar** (`kind: "base"` atau `"edition"`), paket `seats` mewarisi edisi
   dasar; `trial` tidak menaikkan edisi (Q27).
4. **Total seat = Σ seats paket aktif** (tidak void, belum kedaluwarsa, atau masih dalam grace 14 hari).
   Paket habis/void langsung mengurangi seat; perangkat berlebih tidak dihapus → mode baca-saja (gate
   tulis yang sudah ada `handler.go:532`, enroll ditolak `ErrSeatLimitReached`).
5. **Maintenance perpetual** = terpanjang di antara paket perpetual aktif; paket berjangka = `expires_at`-nya.
6. **Void per paket** di LS = terbitkan set baru tanpa paket itu (paket ditandai `voided_at` di DB untuk
   riwayat; tidak muncul di set).
7. **Trial sekali per instalasi**, hanya bila tidak ada paket lain, dan **otomatis hilang** dari set
   saat paket berbayar pertama terbit.
8. **Rekey** menerbitkan set baru untuk semua paket.
9. **Kompatibilitas**: MDM < 0.3.0 (melaporkan `server_version` < 0.3.0 saat check-in) hanya boleh
   punya ≤1 paket. LS menolak paket ke-2 dengan 409 `legacy_mdm_single_package`, dan menerbitkan **v2**
   (paket tunggal, = paket dasar) untuk instalasi itu. MDM ≥ 0.3.0 mendapat **v3**.
10. **Batas jam monoton** sudah ada (`EffectiveTime` `license.go:82`, high-water `lifecycle.go:188`);
    v3 memakai `max(issued_at set, high_water)` yang sama, ditambah penolakan set dengan `issued_at`
    jauh di depan jam (`> now + 5 menit`).
11. **14 hari tanpa check-in (online)**: hanya peringatan di UI, tanpa memotong fitur (Q28).

Ditolak:
- Berkas v2 terpisah per paket: total tidak atomik, bisa di-mix-and-match, tidak ada urutan → replay paket void.
- Edisi efektif = tertinggi dari paket aktif (Q23 awal): paket `seats` murah atau trial bisa menginflasi edisi (Q27).
- Multi-paket untuk MDM lama: biner lama hanya membaca `seats`/`edition` tunggal; akan salah hitung seat atau menolak field baru (`decodeJSON` ketat).
- Menghitung seat di MDM saja / mengirim set saat enroll: memperluas permukaan; seat sudah otoritatif di LS.
- Menghapus perangkat berlebih otomatis: kehilangan data; diganti baca-saja.

## 3. Format v3

### 3.1 Skema JSON berkas

```json
{
  "set": {
    "format_version": 3,
    "set_id": "<instance_id UUID>",
    "instance_key_fingerprint": "<64 hex>",
    "key_id": "k2026a",
    "sequence": 7,
    "issued_at": "2026-12-21T08:00:00Z",
    "packages": [
      {
        "package_id": "b0f1c2e4-...-uuid",
        "kind": "base",            // base | seats | edition | trial   (string tertutup)
        "seats": 50,
        "edition": "professional", // wajib utk base/edition/trial; utk seats = edisi warisan dasar (informasi)
        "term": "annual",          // monthly | annual | perpetual
        "issued_at": "2026-12-21T08:00:00Z",
        "expires_at": "2027-12-21T08:00:00Z",   // null utk perpetual
        "maintenance_until": null               // wajib utk perpetual, null utk berjangka
      }
    ]
  },
  "signature": "<base64 Ed25519 atas json.Marshal(set)>"
}
```

Aturan nilai (divalidasi di `license`):
- `format_version == 3`; `set_id` = `instance_id` (UUID kanonik); fingerprint 64-hex; `key_id` dikenal keyring.
- `sequence >= 1`, `issued_at` sama dengan `issued_at` tiap paket yang baru diterbitkan pada set itu; paket lama
  mempertahankan `issued_at` aslinya.
- `packages` tidak kosong, maksimum 64, `package_id` unik dan stabil lintas set (UUID yang dibuat saat paket
  pertama kali terbit; dipakai untuk void, perpanjang, dan audit).
- `kind`: `base` (maks 1), `edition` (maks 1, hanya mengubah edisi efektif dengan seat-nya sendiri; Q27 "paket
  Naik edisi"), `seats` (banyak), `trial` (maks 1, hanya bila `packages` hanya berisi trial itu).
- `seats` 1..1.000.000; `edition` ∈ essential|professional|enterprise; `term` ∈ monthly|annual|perpetual;
  perpetual: `expires_at == null && maintenance_until != null`; berjangka: `expires_at != null`.
- `kind: trial` wajib `term: monthly` dan `expires_at = issued_at + 1 bulan`.
- Tidak ada field lain di dalam `package` (strict decode), supaya versi mendatang tidak bisa diselundupkan.

### 3.2 Kanonikalisasi dan tanda tangan
Sama seperti v2: tanda tangan Ed25519 atas `json.Marshal(set)` (struct Go dengan urutan field tetap,
`time.Time` UTC RFC3339Nano, tanpa `omitempty` untuk field yang bermakna-null → pakai pointer `*time.Time`
dengan tag tanpa `omitempty` agar `null` ikut tertandatangani). `signature` = base64. `key_id` ada di
dalam `set`; keyring memilih kunci berdasarkan `key_id` (rotasi kunci sama dengan v2, `authority.go`).
`sequence`, `set_id`, `instance_key_fingerprint` semuanya tercakup tanda tangan.

### 3.3 Penerbitan oleh LS
- `SignLicenseV3(inst, packages, sequence, now)` membangun `set`, menandatangani dengan kunci aktif
  (kode bersama dengan `SignLicenseV2` `authority.go:699`; ekstrak helper penandatangan).
- Untuk MDM lama (`mdm_supports_v3 == false`, lihat §5), `IssueLicense` hanya menerima paket tunggal
  `kind=base` dan memanggil `SignLicenseV2` lama → berkas v2 identik dengan hari ini. Tidak ada perubahan
  bagi MDM 0.2.8/0.2.9.
- Varian v3 disimpan di kolom `license_issued_set` (satu baris per set, `set jsonb` berisi signed file).

### 3.4 Aturan penerimaan di MDM (`license.VerifySetForInstallation`)
MDM **menolak seluruh set** (tidak menyimpan apa pun, mempertahankan set lama) bila:
1. signature/key_id tidak sah, atau decode gagal/field tak dikenal;
2. `set_id != instance_settings.instance_id` atau fingerprint ≠ kunci instalasi;
3. `sequence <= license.set_sequence` terpasang (kecuali belum pernah ada set v3 → sequence 0);
4. ada set v3 terpasang dan `format_version < 3` (downgrade v3→v2 ditolak); v2 hanya boleh mengganti v2
   dengan aturan `CheckReplacementFloor` yang ada (`issued_at` lebih baru);
5. `issued_at` > `EffectiveTime + 5 menit` (jam dimundurkan / set dari masa depan);
6. melanggar aturan nilai §3.1 (mis. 2 `base`, trial bercampur paket lain).

MDM lama tidak pernah menerima v3 (LS tidak mengirimkannya). Bila MDM versi baru menerima v2 (instalasi
yang belum dimigrasi ke v3), ia memetakan v2 → set sintetis satu paket `base` dengan `sequence 0`;
begitu v3 pertama datang (`sequence 1`), v2 tidak bisa menimpanya lagi.

### 3.5 Algoritma agregasi (fungsi murni bersama, dipakai MDM & LS)
`license.Aggregate(set, now) Aggregate`:
- Paket *aktif*: tidak di-void (void hanya tercermin karena tidak ada di set) dan (`perpetual` atau
  `now <= expires_at + GracePeriod`). Paket berjangka yang lewat `expires_at` masih dihitung sampai
  akhir grace (14 hari, sama `GracePeriod` `license.go:34`), lalu tidak.
- `seats_total = Σ seats` paket aktif. Bila 0 → state `expired`/`unlicensed`.
- `edition`: dari paket `base` aktif; jika tidak ada base tapi ada `edition` aktif, ambil edition aktif;
  jika hanya `seats`/`trial` → `essential` (tidak menaikkan). Trial: `edition = essential` dan fitur berbayar
  tidak terbuka (`HasFeature` dengan `essential`), hanya menambah seat.
- `state`: `valid` bila masih ada paket aktif berbayar dan (semua paket aktif belum habis); `grace` bila
  paket **dasar** sudah lewat `expires_at` tapi dalam grace; `expired` bila dasar lewat grace atau tak ada
  paket aktif; `revoked` bila set terakhir dari LS `revoked` (revokasi instalasi).
  Paket `seats` yang habis tidak mengubah edisi, hanya mengurangi `seats_total`.
- `maintenance_until` = `max(maintenance_until)` paket perpetual aktif; `expires_at` = min `expires_at`
  dari paket berjangka aktif yang terdekat (untuk tanggal "paket X berakhir").
- Mode baca-saja: jika `devices_used > seats_total` atau `state ∈ {expired, revoked, invalid}` → gate tulis
  `writeBlockedReason` (`handler.go:532`) mengembalikan alasan; perangkat tidak dihapus, enroll baru
  ditolak `ErrSeatLimitReached` (`enroll.go:492`). Jika nanti penambahan paket atau paket habis membuat
  seat cukup lagi, tulis terbuka otomatis.
- Untuk kompatibilitas DTO: `LicenseRecord`/`licenseStateDTO` tetap mengisi `seats`, `edition`, `term`,
  `expires_at`, `maintenance_until` dari hasil agregasi.

## 4. Skema DB

### 4.1 Central (License Server) — migrasi `0015_license_packages.sql`
```sql
CREATE TABLE license_license_set (
  id uuid PRIMARY KEY,
  installation_id uuid NOT NULL REFERENCES license_installation(id) ON DELETE CASCADE,
  sequence bigint NOT NULL CHECK (sequence >= 1),
  key_id text NOT NULL REFERENCES license_authority_key(key_id) ON DELETE RESTRICT,
  format_version integer NOT NULL CHECK (format_version IN (2, 3)),
  issued_at timestamptz NOT NULL,
  signed_file jsonb NOT NULL,
  reason text NOT NULL DEFAULT '',       -- issue | add_package | renew | upgrade | trial | void | rekey
  issued_by uuid REFERENCES license_operator(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (installation_id, sequence)
);
CREATE TABLE license_package (
  id uuid PRIMARY KEY,                    -- package_id stabil
  installation_id uuid NOT NULL REFERENCES license_installation(id) ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('base','seats','edition','trial')),
  seats integer NOT NULL CHECK (seats BETWEEN 1 AND 1000000),
  edition text NOT NULL CHECK (edition IN ('essential','professional','enterprise')),
  term text NOT NULL CHECK (term IN ('monthly','annual','perpetual')),
  issued_at timestamptz NOT NULL,
  expires_at timestamptz,
  maintenance_until timestamptz,
  voided_at timestamptz,                 -- void per paket
  voided_reason text NOT NULL DEFAULT '',
  voided_by uuid REFERENCES license_operator(id),
  voided_set_id uuid REFERENCES license_license_set(id),   -- set yang menghapusnya
  created_set_id uuid REFERENCES license_license_set(id),  -- set yang pertama memuatnya
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX license_package_one_base ON license_package (installation_id) WHERE kind = 'base' AND voided_at IS NULL;
CREATE UNIQUE INDEX license_package_one_trial ON license_package (installation_id) WHERE kind = 'trial';
CREATE INDEX license_package_inst_idx ON license_package (installation_id) WHERE voided_at IS NULL;
```
`license_issued` (v2) tetap dipertahankan untuk MDM lama dan riwayat; untuk instalasi v3, `license_issued`
tidak lagi ditulis (set yang otoritatif). `sequence` dialokasikan di dalam transaksi `SELECT ... FROM
license_installation ... FOR UPDATE` (lock yang sudah ada di `IssueLicense` `store.go:1004`) lalu
`max(sequence)+1`; `UNIQUE (installation_id, sequence)` adalah pengaman terakhir sekaligus jawaban race
penerbitan bersamaan (§8). `MemStore` mencerminkan struktur yang sama (map per instalasi + mutex yang
sudah ada). `license_installation` mendapat kolom `mdm_capabilities text[]` (dari check-in) atau cukup
`supports_v3 boolean NOT NULL DEFAULT false`.

### 4.2 MDM — migrasi `0067_license_sets.sql`
```sql
CREATE TABLE license_set (                 -- riwayat set terpasang (append-only oleh role privileged)
  singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
  format_version integer NOT NULL CHECK (format_version IN (2,3)),
  set_id uuid NOT NULL, sequence bigint NOT NULL CHECK (sequence >= 0),
  key_id text NOT NULL, issued_at timestamptz NOT NULL,
  signed_file jsonb NOT NULL, installed_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE license_package (
  package_id uuid PRIMARY KEY, set_sequence bigint NOT NULL,
  kind text NOT NULL CHECK (kind IN ('base','seats','edition','trial')),
  seats integer NOT NULL, edition text NOT NULL, term text NOT NULL,
  issued_at timestamptz NOT NULL, expires_at timestamptz, maintenance_until timestamptz
);
```
- `instance_settings['license.signed_file']` tetap menjadi sumber utama (dibaca kode lama & test);
  `license_set` adalah proyeksi + penjaga `sequence` anti-replay (disimpan di tabel milik role privileged
  sama seperti `instance_license`; `cendoryx_app` tetap hanya SELECT).
- **Migrasi data**: baris `instance_settings['license.signed_file']` (atau `instance_license`) v2 yang ada
  menjadi set v3 `sequence 0` dengan satu paket `base` (`package_id = uuid v5 dari (set_id, issued_at)` agar
  deterministik), ditandai `legacy` di audit; sama sekali tidak mengubah isi berkas v2 yang terpasang.
  Migrasi idempoten: `INSERT ... ON CONFLICT (singleton) DO NOTHING`, dijalankan ulang aman (PG).
- **Reminder**: tabel dedup `license_reminder_log (threshold_days int, expires_at timestamptz, package_id
  uuid, sent_at timestamptz, channel text, PRIMARY KEY (threshold_days, expires_at, package_id, channel))`
  atau cukup kunci di `instance_settings['license.reminders_sent']` (JSON) — pilih tabel (PG & MemStore
  konsisten, mudah diuji).
- **High-water**: pakai `instance_settings['license.high_water_at']` yang ada (`store/license.go:23`);
  tidak ada kolom baru.

### 4.3 Migrasi data lisensi LS yang ada
Instalasi yang sudah punya `license_issued` non-revoked: baris terbaru yang non-revoked menjadi
`license_package` `base` (package_id = uuid v5 deterministik), dan dibuat `license_license_set` v2
`sequence 0` (signed_file lama) agar daftar paket langsung lengkap. Idempoten via `ON CONFLICT`.
Setelahnya, penerbitan pertama untuk instalasi itu (jika MDM ≥ 0.3.0) adalah v3 `sequence 1`.

## 5. API baru/berubah

### LS (peran operator, origin check seperti rute yang ada)
- `POST /v1/installations/{id}/licenses` — **berubah**: body `{ "action": "new"|"renew"|"seats"|"edition"|"trial",
  "package_id"?: uuid, "seats"?: int, "edition"?: string, "term"?: string, "months"?: int, "maintenance_months"?: int }`.
  - `seats` → paket `kind=seats` baru (tambah seat; edisi ikut dasar).
  - `edition` → paket `kind=edition` baru (naik edisi) atau perpanjang paket `edition`/`base` yang ada.
  - `renew` → perpanjang `expires_at` paket tertentu (`package_id`, default base).
  - `trial` → paket trial (tetap sekali per instalasi; ditolak 409 `trial_not_allowed` bila ada paket lain/trial pernah ada).
  - `new` → buat paket `base`.
  - Instalasi MDM lama (belum `supports_v3`) dengan ≥1 paket aktif → 409 `legacy_mdm_single_package`
    ("MDM instalasi ini < 0.3.0; hanya satu paket diizinkan"). Paket pertama → dijawab berkas v2 (kompatibel).
  Respons: `{ set, packages:[...], legacy: bool }`.
- `POST /v1/installations/{id}/packages/{package_id}/void` — void per paket (alasan wajib); menerbitkan set
  baru tanpa paket itu; audit `license.package_void`; menolak 409 `last_base_package` bila itu satu-satunya
  paket (gunakan revoke instalasi agar bisa lepas total) — atau diizinkan? → pertanyaan pemilik, rekomendasi: izinkan
  void base terakhir (set kosong = tanpa lisensi → read-only), lebih sederhana dan konsisten "void per paket".
- `POST /v1/installations/{id}/rekey` (perilaku baru pada `RekeyInstallation`): setelah kunci baru terdaftar,
  terbitkan set `sequence+1` untuk semua paket aktif.
- `GET /v1/installations/{id}/packages` — daftar paket (aktif, void, habis) + status turunan per paket.
- `GET /v1/installations/{id}/license-sets/latest` — set terbaru (signed file) untuk operator.
- Check-in: `CheckInPayload` menambah `mdm_capabilities: ["license.v3"]` (atau `license_format_max: 3`) dan
  `installed_sequence: int`. `server_version` sudah ada; LS menyimpan `supports_v3` dari kapabilitas
  (lebih andal dari parsing string versi). Respons check-in: `resp.License` berisi signed set v3 untuk
  MDM v3, atau signed v2 untuk MDM lama. `revoked` tetap untuk revoke instalasi penuh.
  `computeAuthoritativeLicenseState` (`types.go:1196`) ganti sumber ke paket aktif pada set terbaru.

### MDM
- `GET /v1/license` — DTO `licenseStateDTO` (`httpapi/license.go:312`) menambah:
  `set_sequence`, `packages: [{package_id, kind, seats, edition, term, issued_at, expires_at,
  maintenance_until, status: active|grace|expired|voided, days_left}]`, `aggregate: {seats_total,
  edition, state, maintenance_until, expires_at}`, `checkin_stale_days` (bila > 14 hari online tanpa check-in),
  dan `reminders: [...]` untuk banner. Field lama (`seats`, `edition`, dll.) tetap diisi dari agregat.
- `POST /v1/instance/license` (impor berkas) dan jalur task queue `ApplySignedLicense` menerima v3; aturan §3.4.
- `POST /v1/instance/license/check-now` tidak berubah; check-in mengirim kapabilitas + `installed_sequence`.

## 6. UI

- **Wizard LS** (`ui/app.js:2579`, `KINDS`): pisahkan menjadi "Tambah paket seat" (menambah paket `seats`,
  **tidak lagi mengganti total** — label & deskripsi berubah; riwayat lama tetap "menggantikan"),
  "Naik edisi" (paket `edition`, hanya naik, butuh dasar aktif), "Perpanjang paket" (pilih `package_id`,
  tanggal baru disambung dari tanggal berakhir), "Trial", "Paket baru (dasar)". `kindAvailability`
  (`app.js:2591`) disesuaikan; instalasi MDM lama hanya menampilkan opsi yang menghasilkan v2 dan tombol
  tambah paket ke-2 dinonaktifkan dengan alasan.
- **Detail instalasi LS**: tabel paket (`package_id` pendek, jenis, seat, edisi, berakhir, status, aksi
  Void/Perpanjang/Naik edisi), total seat, edisi efektif, riwayat set (`sequence` naik).
- **Kartu MDM** (`LicenseCard.tsx:38`): hero tetap (edisi efektif, seat terpakai/total, tanggal);
  tambah **daftar paket** (jenis, seat, berakhir, badge status/grace), peringatan bila `devices_used >
  seats_total` ("kelebihan perangkat: mode baca-saja"), dan peringatan "belum check-in N hari".
- **Banner reminder**: di atas halaman (komponen banner yang ada di settings/overview), per paket yang
  berakhir dalam 60/30/14/7/1 hari atau baru habis, dengan tombol "Tutup untuk hari ini" (klien).

## 7. Reminder kedaluwarsa

- **Titik ambang**: 60, 30, 14, 7, 1 hari sebelum `expires_at` paket berjangka aktif; dan saat habis
  (lewat `expires_at`, masuk grace) / void (terdeteksi saat set baru terpasang).
- **Ditentukan di MDM** (setiap tick lifecycle, `lifecycle.go:822` `tick`), karena paket ada di set lokal
  dan jamnya monoton (`EffectiveTime`); LS tidak bisa menjamin email terkirim (konfigurasi ada di MDM).
- **Kanal**: banner dashboard (`GET /v1/license.reminders`), dan Email/Telegram yang sudah ada lewat
  `alert` + `alert_notification` (`store/backup_health.go:151` `raiseInstanceAlert`,
  `notify/notify.go`), jenis alert `license.package_expiring` (severity warning) dan `license.package_expired`.
- **Deduplikasi**: tabel `license_reminder_log` dengan kunci `(package_id, expires_at, threshold)` unik;
  dikirim sekali per paket per ambang per `expires_at` (perpanjat menjadikan ambang berlaku lagi).
- **Penerima**: semua tenant aktif yang `alert_notification`-nya punya Email/Telegram terkonfigurasi
  (`ExpiryTenants` + konfigurasi notifikasi); banner dilihat instance admin/semua pengguna dashboard.
- Saat paket habis: reminder "habis" dikirim sekali; pengurangan seat terjadi otomatis di agregasi.

## 8. Celah keamanan dan mitigasi

| Celah | Mitigasi |
|---|---|
| Inflasi edisi (paket kecil/trial menaikkan edisi) | Edisi hanya dari `base`/`edition`; `trial` & `seats` diabaikan untuk edisi; aturan divalidasi di LS dan di `Aggregate`. |
| Paket penyedia edisi tertinggi habis → fitur turun mendadak | `edition` yang habis tidak menaikkan edisi; peringatan 60/30/… hari; rekomendasi: paket `edition` di-renew lewat wizard; tanpa lock-in di kode. |
| Replay set lama / paket void dikembalikan | Signature + `sequence` monoton; MDM menolak `sequence <= terpasang`; void = set baru `sequence+1`. MDM offline tetap memakai set terpasang sampai check-in berikutnya (batas yang diterima: revokasi butuh check-in; 14 hari tanpa check-in hanya peringatan per Q28). |
| Rollback jam | `EffectiveTime` (max jam dinding, high-water, issued_at, lastCheckIn) yang ada; v3 menolak `issued_at` > jam + 5 menit; high-water maju di setiap simpan (`lifecycle.go:188`). Batas jujur: root host yang menghapus baris DB bisa memundurkan (tetap risiko yang terdokumentasi `license.go:77`). |
| Pencurian set | Set terikat `set_id = instance_id` + `instance_key_fingerprint`; kunci privat instalasi di MDM tidak keluar; salinan di mesin lain ditolak. |
| Race penerbitan bersamaan (dua operator menambah paket) | Transaksi `FOR UPDATE` pada `license_installation` + `UNIQUE (installation_id, sequence)`; set yang kalah retry atau 409 `sequence_conflict` — tidak pernah dua set ber-sequence sama. |
| Multi-paket di MDM lama | LS menolak (`supports_v3` false), tidak mengirim v3. |
| Trial berulang | `UNIQUE (installation_id) WHERE kind='trial'` + cek "tidak ada paket lain"; trial hilang otomatis dari set saat paket berbayar pertama terbit. |
| Set terpotong/downgrade v3→v2 | `VerifySetForInstallation` menolak format <3 bila `license_set` terpasang v3. |
| Field asing | Decode ketat (tidak dikenal → tolak) seperti `decodeJSON` LS saat ini. |

## 9. Rencana implementasi, uji, risiko, pertanyaan terbuka

### Tahapan & commit (cabang `release/0.3.0-stacked-licenses`)
- **Fase A** — format+agregasi+DB (~2–3 hari): `license.Set`/`VerifySet`/`Aggregate` + unit test
  (termasuk golden JSON kanonik), migrasi central `0015` + `MemStore`, migrasi MDM `0067` + permintaan
  data. Commit: `feat(license): format v3 set bertanda tangan dan agregasi paket`; `feat(db): tabel set/paket lisensi`.
- **Fase B** — LS API+UI (~3–4 hari): `SignLicenseV3`, `IssueLicenseSet` (transaksi+sequence), void per paket,
  rekey set, endpoint daftar paket/set terbaru, check-in `supports_v3` + `installed_sequence`, wizard & tabel UI.
  Commit per endpoint: `feat(licenseserver): terbitkan set v3 dan paket bertumpuk`, `feat(licenseserver-ui): wizard paket`.
- **Fase C** — MDM terapan+kartu+reminder (~3 hari): `ApplySignedLicense`/check-in v3, `ResolveEffectiveLicense`
  dari agregat, `GET /v1/license` paket, `LicenseCard.tsx` daftar paket + banner, reminder + dedup + alert.
  Commit: `feat(mdm): terapkan set v3 dan kartu paket`, `feat(mdm): reminder kedaluwarsa paket`.
- **Fase D** — migrasi+kompatibilitas+uji (~2 hari): backfill data, uji kompatibilitas dua arah, e2e.
  Commit: `test(license): kompatibilitas MDM lama/baru dan e2e paket`.
- **Fase E** — dokumen+build 0.3.0 (~1 hari): panduan rilis `docs/release/0.3.0`, ADR status Diterapkan.
  Total estimasi: **~11–13 hari kerja** (1 pengembang).

### Rencana uji
- Unit (`go test ./server/internal/license`): kanonik v3, tolak field asing, 2 base, trial bercampur, sequence
  sama/lebih kecil, downgrade v3→v2, `issued_at` masa depan, agregasi (seat total, edisi dari base, trial
  tidak menaikkan edisi, grace 14 hari, maintenance max, paket habis mengurangi seat → read-only).
- PG-backed (`*_pg_test.go` mengikuti pola `audit_029_pg_test.go`): migrasi idempoten, `UNIQUE(installation_id,
  sequence)` pada dua transaksi paralel, void → set baru, rekey semua paket, trial sekali, backfill data lama.
- End-to-end dua proses (pola `E:\gotmp-k2\cdx-audit\e2e-audit.cjs` / `server/dev/e2e-license-server.cjs`):
  LS + MDM berjalan, check-in v3, tambah paket seat, void → MDM read-only bila perangkat > seat, paket
  habis → reminder & banner. Tambah kasus kompatibilitas: MDM lama (0.2.9) ↔ LS baru (v2, tolak paket ke-2);
  MDM baru ↔ LS lama (hanya v2 → set sintetis sequence 0, jalan).

### Risiko
- Dua sumber kebenaran sementara (`license_issued` v2 vs set v3) — mitigasi: satu instalasi hanya satu rezim
  (`supports_v3`), `license_issued` dibekukan untuk v3.
- MDM baru ke LS lama: LS lama hanya mengirim v2 → MDM memetakan ke set 1 paket (fitur jalan, paket belum ada).
- Beban perubahan besar di jalur keamanan lisensi; wajib test PG dan e2e sebelum rilis.
- Trial & edisi `edition`: semantik "Naik edisi" dengan seat sendiri perlu disepakati (§ pertanyaan).

### Pertanyaan terbuka untuk pemilik (dengan rekomendasi)
1. Void paket `base` terakhir: izinkan (set tanpa paket → read-only) atau tolak dan arahkan ke revoke instalasi?
   Rekomendasi: **izinkan** agar "void per paket" konsisten.
2. Paket `edition` ("Naik edisi"): apakah menambah seat sendiri atau hanya seat 1 sebagai penanda? Rekomendasi:
   **seat 1 penanda**, seat tetap dihitung dari `base` + `seats`.
3. Perpanjang: apakah `renew` satu paket bisa mengubah seat/edisi sekaligus, atau perpanjang saja?
   Rekomendasi: **perpanjang saja**; perubahan lain = paket baru.
4. `sequence` awal untuk instalasi yang baru migrasi: 1 (set v3 pertama) — set v2 lama disimpan sebagai
   `sequence 0`. Rekomendasi: ya.
5. Retensi set lama di LS (riwayat): simpan selamanya atau batasi N set terakhir? Rekomendasi: **simpan
   semua** (audit), cukup ringan.
6. Apakah email/Telegram reminder dikirim ke semua tenant aktif atau hanya admin instance? Rekomendasi:
   **semua tenant aktif yang punya kanal** (perilaku alert yang ada).
7. Ambang "14 hari tanpa check-in": hitung dari `last_check_in` sukses terakhir; bila MDM belum pernah
   check-in (baru impor offline) — tampilkan? Rekomendasi: tampilkan sebagai info, bukan peringatan merah.
