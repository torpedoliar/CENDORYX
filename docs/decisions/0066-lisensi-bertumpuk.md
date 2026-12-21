# ADR 0066: Lisensi bertumpuk (paket seat) — format v3, 0.3.0

- Status: Diusulkan (desain, revisi 2 — 2026-12-21). Belum ada kode.
- Sumber keputusan pemilik: `memory/license-multipackage.md` (Q22–Q28, 2026-12-18) dan jawaban lanjutan
  2026-12-21 atas pertanyaan ADR sebelumnya: #1, #2, #4, #5, #6, #7 setuju rekomendasi; #3 memilih **B**
  (perpanjangan boleh sekaligus mengubah masa berlaku, seat, dan edisi). Satu konflik belum diputuskan:
  definisi "paket habis langsung mengurangi seat" vs grace 14 hari — dibahas di §9.4 (belum diambil
  keputusan; tidak mengubah bagian lain dokumen selain titik yang ditandai).
- Di luar cakupan 0.3.0 (rencana lanjutan): (b) modul tambahan berbayar, (c) edisi per kelompok perangkat.
  Skema dan API di bawah menyisakan ruang untuk keduanya: `kind` adalah string tertutup, `packages[]`
  entri punya `package_id` stabil, dan field tak dikenal ditolak di v3 (bukan dibuang), jadi
  `kind: "module"` atau `scope` per perangkat bisa ditambah sebagai v3.1 aditif di masa depan.

## 1. Konteks dan kondisi sekarang

Lisensi saat ini = satu payload v2 bertanda tangan Ed25519 untuk satu instalasi:

- Format: `server/internal/license/license.go:39` (`Payload`: format_version, instance_id,
  instance_key_fingerprint, key_id, seats, edition, term, issued_at, expires_at, maintenance_until);
  kanonik = `json.Marshal` struct, diverifikasi di `license.go:163`; validasi `license.go:196`;
  evaluasi `Evaluate` `license.go:259`; `GracePeriod` 14 hari `license.go:34`; fitur per edisi
  `HasFeature` `license.go:280`.
- Lisensi Server (LS) menerbitkan satu baris `license_issued` per panggilan:
  `POST /v1/installations/{id}/licenses` `server/internal/licenseserver/server.go:748`,
  tanda tangan `Authority.SignLicenseV2` `authority.go:699`, simpan `PGStore.IssueLicense`
  `store.go:994` dan `MemStore.IssueLicense` `memstore.go:684`; trial dicek di `trialVerdict`
  `types.go:1700`; status turunan `computeAuthoritativeLicenseState` `types.go:1196`;
  void = `POST /v1/licenses/{id}/revoke` `server.go:994`; rekey `RekeyInstallation` `store.go:901`/`memstore.go:632`.
- Check-in: `handleInstallationCheckIn` `server.go:1923` mengirim `latest_license.signed_file` (atau
  revoked). MDM mengirim `CheckInPayload` `types.go:913` termasuk `server_version`, `installed_issued_at`.
- Penerapan di MDM: `Lifecycle.check` `lifecycle.go:560`, `ApplySignedLicense` `lifecycle.go:239`,
  penolakan penggantian `CheckReplacementFloor` `lifecycle.go:502`, high-water mark jam
  `lifecycle.go:188` + `store.AdvanceLicenseHighWaterMark` `store/license.go:263`; resolusi efektif
  `store.ResolveEffectiveLicense` `store/license.go:325`, `EffectiveEdition()` `store/license.go:147`;
  gate tulis baca-saja di `httpapi/handler.go:514-545` (`writeBlockedReason` hanya memeriksa status
  revoked/invalid/expired; status `grace` tetap boleh menulis); `GET /v1/license` `httpapi/license.go:217`,
  DTO `licenseStateDTO` `license.go:312`, `editionGate` `license.go:354`;
  seat dicek saat enroll `store/enroll.go:447` (`checkSeat`; valid **dan grace** dihitung,
  `enroll.go:470-492`) dengan advisory lock `cendoryx.seat:instance`.
- Tabel: central `license_issued` `server/migrations-central/0002_license_server.sql:103`;
  MDM `instance_license` singleton `server/migrations/0046_instance_license.sql:4`.
- UI: kartu MDM `web/src/pages/settings/LicenseCard.tsx:38`; wizard LS `server/internal/licenseserver/ui/app.js:2579`
  (`KINDS`: Baru/Perpanjang/Tambah seat/Ubah edisi/Trial; Perpanjang sekarang sudah bisa mengubah seat
  dan edisi, `app.js:2623-2650`) dan submit `app.js:2847`. "Tambah seat" saat ini menerbitkan lisensi baru
  yang **menggantikan** total seat lama.
- Reminder/notifikasi yang ada: alert `license.server_unreachable` bila LS tak terjangkau dan habis ≤30 hari
  (`store/backup_health.go:147-172`) lewat antrean `alert_notification` (Email/Telegram, migrasi
  `0024_alert_notification.sql`). Penerima ditentukan `tenantAlertDelivery` `store/settings.go:112-132`
  (nilai per-tenant `tenant_settings.alert_email_to`/`alert_telegram_chat_id` menang atas default instalasi;
  string kosong mematikan kanal tenant) dan hanya dikirim bila transport siap
  (`AlertDelivery.EmailTransport`/`TelegramTransport`, `store/notification.go:37-46`, diisi
  `cmd/cendoryx/main.go:412`). Tenant mengubah `/v1/settings` (butuh `settings.write` = owner,
  `httpapi/settings.go:27`, validasi `:88-102`); default instalasi lewat `/v1/instance/settings`
  (khusus instance admin, `httpapi/instance_settings.go:27-46`) atau env
  `CENDORYX_ALERT_EMAIL_TO`/`CENDORYX_ALERT_TELEGRAM_CHAT_ID` (`config/config.go:380-391`).

Kebutuhan: beberapa paket per instalasi; seat total = jumlah seat paket aktif; edisi efektif dari paket
dasar; trial terpisah; void per paket; MDM lama tetap v2.

## 2. Keputusan dan alternatif yang ditolak

1. **Satu SET bertanda tangan** (`format_version: 3`) memuat seluruh paket aktif instalasi. MDM hanya
   menerima set utuh; tidak ada berkas per paket. Set boleh berisi `packages: []` (hasil void paket
   terakhir) — sah bertanda tangan, berarti tanpa entitlement → baca-saja.
2. **Nomor urut monotonik `sequence`** per instalasi. Set baru selalu `sequence+1` (terbit, tambah,
   perpanjang, void, rekey, trial). MDM menolak set yang lebih rendah; **set yang sama persis**
   (`sequence` sama dan isi kanonik identik) diterima ulang secara **idempoten** (no-op), sedangkan
   `sequence` sama dengan isi berbeda ditolak sebagai konflik (§3.4).
3. **Edisi efektif dari paket dasar/edisi.** Kandidat edisi hanya paket yang dihitung ber-`kind` `base`
   atau `edition`; edisi efektif = peringkat tertinggi di antara kandidat (tidak ada → `essential`). Paket
   `seats` hanya menambah seat dan mewarisi edisi efektif; `trial` tidak menaikkan edisi (Q27). Paket
   `edition` ("Naik edisi") adalah **penanda seat 1** (Q #2): `seats` wajib 1 dan **tidak dihitung** dalam
   total seat; hanya boleh terbit dengan edisi lebih tinggi dari edisi `base` aktif.
4. **Total seat = Σ seats paket yang dihitung ber-`kind` `base`, `seats`, `trial`** (paket `edition`
   dikecualikan sebagai penanda). Paket void langsung hilang dari set sehingga langsung mengurangi seat;
   perangkat berlebih tidak dihapus → mode baca-saja (gate tulis `handler.go:532` diperluas dengan cek
   `devices_used > seats_total`, enroll ditolak `ErrSeatLimitReached` dengan total seat yang sama). Kapan
   paket **kedaluwarsa** berhenti dihitung (tepat di `expires_at` vs setelah grace 14 hari) **belum
   diputuskan** — §9.4; algoritma memusatkannya di satu fungsi `PackageCounted(pkg, now)`.
5. **Maintenance perpetual** = terpanjang `maintenance_until` di antara paket perpetual yang dihitung;
   paket berjangka = `expires_at`-nya; ringkasan `expires_at` = yang terdekat.
6. **Void per paket** di LS = set baru `sequence+1` tanpa paket itu; paket ditandai `ended_at`/
   `ended_reason='void'` di DB untuk riwayat. **Void paket `base` terakhir diizinkan** (Q #1): set kosong →
   tanpa entitlement → baca-saja; revoke instalasi tetap ada untuk kasus penuh.
7. **Perpanjangan (renew) mengubah paket di tempat** (Q #3 opsi B): `package_id` tetap sama, set
   `sequence+1`, `issued_at` paket menjadi waktu perpanjangan. Dalam satu aksi boleh sekaligus mengubah
   **masa berlaku** (tambah bulan / maintenance), **seat** (hanya `base`/`seats`), dan **edisi** (hanya
   `base`/`edition`). **Menaikkan edisi tidak pernah menambah seat** — jumlah seat hanya berubah bila
   operator mengisi field seat secara eksplisit. Nilai lama tetap terbaca di set-set sebelumnya (Q #5) dan
   audit `license.renew` mencatat sebelum/sesudah. Detail §5.
8. **Trial sekali per instalasi** (penanda permanen `license_installation.trial_used_at`), hanya bila tidak
   ada paket lain, dan **otomatis hilang** dari set saat paket berbayar pertama terbit. Renew paket trial
   mengubahnya menjadi paket `base` berbayar (perilaku wizard sekarang: "Trial yang diperpanjang/diubah
   menjadi lisensi reguler"), `package_id` tetap, `trial_used_at` tidak dihapus.
9. **Rekey** menerbitkan set baru untuk semua paket aktif.
10. **Kompatibilitas**: MDM < 0.3.0 (melaporkan kapabilitas saat check-in) hanya boleh punya ≤1 paket. LS
    menolak paket ke-2 untuk instalasi itu dengan 409 `legacy_mdm_single_package`, dan menerbitkan **v2**
    (paket tunggal) untuk MDM lama. MDM ≥ 0.3.0 mendapat **v3**. Lisensi v2 yang ada menjadi paket `base`
    pertama dengan `sequence 0`; set v3 pertama untuk instalasi itu `sequence 1` (Q #4).
11. **Batas jam monoton** sudah ada (`EffectiveTime` `license.go:82`, high-water `lifecycle.go:188`);
    v3 memakai `max(issued_at set, high_water)` yang sama, ditambah penolakan set dengan `issued_at`
    jauh di depan jam (`> now + 5 menit`).
12. **14 hari tanpa check-in (online)**: hanya peringatan di UI, tanpa memotong fitur (Q28). Ambang
    dihitung dari `last_check_in` sukses terakhir; bila MDM belum pernah check-in (hasil impor offline),
    tampil sebagai **info**, bukan peringatan merah (Q #7).
13. **Reminder hanya ke penerima yang dikonfigurasi dan berwenang** (Q #6): kanal Email/Telegram yang
    diatur lewat jalur berizin (tenant owner / instance admin / env operator) dan transportnya siap; tidak
    diturunkan otomatis dari akun admin. Banner hanya untuk sesi dashboard ber-`devices.read`. Detail §7.
14. **Semua set disimpan di LS selamanya** (Q #5): set adalah riwayat lengkap paket (termasuk nilai lama
    sebelum renew dan paket sebelum void), tanpa tabel riwayat terpisah.

Ditolak:
- Berkas v2 terpisah per paket: total tidak atomik, bisa di-mix-and-match, tidak ada urutan → replay paket void.
- Edisi efektif = tertinggi dari semua paket aktif (Q23 awal): paket `seats` murah atau trial bisa menginflasi edisi (Q27).
- Paket `edition` menambah seat sendiri (Q #2 memilih penanda seat 1), mengubah edisi turun, atau menambah seat saat edisi dinaikkan: dicegah validasi & UI.
- Renew hanya perpanjang tanggal (rekomendasi awal): pemilik memilih B agar setara wizard "Perpanjang" sekarang.
- Multi-paket untuk MDM lama: biner lama hanya membaca `seats`/`edition` tunggal; akan salah hitung seat atau menolak field baru (`decodeJSON` ketat).
- Menghapus perangkat berlebih otomatis: kehilangan data; diganti baca-saja.
- Menolak set yang sama persis diterima ulang: check-in mengirim set terbaru berulang kali; harus idempoten.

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
        "edition": "professional", // wajib utk base/edition/trial; utk seats = edisi warisan (informasi)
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
- `sequence >= 1`, `issued_at` sama dengan `issued_at` tiap paket yang baru diterbitkan/diperpanjang pada
  set itu; paket lain mempertahankan `issued_at` aslinya.
- `packages` 0..64 entri; kosong (`[]`) hanya bermakna "tidak ada entitlement" (hasil void paket terakhir).
  `package_id` unik dan stabil lintas set (UUID dibuat saat paket pertama kali terbit; tetap sama saat renew).
- `kind`: `base` (maks 1), `edition` (maks 1; `seats == 1` **wajib** sebagai penanda; edisinya harus
  peringkat lebih tinggi dari edisi `base` aktif saat terbit atau saat renew), `seats` (banyak), `trial`
  (maks 1, dan hanya boleh ada bila `packages` tepat berisi trial itu).
- `seats` 1..1.000.000 (untuk `kind: edition` harus 1); `edition` ∈ essential|professional|enterprise;
  `term` ∈ monthly|annual|perpetual; perpetual: `expires_at == null && maintenance_until != null`;
  berjangka: `expires_at != null`.
- `kind: trial` wajib `term: monthly` dan `expires_at = issued_at + 1 bulan`.
- Tidak ada field lain di dalam `package` (strict decode), supaya versi mendatang tidak bisa diselundupkan.

### 3.2 Kanonikalisasi dan tanda tangan
Sama seperti v2: tanda tangan Ed25519 atas `json.Marshal(set)` (struct Go dengan urutan field tetap,
`time.Time` UTC RFC3339Nano; field bermakna-null memakai pointer `*time.Time` **tanpa** `omitempty` agar
`null` ikut tertandatangani). `signature` = base64. `key_id` ada di dalam `set`; keyring memilih kunci
berdasarkan `key_id` (rotasi kunci sama dengan v2, `authority.go`). `sequence`, `set_id`,
`instance_key_fingerprint`, dan seluruh `packages` tercakup tanda tangan; mengubah satu field = set baru.

### 3.3 Penerbitan oleh LS
- `SignLicenseV3(inst, packages, sequence, now)` membangun `set`, menandatangani dengan kunci aktif
  (kode bersama dengan `SignLicenseV2` `authority.go:699`; ekstrak helper penandatangan).
- Untuk MDM lama (`supports_v3 == false`, lihat §5), `IssueLicense` hanya menerima satu paket `kind=base`
  dan memanggil `SignLicenseV2` lama → berkas v2 identik dengan hari ini. Tidak ada perubahan bagi MDM
  0.2.8/0.2.9.
- Set v3 disimpan di `license_license_set` (satu baris per set, `signed_file jsonb` berisi berkas
  bertanda tangan, `sequence` unik per instalasi).

### 3.4 Aturan penerimaan di MDM (`license.VerifySetForInstallation`)

Keadaan terpasang yang disimpan: `installed_sequence` (`S`, 0 untuk set v2 hasil migrasi) dan hash kanonik
set terpasang (`C = sha256(json.Marshal(set))`). MDM **tidak pernah menyimpan sebagian**; setiap penolakan
mempertahankan set lama.

Penolakan mutlak (set tidak sah):
1. signature/key_id tidak sah, decode gagal, atau field tak dikenal;
2. `set_id != instance_settings.instance_id` atau fingerprint ≠ kunci instalasi;
3. melanggar aturan nilai §3.1 (mis. 2 `base`, trial bercampur paket lain, `edition` dengan `seats != 1`);
4. `issued_at` > `EffectiveTime + 5 menit` (set dari masa depan / jam dimundurkan);
5. ada set v3 terpasang dan set masuk `format_version < 3` (downgrade v3→v2 ditolak).

Aturan urutan (set sah, tetapi diterima/diabaikan):
6. `sequence > S` → diterima dan dipasang sebagai set baru; high-water mark maju, `installed_sequence`
   dan hash set diperbarui, audit "license.installed" satu kali.
7. `sequence == S` dan hash kanonik **identik** (`C` sama) → **idempoten**: set yang sama diterima ulang
   (check-in berulang, impor ulang berkas, task central dengan berkas sama) adalah no-op sukses; hanya
   bookkeeping check-in yang diperbarui, tanpa pasang ulang/audit ganda. Signature tetap diverifikasi.
   Agregat yang dihitung ulang dari set ini pada `EffectiveTime` yang sama selalu identik karena
   `Aggregate` fungsi murni atas (set, waktu efektif); pada waktu efektif lebih lambat hasilnya mengikuti
   jam monoton itu (bukan keadaan tersimpan yang menyimpang).
8. `sequence == S` dan hash kanonik **berbeda** → tolak sebagai `set_conflict` (kemungkinan
   equivocation/tamper); jangan pasang; catat log/alert; laporkan di check-in.
9. `sequence < S` → tolak pasang sebagai `stale_set` (replay set lama/paket void); set terpasang tetap.
   Ini bukan kegagalan check-in: hasil check-in tetap `ok`, MDM mengirim `installed_sequence = S` sehingga
   LS tahu ia tertinggal (`mdm_ahead`, §5) dan set berikutnya dialokasikan `> S`.
10. v2 masuk saat v2 terpasang: aturan `CheckReplacementFloor` lama (`issued_at` sama = idempoten seperti
    hari ini; lebih baru = ganti; lebih lama = tolak). v2 masuk saat v3 terpasang ditolak oleh poin 5.

MDM lama tidak pernah menerima v3 (LS tidak mengirimkannya). MDM versi baru yang menerima v2 (LS masih
lama atau instalasi belum dimigrasi) memetakannya ke set sintetis satu paket `base` dengan `sequence 0`,
`package_id = uuid v5(set_id, issued_at)` deterministik; v2 berikutnya mengganti set sintetis itu menurut
aturan v2; begitu v3 pertama (`sequence >= 1`) terpasang, v2 tidak bisa menimpanya lagi.

### 3.5 Algoritma agregasi (fungsi murni bersama, dipakai MDM & LS)

`license.Aggregate(set, now) Aggregate` — deterministik atas (set, `EffectiveTime`):
- **Paket dihitung** (`PackageCounted(pkg, now)`): paket ada di set (yang sudah void/superseded tidak ada di
  set). `perpetual` selalu dihitung. Paket berjangka: apakah berhenti tepat di `expires_at` atau setelah
  `expires_at + GracePeriod` (14 hari, `license.go:34`) **belum diputuskan** (§9.4); fungsi ini adalah
  satu-satunya titik yang berubah saat pemilik memilih, dan dipakai sama oleh MDM dan LS.
- **`seats_total`** = Σ `seats` paket dihitung ber-`kind` `base`, `seats`, `trial`. Paket `edition`
  (penanda seat 1) **tidak** dijumlahkan (Q #2). `0` bila set kosong atau tidak ada paket dihitung.
- **Edisi efektif**: kandidat = paket dihitung ber-`kind` `base` atau `edition`; ambil peringkat edisi
  tertinggi (essential < professional < enterprise); tidak ada kandidat → `essential`. `trial` tidak
  pernah menjadi kandidat (tidak menaikkan edisi); `seats` mewarisi hasil ini. Hak fitur memakai edisi
  efektif ini (`HasFeature` `license.go:280`, `editionGate` `httpapi/license.go:354`, `EffectiveEdition()`
  `store/license.go:147`). Konsekuensi "kemampuan entitlement paket dasar" yang perlu disadari (berkaitan
  langsung dengan §9.4): paket `base` adalah sumber edisi; bila `base` sudah tidak dihitung, kandidat
  tinggal paket `edition` (bila ada dan masih dihitung) — tanpa itu edisi efektif turun ke `essential`
  walaupun paket `seats` masih tersisa; dan paket `seats` tidak pernah "mengangkat" edisinya sendiri.
- **State**: `revoked` bila `license.connection.Revoked` (revoke instalasi penuh); selain itu `expired` bila
  tidak ada paket dihitung (termasuk set kosong hasil void terakhir); `grace` bila ada paket dihitung yang
  melewati `expires_at` (hanya mungkin pada opsi grace §9.4); selain itu `valid`. Status per paket untuk
  UI: `active` | `grace` | `expired`; paket yang sudah void tidak ada di set.
- **Maintenance**: `maintenance_until` = max `maintenance_until` paket perpetual dihitung (`base`/`seats`/
  `edition`). `expires_at` ringkasan = min `expires_at` paket berjangka dihitung (tanggal paket terdekat
  berakhir).
- **Mode baca-saja**: tulis ditolak (`writeBlockedReason` `handler.go:532`) bila state ∈ {expired, revoked,
  invalid} **atau** `devices_used > seats_total` (perluas gate dengan `CountInstallationDevices`
  `store/license.go:629`); perangkat tidak dihapus; enroll baru ditolak `ErrSeatLimitReached`
  (`enroll.go:492`). Penambahan paket/perpanjangan yang membuat seat cukup membuka tulis otomatis.
- **DTO kompatibel**: `LicenseRecord`/`licenseStateDTO` (`httpapi/license.go:312`) tetap mengisi `seats`,
  `edition`, `term`, `expires_at`, `maintenance_until` dari hasil agregasi, ditambah daftar paket (§5).

## 4. Skema DB

### 4.1 Central (License Server) — migrasi `0015_license_packages.sql`
```sql
CREATE TABLE license_license_set (
  id uuid PRIMARY KEY,
  installation_id uuid NOT NULL REFERENCES license_installation(id) ON DELETE CASCADE,
  sequence bigint NOT NULL CHECK (sequence >= 0),   -- 0 = backfill v2; v3 mulai 1 (Q #4)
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
  id uuid PRIMARY KEY,                    -- package_id stabil, tetap sama saat renew
  installation_id uuid NOT NULL REFERENCES license_installation(id) ON DELETE CASCADE,
  kind text NOT NULL CHECK (kind IN ('base','seats','edition','trial')),
  seats integer NOT NULL CHECK (seats BETWEEN 1 AND 1000000),
  edition text NOT NULL CHECK (edition IN ('essential','professional','enterprise')),
  term text NOT NULL CHECK (term IN ('monthly','annual','perpetual')),
  issued_at timestamptz NOT NULL,         -- terakhir diterbitkan/diperpanjang
  expires_at timestamptz,
  maintenance_until timestamptz,
  ended_at timestamptz,                   -- void atau trial digantikan paket berbayar
  ended_reason text NOT NULL DEFAULT '' CHECK (ended_reason IN ('', 'void', 'trial_superseded')),
  ended_by uuid REFERENCES license_operator(id) ON DELETE SET NULL,
  ended_set_id uuid REFERENCES license_license_set(id),
  created_set_id uuid REFERENCES license_license_set(id),
  updated_set_id uuid REFERENCES license_license_set(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (kind <> 'edition' OR seats = 1)
);
CREATE UNIQUE INDEX license_package_one_base    ON license_package (installation_id) WHERE kind = 'base'    AND ended_at IS NULL;
CREATE UNIQUE INDEX license_package_one_edition ON license_package (installation_id) WHERE kind = 'edition' AND ended_at IS NULL;
CREATE UNIQUE INDEX license_package_one_trial   ON license_package (installation_id) WHERE kind = 'trial'   AND ended_at IS NULL;
CREATE INDEX license_package_inst_idx ON license_package (installation_id) WHERE ended_at IS NULL;

ALTER TABLE license_installation
  ADD COLUMN IF NOT EXISTS supports_v3 boolean NOT NULL DEFAULT false,     -- dari check-in mdm_capabilities
  ADD COLUMN IF NOT EXISTS last_sequence bigint NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS trial_used_at timestamptz,                      -- sekali per instalasi, permanen
  ADD COLUMN IF NOT EXISTS mdm_installed_sequence bigint;                  -- dilaporkan check-in (bisa > last_sequence)
```
- `license_issued` (v2) tetap dipertahankan untuk MDM lama dan riwayat; untuk instalasi v3 (`supports_v3`),
  `license_issued` tidak lagi ditulis — set yang otoritatif.
- **Alokasi `sequence`** dalam satu transaksi `SELECT ... FROM license_installation ... FOR UPDATE` (lock
  yang sudah ada di `IssueLicense` `store.go:1004`):
  `next = GREATEST(last_sequence, COALESCE(mdm_installed_sequence, 0)) + 1`; sisipkan set, perbarui
  `last_sequence`. `UNIQUE (installation_id, sequence)` adalah pengaman terakhir sekaligus jawaban race
  penerbitan bersamaan (§8). `MemStore` mencerminkan struktur & aturan yang sama (map per instalasi +
  mutex yang sudah ada).
- **Renew** memperbarui baris `license_package` di tempat (`seats`, `edition`, `term`, `expires_at`,
  `maintenance_until`, `issued_at`, `updated_set_id`, `updated_at`); nilai lama tetap terbaca di
  `signed_file` set-set sebelumnya (disimpan selamanya, Q #5). Void/trial superseded mengisi `ended_*` dalam
  transaksi yang sama.
- **Trial sekali**: `trial_used_at` diisi saat trial terbit dan tidak pernah dihapus; partial unique
  `license_package_one_trial` menjaga hanya satu paket trial aktif, tetapi pengecekan "pernah trial" memakai
  `trial_used_at` (tetap benar setelah trial di-renew menjadi `base`). Cek "tidak ada paket lain": tidak ada
  baris `license_package` lain dengan `ended_at IS NULL` di luar paket trial itu.

### 4.2 MDM — migrasi `0067_license_sets.sql`
```sql
CREATE TABLE license_set (                 -- set terpasang saat ini (proyeksi + penjaga anti-replay)
  singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
  format_version integer NOT NULL CHECK (format_version IN (2,3)),
  set_id uuid NOT NULL, sequence bigint NOT NULL CHECK (sequence >= 0),
  key_id text NOT NULL, issued_at timestamptz NOT NULL,
  canonical_sha256 text NOT NULL,          -- sha256 json.Marshal(set); untuk idempotensi set sama
  signed_file jsonb NOT NULL, installed_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE license_package (             -- proyeksi paket dari set terpasang (bukan sumber kebenaran)
  package_id uuid PRIMARY KEY, set_sequence bigint NOT NULL,
  kind text NOT NULL CHECK (kind IN ('base','seats','edition','trial')),
  seats integer NOT NULL, edition text NOT NULL, term text NOT NULL,
  issued_at timestamptz NOT NULL, expires_at timestamptz, maintenance_until timestamptz,
  CHECK (kind <> 'edition' OR seats = 1)
);
CREATE TABLE license_reminder_log (
  package_id uuid NOT NULL, threshold text NOT NULL, ref text NOT NULL,
  sent_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (package_id, threshold, ref)   -- ref = expires_at RFC3339 | 'expired@<expires_at>' | 'voided@<sequence>'
);
```
- **Satu kunci penyimpanan**: `instance_settings['license.signed_file']` tetap berisi berkas bertanda tangan
  terbaru — v2 (`license.File`) atau v3 (`{set, signature}`), dideteksi dari bentuknya saat verifikasi.
  Biner 0.2.9 yang membaca berkas v3 gagal `Unmarshal`/verifikasi → `invalid` (baca-saja), bukan
  mengembalikan hak lisensi lama; ini disengaja. `license_set` adalah proyeksi + penjaga `sequence`/hash
  anti-replay (role privileged seperti `instance_license`; `cendoryx_app` hanya SELECT).
- **Migrasi data**: `license.signed_file` (atau `instance_license`) v2 yang ada menjadi `license_set`
  `format_version=2, sequence=0` dengan satu paket `base` (`package_id = uuid v5(set_id, issued_at)`
  deterministik); isi berkas v2 tidak diubah. Idempoten: `INSERT ... ON CONFLICT (singleton) DO NOTHING`;
  aman dijalankan ulang (PG). Proyeksi `license_package` ditulis dalam transaksi yang sama.
- Setiap set baru yang diterima mengganti proyeksi `license_set` + `license_package` secara atomik dalam
  satu transaksi (hapus/isi ulang proyeksi paket); set lama tidak perlu disimpan di MDM (riwayat ada di LS).
- **High-water**: pakai `instance_settings['license.high_water_at']` yang ada (`store/license.go:23`);
  tidak ada kolom baru.

### 4.3 Migrasi data lisensi LS yang ada
Instalasi yang sudah punya `license_issued` non-revoked: baris terbaru yang non-revoked menjadi
`license_package` `base` (`package_id = uuid v5` deterministik), dan dibuat `license_license_set`
`format_version=2, sequence=0` dengan `signed_file` lama agar daftar paket langsung lengkap. `trial_used_at`
diisi dari `MIN(created_at)` baris `license_issued` ber-`kind='trial'` bila ada. `last_sequence` tetap 0.
Idempoten via `ON CONFLICT DO NOTHING`. Penerbitan v3 pertama untuk instalasi itu `sequence 1` (Q #4).

## 5. API baru/berubah

### LS (peran operator, origin check seperti rute yang ada)
- `POST /v1/installations/{id}/licenses` — **berubah**: body
  `{ "action": "new"|"renew"|"seats"|"edition"|"trial", "package_id"?: uuid, "seats"?: int, "edition"?: string,
  "term"?: string, "months"?: int, "add_months"?: int, "maintenance_months"?: int }`.
  - `new` → paket `kind=base` baru.
  - `seats` → paket `kind=seats` baru (tambah seat; edisi = edisi efektif saat itu, informasi; butuh `base`
    aktif).
  - `edition` → paket `kind=edition` baru (`seats` dipaksa 1 penanda; `edition` harus lebih tinggi dari
    edisi `base` aktif; **tidak menambah kuota**; butuh `base` aktif).
  - `trial` → paket trial (sekali per instalasi; ditolak 409 `trial_not_allowed` bila ada paket lain atau
    `trial_used_at` terisi).
  - **`renew`** (Q #3 B) → target `package_id` (default: `base` aktif), harus paket aktif
    (`ended_at IS NULL`; selain itu 409 `package_voided`). Dalam satu aksi boleh mengubah:
    - **masa berlaku**: `add_months` untuk berjangka, `maintenance_months` untuk perpetual — disambung dari
      `max(expires_at, now)`, dibulatkan ke bulan penuh seperti wizard sekarang (`app.js:2623-2650`); wajib
      minimal salah satu dari masa berlaku/seat/edisi diisi (body kosong → 400 `no_change`);
    - **`seats`** (opsional, menggantikan seat paket target; hanya `base`/`seats`; untuk `edition` ditolak
      400 `edition_seats_fixed`); ini satu-satunya cara seat berubah — **mengubah edisi tanpa mengisi
      `seats` tidak menambah seat**;
    - **`edition`** (opsional, menggantikan edisi paket target; hanya `base`/`edition`; untuk `base` boleh
      edisi mana pun karena edisi efektif = tertinggi antara `base` dan paket `edition`; untuk `edition`
      harus tetap lebih tinggi dari edisi `base` aktif).
    - Paket `trial` yang di-renew berubah menjadi `base` berbayar (`kind` → `base`, butuh `seats`/`edition`;
      seat trial dipertahankan bila `seats` tidak diisi; `trial_used_at` tidak dihapus).
    - `package_id` target dipertahankan; `issued_at` paket = `issued_at` set baru; audit `license.renew`
      mencatat nilai sebelum/sesudah (seat, edisi, term, expires_at, maintenance_until).
  - Instalasi MDM lama (`supports_v3=false`) dengan ≥1 paket aktif → 409 `legacy_mdm_single_package`
    ("MDM instalasi ini < 0.3.0; hanya satu paket diizinkan"); paket pertama (dan renew/ubah seat/edisi
    paket tunggal itu) → dijawab berkas v2 lewat `SignLicenseV2` lama (satu berkas v2 dengan seat/edisi/
    masa berlaku baru, setara "menggantikan" hari ini).
  - Respons: `{ set, packages:[...], legacy: bool }`.
- `POST /v1/installations/{id}/packages/{package_id}/void` — void per paket (alasan wajib); set baru
  `sequence+1` tanpa paket itu; audit `license.package_void`. Void paket terakhir (termasuk `base`) →
  `packages: []`; tidak ada 409 khusus (Q #1).
- `POST /v1/installations/{id}/rekey` (perilaku baru pada `RekeyInstallation`): setelah kunci baru terdaftar,
  terbitkan set `sequence+1` untuk semua paket aktif.
- `GET /v1/installations/{id}/packages` — daftar paket (aktif, void, habis) + status turunan per paket.
- `GET /v1/installations/{id}/license-sets` dan `.../license-sets/latest` — semua set (Q #5: disimpan
  selamanya) dan set terbaru untuk operator.
- Check-in: `CheckInPayload` menambah `mdm_capabilities: ["license.v3"]` dan `installed_sequence: int`
  (`server_version` dan `installed_issued_at` tetap dikirim untuk v2). LS menyimpan `supports_v3` dari
  kapabilitas (lebih andal dari parsing versi) dan `mdm_installed_sequence`, serta menambah field bertanda
  tangan `license_sequence` di `CheckInResponse` bersama `license` (signed set v3 untuk MDM v3, signed v2
  untuk MDM lama; `revoked` tetap untuk revoke instalasi penuh).
  - Status pengantaran v3: `mdm_installed_sequence == latest.sequence` → terpasang; `<` → belum terpasang
    (pending); `>` → **`mdm_ahead`**: LS tertinggal (mis. restore cadangan) — tampilkan peringatan operator
    dan alokasi set berikutnya memakai `GREATEST(last_sequence, mdm_installed_sequence)+1` (§4.1) sehingga
    MDM mau menerimanya. MDM yang mengirim `installed_sequence` > set terbaru tetap mendapat set terbaru
    (yang akan ia tolak sebagai `stale_set` sampai operator menerbitkan set baru).
  - `computeAuthoritativeLicenseState` (`types.go:1196`) memakai agregasi set terbaru (paket dihitung)
    untuk `valid`/`grace`/`expired`; `revoked` tetap dari revoke instalasi.

### MDM
- `GET /v1/license` — DTO `licenseStateDTO` (`httpapi/license.go:312`) menambah:
  `set_sequence`, `packages: [{package_id, kind, seats, edition, term, issued_at, expires_at,
  maintenance_until, status: active|grace|expired, days_left, counted: bool}]` (paket void tidak ada di
  daftar; UI menampilkannya sekali lewat banner saat set baru menghapusnya), `aggregate: {seats_total,
  edition, state, maintenance_until, expires_at}`, `checkin_stale_days` (> 14 hari sejak `last_check_in`
  sukses terakhir; `checkin_never: true` sebagai info bila belum pernah check-in), `reminders: [...]` untuk
  banner. Field lama (`seats`, `edition`, dll.) diisi dari agregat.
- `POST /v1/instance/license` (impor berkas) dan jalur task queue `ApplySignedLicense` menerima v3 dengan
  aturan §3.4 yang sama (termasuk idempoten).
- `POST /v1/instance/license/check-now` tidak berubah; check-in mengirim kapabilitas + `installed_sequence`.

## 6. UI

- **Wizard LS** (`ui/app.js:2579`, `KINDS`): menjadi "Tambah paket seat" (menambah paket `seats`, **tidak
  lagi mengganti total** — label & deskripsi berubah; riwayat lama tetap "menggantikan"), "Naik edisi"
  (paket `edition`; 1 seat penanda, **tidak menambah kuota**, hanya naik, butuh `base` aktif), "Perpanjang
  paket" (pilih `package_id`, default `base`; tambah bulan; field **seat** aktif untuk `base`/`seats`; field
  **edisi** aktif untuk `base`/`edition` — mengubah edisi tidak menambah seat; pratinjau menampilkan total
  seat baru = Σ paket lain + seat target yang baru, edisi efektif baru, dan peringatan bila seat <
  perangkat terpakai), "Trial", "Paket baru (dasar)". `kindAvailability` (`app.js:2591`) disesuaikan;
  instalasi MDM lama hanya menampilkan opsi yang menghasilkan v2 dan tambah paket ke-2 dinonaktifkan dengan
  alasan. Konfirmasi void paket terakhir: peringatan "instalasi tanpa lisensi → baca-saja".
- **Detail instalasi LS**: tabel paket (`package_id` pendek, jenis, seat, edisi, berakhir, status, aksi
  Perpanjang/Ubah edisi/Void), total seat (dengan catatan penanda edisi tidak dihitung), edisi efektif,
  riwayat set (`sequence` naik; semua set tersimpan).
- **Kartu MDM** (`LicenseCard.tsx:38`): hero tetap (edisi efektif, seat terpakai/total, tanggal); tambah
  **daftar paket** (jenis, seat, berakhir, badge status active/grace/expired), peringatan bila
  `devices_used > seats_total` ("kelebihan perangkat: mode baca-saja"), dan peringatan/info "belum check-in
  N hari".
- **Banner reminder**: di atas halaman (komponen banner yang ada di settings/overview), per paket yang
  berakhir dalam 60/30/14/7/1 hari atau baru habis, dan pemberitahuan sekali saat paket di-void/disupersede
  (terdeteksi dari set baru), dengan tombol "Tutup untuk hari ini" (klien).

## 7. Reminder kedaluwarsa

- **Titik ambang**: 60, 30, 14, 7, 1 hari sebelum `expires_at` paket berjangka yang dihitung; saat habis
  (`expired`, lewat `expires_at` atau lewat grace tergantung §9.4) dan saat void (paket hilang dari set baru
  yang diterima).
- **Dijalankan di MDM** (setiap tick lifecycle, `lifecycle.go:822` `tick`, dievaluasi minimal harian), karena
  paket ada di set lokal dan jamnya monoton (`EffectiveTime`); LS tidak bisa menjamin email terkirim
  (konfigurasi ada di MDM).
- **Kanal**: banner dashboard (`GET /v1/license.reminders`) dan Email/Telegram lewat `alert` +
  `alert_notification` yang sudah ada (`store/backup_health.go:151-172` `raiseInstanceAlert`,
  `store/notification.go:78-105` `enqueueAlertNotifications`, `notify/notify.go`), jenis alert
  `license.package_expiring` (warning) dan `license.package_expired`/`license.package_voided` (warning).
- **Penerima = hanya yang dikonfigurasi dan berwenang** (Q #6):
  - Email/Telegram hanya ke tujuan yang diatur lewat jalur berizin: per tenant `alert_email_to`/
    `alert_telegram_chat_id` di `tenant_settings` (diubah lewat `PUT /v1/settings`, butuh `settings.write` =
    owner, `httpapi/settings.go:27`, validasi `:88-102`), dengan fallback default instalasi
    `alerts.email_to`/`alerts.telegram_chat_id` (diubah instance admin lewat `/v1/instance/settings`,
    `httpapi/instance_settings.go:27-46`, atau env operator `config/config.go:380-391`). String kosong per
    tenant mematikan kanal itu untuk tenant tersebut (`tenantAlertDelivery` `store/settings.go:112-132`).
  - Hanya kanal yang transportnya siap (`EmailTransport`/`TelegramTransport`, `store/notification.go:37-46`).
  - **Tidak** diturunkan dari alamat email akun admin, tidak menerima tujuan dari request/input pengguna,
    tidak ada broadcast ke tenant yang tidak mengonfigurasi kanal (dan tanpa default instalasi).
  - Alert tersimpan terlihat oleh peran ber-`alerts.read`; banner hanya untuk sesi dashboard terautentikasi
    ber-`devices.read` (`GET /v1/license`, `requireCap` `httpapi/license.go:217`) — isi sama dengan data
    lisensi yang memang sudah boleh dibaca peran itu.
- **Deduplikasi**: `license_reminder_log` kunci `(package_id, threshold, ref)` — sekali per paket per ambang
  per `expires_at` (`ref`), renew mengubah `expires_at` sehingga ambang berlaku lagi; void memakai
  `ref='voided@<sequence>'` sehingga satu kali per kejadian. Baris `alert_notification` mengikuti aturan
  antrean yang ada (satu baris per kanal terkonfigurasi).
- Saat paket habis: reminder "habis" dikirim sekali; pengurangan seat/efek baca-saja mengikuti agregasi
  dan keputusan §9.4.

## 8. Celah keamanan dan mitigasi

| Celah | Mitigasi |
|---|---|
| Inflasi edisi (paket kecil/trial menaikkan edisi) | Edisi hanya dari `base`/`edition` (peringkat tertinggi); paket `edition` wajib `seats=1`, tidak dihitung di total seat, harus lebih tinggi dari `base`; `seats` mewarisi; `trial` tidak pernah jadi kandidat. Divalidasi di LS (terbit/renew) dan di `Aggregate` (MDM & LS). |
| Perubahan edisi/seat lewat renew (Q #3 B) | Hanya operator LS terautentikasi (origin check + step-up seperti rute void, audit `license.renew` sebelum/sesudah); ditandatangani dalam set; edisi tidak menambah seat; MDM memakai aturan yang sama. |
| Paket penyedia edisi tertinggi habis → fitur turun mendadak | Peringatan 60/30/… hari; renew dapat menaikkan edisi `base`/`edition`; tanpa lock-in di kode. Bila `base` tidak lagi dihitung dan hanya `seats` tersisa, edisi efektif `essential` (konsekuensi Q27, ditampilkan di kartu). |
| Replay set lama / paket void dikembalikan | Signature + `sequence` monoton; `sequence < S` ditolak (`stale_set`); void = set baru `sequence+1`. MDM offline tetap memakai set terpasang sampai check-in berikutnya (batas yang diterima: revokasi butuh check-in; 14 hari tanpa check-in hanya peringatan per Q28). |
| Set sama diterima ulang (check-in berulang, impor ganda, task central) | `sequence == S` + hash kanonik identik → idempoten no-op (tanpa pasang ulang/audit ganda); `sequence == S` + hash berbeda → `set_conflict` ditolak (equivocation/tamper). |
| LS restore/rollback tertinggal dari MDM | Check-in membawa `installed_sequence`; bila `> latest.sequence` LS menandai `mdm_ahead`, memberi peringatan operator, dan alokasi berikutnya `GREATEST(last_sequence, mdm_installed_sequence)+1`; MDM menolak set lebih rendah sampai itu terjadi. |
| Rollback jam | `EffectiveTime` (max jam dinding, high-water, issued_at, lastCheckIn) yang ada; v3 menolak `issued_at` > jam + 5 menit; high-water maju di setiap simpan (`lifecycle.go:188`). Batas jujur: root host yang menghapus baris DB bisa memundurkan (risiko terdokumentasi `license.go:77`). |
| Pencurian set | Set terikat `set_id = instance_id` + `instance_key_fingerprint`; kunci privat instalasi di MDM tidak keluar; salinan di mesin lain ditolak. |
| Race penerbitan bersamaan (dua operator menambah/mengubah paket) | Transaksi `FOR UPDATE` pada `license_installation` + `UNIQUE (installation_id, sequence)`; set yang kalah retry atau 409 `sequence_conflict` — tidak pernah dua set ber-sequence sama; renew pada paket yang void di transaksi lain → 409 `package_voided`. |
| Multi-paket di MDM lama | LS menolak (`supports_v3` false), tidak mengirim v3. |
| Trial berulang | `trial_used_at` permanen + partial unique `license_package_one_trial` + cek "tidak ada paket lain"; trial hilang otomatis dari set saat paket berbayar pertama terbit atau saat trial di-renew menjadi `base`. |
| Set terpotong/downgrade v3→v2 | `VerifySetForInstallation` menolak format <3 bila `license_set` terpasang v3. |
| Reminder salah sasaran / kebocoran | Hanya tujuan yang dikonfigurasi lewat jalur berizin dan transport siap; tidak ada derivasi dari akun admin/input; banner hanya sesi ber-`devices.read`; `alert_notification` menyimpan tujuan saat enqueue. |
| Field asing | Decode ketat (tidak dikenal → tolak) seperti `decodeJSON` LS saat ini. |

## 9. Rencana implementasi, uji, risiko, pertanyaan terbuka

### 9.1 Tahapan & commit (cabang `release/0.3.0-stacked-licenses`)
- **Fase A** — format+agregasi+DB (~2–3 hari): `license.Set`/`VerifySet`/`Aggregate`/`PackageCounted` + unit
  test (termasuk golden JSON kanonik dan idempotensi hash), migrasi central `0015` + `MemStore`, migrasi MDM
  `0067` + permintaan data. Commit: `feat(license): format v3 set bertanda tangan dan agregasi paket`;
  `feat(db): tabel set/paket lisensi`.
- **Fase B** — LS API+UI (~3–4 hari): `SignLicenseV3`, `IssueLicenseSet` (transaksi+sequence), renew
  gabungan (masa/seat/edisi), void per paket, rekey set, endpoint daftar paket/set, check-in `supports_v3` +
  `installed_sequence` + `mdm_ahead`, wizard & tabel UI. Commit per endpoint:
  `feat(licenseserver): terbitkan set v3 dan paket bertumpuk`, `feat(licenseserver-ui): wizard paket`.
- **Fase C** — MDM terapan+kartu+reminder (~3 hari): `ApplySignedLicense`/check-in v3 (idempoten),
  `ResolveEffectiveLicense` dari agregat + gate baca-saja seat, `GET /v1/license` paket, `LicenseCard.tsx`
  daftar paket + banner, reminder + dedup + alert. Commit: `feat(mdm): terapkan set v3 dan kartu paket`;
  `feat(mdm): reminder kedaluwarsa paket`.
- **Fase D** — migrasi+kompatibilitas+uji (~2 hari): backfill data, uji kompatibilitas dua arah, e2e.
  Commit: `test(license): kompatibilitas MDM lama/baru dan e2e paket`.
- **Fase E** — dokumen+build 0.3.0 (~1 hari): panduan rilis `docs/release/0.3.0`, ADR status Diterapkan.
  Total estimasi: **~11–13 hari kerja** (1 pengembang). Keputusan §9.4 tidak memblokir Fase A (satu fungsi),
  tetapi harus diputuskan sebelum Fase C (UI/reminder).

### 9.2 Rencana uji
- Unit (`go test ./server/internal/license`): kanonik v3, tolak field asing, 2 base, trial bercampur,
  `edition` seats≠1, `edition` tidak dihitung seat, sequence sama/lebih kecil, set sama identik = idempoten,
  sequence sama hash beda = `set_conflict`, downgrade v3→v2, `issued_at` masa depan, agregasi (seat total,
  edisi dari base/edition, trial tidak menaikkan edisi, `seats` mewarisi, renew mengubah seat/edisi tanpa
  menambah seat, maintenance max, paket habis/void mengurangi seat → read-only), dan kedua opsi §9.4.
- PG-backed (`*_pg_test.go` mengikuti pola `audit_029_pg_test.go`): migrasi idempoten, `UNIQUE(installation_id,
  sequence)` pada dua transaksi paralel, renew memperbarui baris di tempat dan set lama menyimpan nilai lama,
  void → set baru, void base terakhir → set kosong, rekey semua paket, trial sekali (termasuk setelah renew),
  `trial_used_at` backfill, `mdm_ahead` menaikkan alokasi sequence.
- End-to-end dua proses (pola `E:\gotmp-k2\cdx-audit\e2e-audit.cjs` / `server/dev/e2e-license-server.cjs`):
  LS + MDM berjalan, check-in v3, tambah paket seat, renew seat+edisi+masa sekaligus, void → MDM read-only
  bila perangkat > seat, paket habis → reminder & banner; set sama dikirim ulang → tidak ada pasang/audit
  ganda. Tambah kasus kompatibilitas: MDM lama (0.2.9) ↔ LS baru (v2, tolak paket ke-2); MDM baru ↔ LS lama
  (hanya v2 → set sintetis sequence 0, jalan).

### 9.3 Risiko
- Dua sumber kebenaran sementara (`license_issued` v2 vs set v3) — mitigasi: satu instalasi hanya satu rezim
  (`supports_v3`), `license_issued` dibekukan untuk v3.
- MDM baru ke LS lama: LS lama hanya mengirim v2 → MDM memetakan ke set 1 paket (fitur jalan, paket belum ada).
- MDM lama yang menerima berkas v3 (salah kirim manual): ditolak verifikasi → `invalid`/baca-saja, bukan
  kembali ke lisensi lama.
- Renew gabungan memperbesar permukaan perubahan: jaminan "edisi tidak menambah seat" harus diuji di unit,
  PG, dan UI.
- Perubahan grace §9.4 mengubah perilaku paket saat habis; bila tidak diputuskan sebelum rilis, MDM dan LS
  bisa berbeda hitungan — karena itu hanya satu fungsi `PackageCounted` dan keputusan wajib sebelum Fase C.

### 9.4 Konflik belum diputuskan: "paket habis langsung mengurangi seat" vs grace 14 hari
Status keputusan pemilik Q24: "paket habis/di-void langsung mengurangi seat; kelebihan perangkat →
hanya-baca". Perilaku kode hari ini (v2): `Evaluate` (`license.go:259-276`) memberi **grace 14 hari**
(`GracePeriod` `license.go:34`) setelah `expires_at`; `checkSeat` (`enroll.go:470-492`) menghitung seat
pada status valid **dan** grace; `writeBlockedReason` (`handler.go:532-545`) hanya memblokir tulis saat
`expired` (setelah grace), sehingga selama grace paket masih memberi seat, edisi, dan hak tulis penuh.
Keputusan Q24 dan perilaku v2 ini bertentangan dan **belum diputuskan pemilik**; dokumen ini tidak memilih.

Pilihan (dengan `PackageCounted(pkg, now)` sebagai satu-satunya titik ubah):

- **Opsi A — tanpa grace untuk hitung paket (literal Q24).** Paket berjangka berhenti dihitung tepat saat
  `now > expires_at`; state `expired` saat itu juga (kecuali ada paket lain yang masih dihitung); void tetap
  langsung. *Konsekuensi:* (1) perilaku berubah untuk instalasi 0.2.9 yang naik ke 0.3.0 — lisensi v2 lama
  yang otomatis menjadi paket `base` pertama tiba-tiba berhenti di hari `expires_at`, padahal sebelumnya ada
  14 hari grace; (2) MDM offline/clock drift atau operator cuti → baca-saja mendadak tanpa jendela perbaikan;
  (3) `base` yang habis pada `expires_at` langsung menghilangkan seat-nya dan sumber edisinya — paket `seats`
  yang tersisa turun ke `essential` dan hampir pasti `devices_used > seats_total` → baca-saja penuh;
  (4) `grace` tidak lagi punya arti di v3 (dihapus atau hanya label/pesan); (5) selaras harfiah dengan Q24 dan
  paling sederhana untuk dijelaskan ("apa yang tertulis di paket, itu yang berlaku").
- **Opsi B — grace 14 hari tetap dihitung (perilaku v2 sekarang).** Paket berjangka dihitung sampai
  `expires_at + 14 hari`; selama itu state `grace`, seat/edisi/tulis tetap seperti `valid`; lewat 14 hari baru
  berhenti dihitung. Void tetap langsung (tanpa grace). *Konsekuensi:* (1) "langsung" pada Q24 hanya berlaku
  untuk void; paket habis mengurangi seat 14 hari kemudian; (2) perilaku 0.2.9 → 0.3.0 untuk kode yang sama
  tidak berubah (lisensi v2 yang menjadi paket pertama tetap memberi grace 14 hari, `Evaluate` dan `checkSeat`
  tidak berubah); (3) memberi jendela renew; (4) hitungan MDM dan LS harus sama-sama memakai `EffectiveTime`
  (jam monoton) agar "berakhir" tidak bergeser oleh jam mundur; (5) reminder "habis" pada hari `expires_at`
  berbunyi "masa tenggang N hari", bukan "baca-saja".
- **Opsi C — hibrida: grace untuk tulis saja / untuk `base` saja.** Mis. paket berhenti dihitung di
  `expires_at` (seat turun, Opsi A) tetapi tulis tetap boleh 14 hari atau hanya `base` yang dapat grace.
  *Konsekuensi:* dua definisi (dihitung vs boleh-tulis) harus dijaga konsisten di `Aggregate`, `checkSeat`,
  `writeBlockedReason`, dan LS; lebih banyak aturan dan lebih mudah salah; tidak disarankan.

*Rekomendasi (bukan keputusan):* **Opsi B** — paket berjangka dihitung sampai `expires_at + 14 hari` (grace),
void langsung. Alasan: menjaga perilaku 0.2.9 → 0.3.0 untuk lisensi yang otomatis menjadi paket pertama,
memakai ulang `GracePeriod`/`Evaluate`/`checkSeat` yang sudah ada tanpa perubahan semantik, dan memberi
jendela renew; Q24 tetap terpenuhi untuk void dan untuk habis setelah grace. Bila pemilik tetap memilih
literal "langsung", **Opsi A** layak dipilih dengan catatan perubahan perilaku untuk lisensi v2 lama
(mis. hanya untuk paket baru v3 dan lisensi v2 lama tetap bergrace sampai siklus pertamanya — itu justru
menambah percabangan; lebih bersih A untuk semua paket dengan catatan rilis yang jelas).

Yang juga harus dijawab bersamaan (karena sama-sama menyangkut "kemampuan entitlement paket dasar" dan
konsistensi bila set yang sama diterima ulang):
1. Bila `base` tidak lagi dihitung (habis/void) tetapi paket `edition` atau `seats` masih dihitung: apakah
   edisi efektif tetap dari paket `edition` yang tersisa (rekomendasi: ya, `edition` adalah kandidat
   sejajar `base`), dan apakah paket `seats` tanpa `base` tetap memberi seat dengan edisi `essential`
   (rekomendasi: ya, "mewarisi edisi dasar" = mewarisi edisi efektif saat itu, jadi `essential`; alternatif:
   paket `seats` yatim tidak dihitung sama sekali — lebih ketat tetapi mengejutkan saat paket dasar
   di-renew belakangan)?
2. Set yang sama diterima ulang setelah waktu berlalu (mis. MDM offline lalu menerima set yang sama saat
   sudah lewat grace): karena `Aggregate` murni atas (set, `EffectiveTime`), hasilnya otomatis mengikuti
   waktu efektif terbaru — sama di MDM dan LS — dan **tidak** ada snapshot seat yang dibekukan. Kedua opsi
   di atas kompatibel dengan idempotensi ini; tidak ada yang perlu diputuskan khusus selain memastikan LS
   menampilkan agregat dengan `EffectiveTime` yang sama (LS memakai `now`, MDM `EffectiveTime`).

### 9.5 Pertanyaan lain
Tidak ada pertanyaan terbuka tersisa dari #1–#7 (semuanya sudah dijawab dan dimasukkan di §2, §5, §6, §7).
