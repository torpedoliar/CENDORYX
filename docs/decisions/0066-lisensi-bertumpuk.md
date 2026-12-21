# ADR 0066: Lisensi bertumpuk (paket seat) — format v3, 0.3.0

- Status: Diterapkan di cabang `release/0.3.0-stacked-licenses` (fase A-E selesai; revisi desain 4 — 2026-12-21). Paket 0.3.0 dibangun dan diverifikasi checksum/manifest; uji E2E dua proses dan tes PostgreSQL lulus. **Belum diuji:** pemasangan/update lewat installer di mesin atau VM nyata, kedaluwarsa nyata pada biner (tanpa injeksi jam), varian Linux offline dan Docker. Lihat `docs/release/0.3.0/40-Update/Temuan-Update-0.3.0.md`.
- Sumber keputusan pemilik: `memory/license-multipackage.md` (Q22–Q28, 2026-12-18) dan jawaban lanjutan
  2026-12-21: #1, #2, #4, #5, #6, #7 setuju rekomendasi; #3 memilih **B** (perpanjangan boleh sekaligus
  mengubah masa berlaku, seat, dan edisi); **kedaluwarsa paket v3 mengurangi kapasitas seat secara langsung
  tanpa grace, diimbangi peringatan**; void langsung berlaku saat set diterima MDM; **konversi langsung ke
  aturan v3 walau sisa tenggang v2 hangus**; **penurunan seat atau edisi saat perpanjangan boleh dengan
  konfirmasi operator**; pratinjau dampak + konfirmasi operator wajib; pengingat 60/30/14/7/1 hari dan
  saat kedaluwarsa tetap ada hanya ke penerima berwenang.
- Masa tenggang 14 hari yang ada hanya berlaku untuk artefak lisensi format **v2 (legacy)**; aturan paket
  v3 tidak memakai grace sama sekali (§2 no. 15, §3.5, §3.6, §3.7). Konversi ke v3 tidak menunggu grace
  habis: lisensi v2 yang sudah lewat `expires_at` tetapi masih dalam tenggang **langsung kedaluwarsa**
  setelah dikonversi dan tidak boleh ditampilkan seolah aktif (§3.7, §7).
- Tidak ada keputusan bisnis yang masih terbuka; asumsi desain yang perlu dikonfirmasi bila salah: §9.4.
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
- Perilaku v2 sekarang: `Evaluate` mengembalikan `StateValid` selama `!now.After(expires_at)`
  (`license.go:269`), `StateGrace` selama `now < expires_at + 14 hari` (`license.go:272`), `StateExpired`
  setelahnya. Selama grace: tulis dashboard tetap boleh (`writeBlockedReason` `httpapi/handler.go:532-545`
  hanya memblokir revoked/invalid/expired), enroll menghitung seat pada status valid **dan** grace
  (`checkSeat` `store/enroll.go:469-492`), dan `EffectiveEdition` (`store/license.go:147`) mengembalikan
  edisi penuh. Kelebihan perangkat pada v2 hanya peringatan di kartu (`LicenseCard.tsx:288`), tidak
  memblokir tulis.
- Lisensi Server (LS) menerbitkan satu baris `license_issued` per panggilan:
  `POST /v1/installations/{id}/licenses` `server/internal/licenseserver/server.go:748`,
  tanda tangan `Authority.SignLicenseV2` `authority.go:699`, simpan `PGStore.IssueLicense`
  `store.go:994` dan `MemStore.IssueLicense` `memstore.go:684`; trial dicek di `trialVerdict`
  `types.go:1700`; status turunan `computeAuthoritativeLicenseState` `types.go:1196`;
  void = `POST /v1/licenses/{id}/revoke` `server.go:994`; rekey `RekeyInstallation` `store.go:901`/`memstore.go:632`.
- Check-in: `handleInstallationCheckIn` `server.go:1923` mengirim `latest_license.signed_file` (atau
  revoked). MDM mengirim `CheckInPayload` `types.go:913` termasuk `server_version`, `installed_issued_at`.
  Request check-in didekode dengan `decodeJSON` yang `DisallowUnknownFields` (`server.go:2453-2459`):
  field JSON baru di body akan ditolak 400 oleh LS lama. Respons didekode MDM dengan `json.Unmarshal`
  biasa (`client.go:118`), tetapi `CheckInResponse.signingBytes` (`types.go:1037-1044`) menandatangani
  struct Go lengkap, sehingga field baru di respons harus `omitempty` agar byte tanda tangan respons LS
  lama tetap identik. Negosiasi kapabilitas memakai **header bertanda tangan**, bukan field body (§3.6).
- Penerapan di MDM: `Lifecycle.check` `lifecycle.go:560`, `ApplySignedLicense` `lifecycle.go:239`,
  penolakan penggantian `CheckReplacementFloor` `lifecycle.go:502`, high-water mark jam
  `lifecycle.go:188` + `store.AdvanceLicenseHighWaterMark` `store/license.go:263`; resolusi efektif
  `store.ResolveEffectiveLicense` `store/license.go:325`; gate tulis baca-saja di
  `httpapi/handler.go:514-545`; `GET /v1/license` `httpapi/license.go:217`, DTO `licenseStateDTO`
  `license.go:312`, `editionGate` `license.go:354`; seat dicek saat enroll `store/enroll.go:447`
  (`checkSeat`) dengan advisory lock `cendoryx.seat:instance`; rute retire perangkat
  `DELETE /v1/devices/{id}` `httpapi/device_retire.go:21`; klien check-in
  `CheckInWithTrustCaps` `licenseserver/client.go:392-437` saat ini menolak lisensi selain
  `FormatVersion == 2` (`client.go:432`); `Activate` juga menuntut v2 (`client.go:138-141`).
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
   total seat; hanya boleh terbit/diperpanjang dengan edisi lebih tinggi dari edisi `base` pada set itu.
4. **Total seat = Σ seats paket yang dihitung ber-`kind` `base`, `seats`, `trial`** (paket `edition`
   dikecualikan sebagai penanda). **Kedaluwarsa paket v3 mengurangi kapasitas langsung, tanpa grace**:
   paket berjangka dihitung iff `t <= expires_at` (batas inklusif); pada saat pertama `t > expires_at`
   paket tidak lagi dihitung — seat, edisi, maintenance, dan hak tulisnya berkurang saat itu juga,
   diimbangi peringatan 60/30/14/7/1 hari dan saat kedaluwarsa (§7). **Void langsung berlaku saat MDM
   menerima set baru tanpa paket itu** (tanpa grace, tidak berlaku mundur ke `issued_at`). Perangkat
   berlebih tidak dihapus → mode baca-saja (gate tulis `handler.go:532` untuk v3 diperluas dengan cek
   `devices_used > seats_total`, enroll ditolak `ErrSeatLimitReached`); bila kapasitas kembali cukup,
   tulis terbuka otomatis (§3.5). Semua perbandingan memakai `t = EffectiveTime` (jam monoton).
5. **Maintenance perpetual** = terpanjang `maintenance_until` di antara paket perpetual yang dihitung;
   paket berjangka = `expires_at`-nya; ringkasan `expires_at` = yang terdekat.
6. **Void per paket** di LS = set baru `sequence+1` tanpa paket itu; paket ditandai `ended_at`/
   `ended_reason='void'` di DB untuk riwayat. **Void paket `base` terakhir diizinkan** (Q #1): set kosong →
   tanpa entitlement → baca-saja; revoke instalasi tetap ada untuk kasus penuh. MDM offline tetap memakai
   set lama sampai check-in berikutnya (batas yang diterima Q28).
7. **Perpanjangan (renew) mengubah paket di tempat** (Q #3 opsi B): `package_id` tetap sama, set
   `sequence+1`, `issued_at` paket menjadi waktu set baru. Dalam satu aksi boleh sekaligus mengubah
   **masa berlaku** (tambah bulan / maintenance), **seat** (`base`/`seats`), dan **edisi** (`base`/
   `edition`). **Menaikkan edisi tidak pernah menambah seat** — seat hanya berubah bila field seat diisi
   eksplisit. **Penurunan seat atau edisi lewat renew diperbolehkan** dengan konfirmasi operator eksplisit
   (`acknowledge_downgrade`), pratinjau dampak, dan peringatan bila berakibat baca-saja; tanpa konfirmasi
   server menolak 409 (Q #3 B, keputusan revisi 4). Aturan aman lengkap ada di §5.1; nilai lama tetap
   terbaca di set-set sebelumnya (Q #5) dan audit `license.renew` mencatat sebelum/sesudah.
8. **Trial sekali per instalasi** (penanda permanen `license_installation.trial_used_at`), hanya bila
   instalasi belum pernah punya paket/trial lain, dan **otomatis hilang** dari set saat paket berbayar
   pertama terbit. Renew paket trial mengubahnya menjadi paket `base` berbayar (perilaku wizard sekarang:
   "Trial yang diperpanjang/diubah menjadi lisensi reguler"), `package_id` tetap, `trial_used_at` tidak
   dihapus. Trial adalah paket berjangka biasa untuk batas waktu: habis → langsung tidak dihitung (tanpa
   grace), dan tidak pernah menaikkan edisi.
9. **Rekey** menerbitkan set baru untuk semua paket aktif.
10. **Kompatibilitas**: MDM < 0.3.0 (melaporkan kapabilitas lewat header bertanda tangan saat check-in,
    §3.6) hanya boleh punya ≤1 paket. LS menolak paket ke-2 untuk instalasi itu dengan 409
    `legacy_mdm_single_package` dan menerbitkan **v2** (paket tunggal) untuk MDM lama. MDM ≥ 0.3.0
    mendapat **v3** hanya setelah negosiasi kapabilitas yang aman terhadap LS lama (`DisallowUnknownFields`,
    tanda tangan respons). Lisensi v2 yang ada menjadi paket `base` pertama dengan `sequence 0`; set v3
    pertama untuk instalasi itu `sequence 1` (Q #4).
11. **Batas jam monoton** sudah ada (`EffectiveTime` `license.go:82`, high-water `lifecycle.go:188`);
    v3 memakai `max(issued_at set, high_water)` yang sama, ditambah penolakan set dengan `issued_at`
    jauh di depan jam (`> EffectiveTime + 5 menit`, toleransi skew).
12. **14 hari tanpa check-in (online)**: hanya peringatan di UI, tanpa memotong fitur (Q28). Ambang
    dihitung dari `last_check_in` sukses terakhir; bila MDM belum pernah check-in (hasil impor offline),
    tampil sebagai **info**, bukan peringatan merah (Q #7).
13. **Reminder hanya ke penerima yang dikonfigurasi dan berwenang** (Q #6): kanal Email/Telegram yang
    diatur lewat jalur berizin (tenant owner / instance admin / env operator) dan transportnya siap; tidak
    diturunkan otomatis dari akun admin. Banner hanya untuk sesi dashboard ber-`devices.read`. Detail §7.
14. **Semua set disimpan di LS selamanya** (Q #5): set adalah riwayat lengkap paket (termasuk nilai lama
    sebelum renew dan paket sebelum void), tanpa tabel riwayat terpisah.
15. **Masa tenggang 14 hari hanya milik v2 (legacy) dan habis saat konversi ke v3.** Selama artefak
    terpasang adalah berkas v2 (`format_version < 3`, termasuk set sintetis `sequence 0` dari
    backfill/migrasi) dan MDM belum melapor kapabilitas v3, perilaku v2 dipertahankan apa adanya:
    `StateValid` s.d. `expires_at`, `StateGrace` 14 hari (`GracePeriod` `license.go:34`), seat/edisi/tulis
    berlaku selama grace, kelebihan perangkat hanya peringatan. **Konversi berlaku langsung**: pada
    check-in pertama MDM ≥ 0.3.0 (atau aksi operator pada instalasi ber-`supports_v3`) LS menerbitkan set
    v3 pertama `sequence 1` tanpa menunggu grace berakhir. Begitu set v3 terpasang, aturan v3 berlaku penuh
    **tanpa grace** untuk kapasitas, edisi, maintenance, maupun hak tulis; state `grace` tidak ada di v3.
    Paket `base` yang `expires_at`-nya sudah lewat (walau v2 masih dalam tenggang) tidak dihitung → state
    `expired` → baca-saja. Sistem **tidak boleh diam-diam menampilkan hak aktif**: LS mencatat
    `grace_forfeited_until`, MDM menampilkan notice konversi + alert sekali (§3.7). Status LS untuk
    instalasi yang artefaknya masih v2 memakai `computeAuthoritativeLicenseState` lama (tetap dengan grace);
    status LS untuk set v3 memakai `Aggregate` tanpa grace.
16. **Pratinjau dampak + konfirmasi operator.** Setiap aksi operator yang mengubah hak — renew (termasuk
    naik/turun seat/edisi), paket baru/tambah seat/naik edisi/trial, void, dan konversi manual ke v3 —
    dihitung dulu oleh fungsi perencanaan server yang sama dengan eksekusinya dan ditampilkan sebagai
    pratinjau sebelum/sesudah: format (v2/v3) & status sebelum dan sesudah, seat total, edisi efektif,
    tanggal berakhir/maintenance, `devices_used`, kelebihan kuota, tenggang v2 yang hangus, fitur yang
    hilang. Operator wajib mengonfirmasi eksplisit: `acknowledge_downgrade` untuk penurunan seat/edisi,
    `confirm_conversion` untuk konversi yang menghanguskan grace; 409 bila tidak. Konversi otomatis lewat
    check-in tidak meminta konfirmasi operator (tidak ada operator di jalur itu), tetapi selalu diumumkan
    lewat audit, banner LS/MDM, dan alert ke penerima berwenang (§3.7, §5.2, §6).

Ditolak:
- Menunda konversi v3 selama grace v2 masih tersisa (rekomendasi revisi 3): pemilik memilih konversi langsung; sisa tenggang hangus dan diumumkan tegas.
- Memblokir penurunan seat/edisi lewat renew (rekomendasi revisi 3): pemilik memilih boleh dengan konfirmasi operator eksplisit.
- Menampilkan status `grace`/`aktif` untuk set v3 atau menyembunyikan akibat konversi: dilarang (§3.7).
- Berkas v2 terpisah per paket: total tidak atomik, bisa di-mix-and-match, tidak ada urutan → replay paket void.
- Edisi efektif = tertinggi dari semua paket aktif (Q23 awal): paket `seats` murah atau trial bisa menginflasi edisi (Q27).
- Paket `edition` menambah seat sendiri (Q #2 memilih penanda seat 1), mengubah edisi turun, atau menambah seat saat edisi dinaikkan: dicegah validasi & UI.
- Renew hanya perpanjang tanggal (rekomendasi awal): pemilik memilih B agar setara wizard "Perpanjang" sekarang.
- Grace 14 hari untuk kapasitas/edisi/tulis paket v3: pemilik memilih pengurangan langsung saat kedaluwarsa, diimbangi peringatan 60/30/14/7/1; grace tetap ada hanya pada v2 legacy.
- Grace untuk void atau keberlakuan mundur ke `issued_at`: void berlaku saat set baru diterima MDM.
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
- `kind`: `base` (maks 1), `edition` (maks 1; `seats == 1` **wajib** sebagai penanda; bila `base` ada di
  set, edisinya harus peringkat lebih tinggi dari edisi `base`), `seats` (banyak), `trial` (maks 1, dan
  hanya boleh ada bila `packages` tepat berisi trial itu).
- `kind: seats` dan `kind: edition` hanya sah bila `base` ada di set yang sama (paket tambahan mewarisi
  dasar; tanpa `base` tidak boleh terbit — tetapi `base` yang kemudian void/kedaluwarsa tidak membatalkan
  set yang sudah sah, lihat §3.5 untuk agregasi "yatim").
- `seats` 1..1.000.000 (untuk `kind: edition` harus 1); `edition` ∈ essential|professional|enterprise;
  `term` ∈ monthly|annual|perpetual.
- Berjangka (`monthly`/`annual`): `expires_at != null` dan `expires_at > issued_at`.
  Perpetual: `expires_at == null` dan `maintenance_until != null` (dan `maintenance_until > issued_at`).
- `kind: trial` wajib `term: monthly`, `seats` 1..1.000.000, dan `expires_at = issued_at + 1 bulan
  kalender` (`AddDate(0,1,0)`); `edition` disimpan "essential" (informasi; tidak pernah dipakai agregasi).
- Tidak ada field lain di dalam `package` (strict decode). Tidak ada `grace_until` atau batas tenggang di
  format v3: batas waktu satu-satunya adalah `expires_at`.

### 3.2 Kanonikalisasi dan tanda tangan
Sama seperti v2: tanda tangan Ed25519 atas `json.Marshal(set)` (struct Go dengan urutan field tetap,
`time.Time` UTC RFC3339Nano; field bermakna-null memakai pointer `*time.Time` **tanpa** `omitempty` agar
`null` ikut tertandatangani). `signature` = base64. `key_id` ada di dalam `set`; keyring memilih kunci
berdasarkan `key_id` (rotasi kunci sama dengan v2, `authority.go`). `sequence`, `set_id`,
`instance_key_fingerprint`, dan seluruh `packages` tercakup tanda tangan; mengubah satu field = set baru.

### 3.3 Penerbitan oleh LS
- `SignLicenseV3(inst, packages, sequence, now)` membangun `set`, menandatangani dengan kunci aktif
  (kode bersama dengan `SignLicenseV2` `authority.go:699`; ekstrak helper penandatangan).
- Untuk MDM lama (`supports_v3 == false`, §3.6), `IssueLicense` hanya menerima satu paket `kind=base`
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
3. melanggar aturan nilai §3.1 (mis. 2 `base`, trial bercampur paket lain, `edition` dengan `seats != 1`,
   `edition` tidak lebih tinggi dari `base`, `expires_at <= issued_at`);
4. `issued_at` > `EffectiveTime + 5 menit` (set dari masa depan / jam dimundurkan; jam MDM wajib sinkron);
5. ada set v3 terpasang dan set masuk `format_version < 3` (downgrade v3→v2 ditolak).

Aturan urutan (set sah, tetapi diterima/diabaikan):
6. `sequence > S` → diterima dan dipasang sebagai set baru; high-water mark maju, `installed_sequence`
   dan hash set diperbarui, audit "license.installed" satu kali. Proyeksi paket diganti atomik; `package_id`
   yang hilang dibanding set sebelumnya dicatat sebagai kejadian `removed` untuk banner/reminder void (§7).
7. `sequence == S` dan hash kanonik **identik** (`C` sama) → **idempoten**: set yang sama diterima ulang
   (check-in berulang, impor ulang berkas, task central dengan berkas sama) adalah no-op sukses; hanya
   bookkeeping check-in yang diperbarui, tanpa pasang ulang/audit ganda. Signature tetap diverifikasi.
   **Tanpa grace, idempotensi tidak membekukan waktu**: `Aggregate(set, t)` murni atas (set, `EffectiveTime`)
   sehingga bila set yang sama dievaluasi ulang setelah `expires_at`, agregatnya otomatis mencerminkan
   paket yang sudah tidak dihitung (seat turun, edisi turun) tanpa perlu set baru. Menerima ulang set tidak
   pernah memundurkan `t` atau memperpanjang paket.
8. `sequence == S` dan hash kanonik **berbeda** → tolak sebagai `set_conflict` (kemungkinan
   equivocation/tamper); jangan pasang; catat log/alert; laporkan di check-in.
9. `sequence < S` → tolak pasang sebagai `stale_set` (replay set lama/paket void); set terpasang tetap.
   Ini bukan kegagalan check-in: hasil check-in tetap `ok`, MDM mengirim `installed_sequence = S` sehingga
   LS tahu ia tertinggal (`mdm_ahead`, §5) dan set berikutnya dialokasikan `> S`.
10. v2 masuk saat v2 terpasang: aturan `CheckReplacementFloor` lama (`issued_at` sama = idempoten seperti
    hari ini; lebih baru = ganti; lebih lama = tolak). v2 masuk saat v3 terpasang ditolak oleh poin 5.

MDM lama tidak pernah menerima v3 (LS tidak mengirimkannya). MDM versi baru yang menerima v2 (LS masih
lama, atau instalasi belum menerima set v3 pertama) memetakannya ke set sintetis satu paket `base` dengan
`sequence 0`, `package_id = uuid v5(<instance_id>:<issued_at RFC3339Nano>)` deterministik (rumus sama
dengan backfill LS §4.3); set sintetis ini dievaluasi dengan **aturan v2 legacy** (§3.6, termasuk grace 14
hari) selama artefak terpasang masih v2. v2 berikutnya mengganti set sintetis itu menurut aturan v2;
begitu v3 pertama (`sequence >= 1`) terpasang, v2 tidak bisa menimpanya lagi dan aturan v3 tanpa grace
berlaku. **Transisi v2 → v3 adalah titik konversi paksa** (§3.7): bila berkas v2 yang digantikan sudah
lewat `expires_at` (meski masih dalam grace v2), paket `base` hasil konversi mempertahankan
`expires_at`-nya → tidak dihitung di v3 → state `expired` → baca-saja, dengan notice/konversi.

### 3.5 Algoritma agregasi (fungsi murni bersama, dipakai MDM & LS)

**v3 — `license.Aggregate(set, t)`**, deterministik atas (set, `t = EffectiveTime`):

1. **Paket dihitung** (`PackageCounted(pkg, t)`):
   - `perpetual` → selalu dihitung (maintenance tidak memengaruhi seat).
   - `monthly`/`annual`/`trial` → dihitung iff `!t.After(pkg.expires_at)`, yaitu **`t <= expires_at`**
     (UTC, presisi penuh). Pada `t == expires_at` paket masih dihitung (sama dengan batas `StateValid` v2:
     `!now.After(ExpiresAt)` di `license.go:269`); pada saat pertama `t > expires_at` paket berhenti
     dihitung. **Tidak ada grace** untuk kapasitas, edisi, maintenance, atau tulis. Paket yang sudah void
     tidak ada di set sehingga tidak pernah dihitung.
2. **`seats_total`** = Σ `seats` paket dihitung ber-`kind` `base`, `seats`, `trial`. Paket `edition`
   (penanda seat 1) **tidak** dijumlahkan (Q #2). `0` bila set kosong atau tidak ada paket dihitung.
3. **Edisi efektif**: kandidat = paket dihitung ber-`kind` `base` atau `edition`; ambil peringkat edisi
   tertinggi (essential < professional < enterprise); tidak ada kandidat → `essential`. `trial` tidak
   pernah menjadi kandidat (tidak menaikkan edisi); `seats` mewarisi hasil ini. Hak fitur memakai edisi
   efektif ini (`HasFeature` `license.go:280`, `editionGate` `httpapi/license.go:354`, `EffectiveEdition()`
   `store/license.go:147`).
   - **Paket dasar kedaluwarsa/void**: kandidat tinggal `edition` yang masih dihitung (bila ada); tanpa itu
     edisi efektif turun ke `essential` walaupun paket `seats` masih tersisa. `seats` tidak pernah
     mengangkat edisinya sendiri. Bila `base` diperpanjang lagi, seat dan edisinya kembali pada set yang
     sama (renew mengubah paket di tempat).
   - Paket `edition` yang masih dihitung tetap menjadi kandidat walau `base` sudah tidak dihitung; ia
     tidak memberi seat (penanda seat 1 tidak dihitung).
   - Paket `seats` yatim (tanpa `base` dihitung) tetap memberi seat dengan edisi mengikuti kandidat yang
     tersisa (`edition` atau `essential`).
4. **State** (v3): `revoked` bila `license.connection.Revoked` (revoke instalasi penuh); selain itu
   `expired` bila `seats_total == 0` (termasuk set kosong hasil void terakhir, semua paket berjangka sudah
   habis, atau hanya penanda `edition` yang tersisa); selain itu `valid`. **Tidak ada state `grace` di
   v3.** Status per paket untuk UI: `active` bila dihitung, `expired` bila tidak; paket yang di-void tidak
   ada di set.
5. **Maintenance**: `maintenance_until` = max `maintenance_until` paket perpetual dihitung
   (`base`/`seats`/`edition`). `expires_at` ringkasan = min `expires_at` paket berjangka dihitung (tanggal
   paket terdekat berakhir; `null` bila tak ada).
6. **Mode baca-saja v3**: tulis ditolak (`writeBlockedReason` `handler.go:532`) bila
   `state ∈ {expired, revoked, invalid}` **atau** `devices_used > seats_total` (strict lebih besar;
   `devices_used == seats_total` bukan kelebihan → tulis dashboard tetap boleh, enroll baru ditolak
   `ErrSeatLimitReached`). `devices_used` = `CountInstallationDevices` (`store/license.go:629`, perangkat
   aktif non-retired seluruh instalasi) dihitung pada `t` yang sama. **Pengecualian wajib selama baca-saja
   karena kapasitas** (state `valid` tetapi `devices_used > seats_total`): `DELETE /v1/devices/{id}`
   (retire perangkat, `httpapi/device_retire.go:21`) harus tetap diizinkan agar admin dapat mengurangi
   perangkat sampai kembali ≤ seat; jalur lisensi/auth (`/v1/auth/*`, `/v1/instance/license*`,
   `/v1/instance/license/check-now`) tetap terbuka seperti sekarang. Baca-saja karena `expired`/`revoked`/
   `invalid` tetap memblokir semua mutasi seperti hari ini (termasuk retire).
7. **Pemulihan otomatis**: bila `state` kembali `valid` (paket diperpanjang/ditambah lewat set baru) atau
   `devices_used <= seats_total` (perangkat di-retire), tulis terbuka tanpa langkah tambahan; tidak ada
   perangkat yang dihapus/diubah oleh perubahan lisensi.
8. **DTO kompatibel**: `LicenseRecord`/`licenseStateDTO` (`httpapi/license.go:312`) tetap mengisi `seats`,
   `edition`, `term`, `expires_at`, `maintenance_until` dari hasil agregasi, ditambah daftar paket (§5).
   `ResolveEffectiveLicense` untuk v3 membentuk `Payload` sintetis dari agregat (Edition, Seats = total,
   ExpiresAt = min berjangka, MaintenanceUntil = max perpetual, IssuedAt = set issued_at; Term = `perpetual`
   bila hanya paket perpetual dihitung, selain itu `monthly`/`annual` sesuai `expires_at` terdekat) agar
   `checkSeat`, `editionGate`, `filterReleasesWithEffectiveLicense` (`httpapi/updates.go:135`) dan telemetry
   memakai jalur yang sama. Status v3 dipetakan `valid`/`expired`/`revoked`/`invalid`; `grace` tidak pernah
   dihasilkan untuk v3.

**v2 legacy — tidak berubah.** Berkas v2 (dan set sintetis `sequence 0`) dievaluasi dengan `Evaluate`
(`license.go:259`) apa adanya: `StateValid` → `grace` 14 hari → `expired`, seat/edisi/tulis berlaku selama
grace (`checkSeat` `enroll.go:469`), kelebihan perangkat hanya peringatan, tidak ada gate
`devices_used > seats_total`. `GracePeriod` tidak dihapus dari paket `license` selama v2 masih diterima.

### 3.6 Kompatibilitas v2/v3 dan negosiasi kapabilitas

Matriks perilaku:

| Klien \ Server | LS lama (0.2.x) | LS baru (0.3.0) |
|---|---|---|
| MDM lama (0.2.8/0.2.9) | v2 seperti sekarang | tanpa header kapabilitas → `supports_v3=false`; v2 satu paket seperti sekarang; ≥2 paket ditolak 409 `legacy_mdm_single_package` |
| MDM baru (0.3.0) | header kapabilitas diabaikan; respons v2 tanpa `license_sequence` → set sintetis `sequence 0`, aturan v2 legacy (grace 14 hari) | header kapabilitas sah → set v3 bertanda tangan + `license_sequence`; aturan v3 tanpa grace |

Negosiasi aman (tanpa memecahkan LS lama maupun MDM lama):
1. **Kapabilitas lewat header bertanda tangan**, mirip `X-Cendoryx-Trust-Caps` (`types.go:45-46,1502-1700`):
   `X-Cendoryx-License-Caps` (base64url JSON kanonik) + `X-Cendoryx-License-Caps-Sig` (Ed25519 oleh kunci
   instalasi atas byte JSON mentah). Isi: `instance_id`, `nonce` (sama dengan `CheckInPayload.Nonce`),
   `timestamp` (sama dengan `CheckInPayload.Timestamp`), `license_formats: [3]`, `installed_sequence` (S,
   bil. bulat ≥0), `installed_sha256` (C, 64-hex; opsional untuk v2). LS memverifikasi tanda tangan dengan
   public key instalasi dan binding instance/nonce/timestamp persis seperti `VerifyTrustCapsHeaders`;
   header tidak ada → klien legacy; header ada tetapi tidak sah → 401 `invalid_signature` (fail closed).
   Body `CheckInPayload` **tidak berubah**, sehingga tidak pernah memicu `DisallowUnknownFields` di LS lama.
2. **Respons**: `CheckInResponse` menambah `license_sequence *int64 json:"license_sequence,omitempty"` dan
   `license_sha256 string json:"license_sha256,omitempty"` (sha256 kanonik set atau berkas v2 yang ditandatangani). `omitempty` membuat
   nilai nol tidak ikut `json.Marshal` di `signingBytes` (`types.go:1037-1044`), sehingga respons LS lama
   tetap terverifikasi oleh MDM baru, dan LS baru hanya mengisi field ini untuk klien yang mengirim header
   `license.v3` (respons ke MDM lama byte-nya identik dengan hari ini).
3. **MDM baru**: mengirim header di check-in; menerima `license` bentuk v2 (verifikasi `VerifyForInstallation`
   lama → set sintetis `sequence 0`, aturan v2 legacy) **atau** v3 (`VerifySetForInstallation` §3.4) hanya
   bila respons menyertakan `license_sequence` yang sah. `client.go:427-435` diperluas: format yang
   diterima `2` atau `3`; format `3` tanpa `license_sequence` ditolak. `Activate`
   (`client.go:122-142`) dan `register` tetap v2-only: aktivasi pertama selalu satu paket `base` → v2
   setara; set v3 pertama datang lewat check-in setelah registrasi.
4. **LS baru**: menyimpan `supports_v3` (true bila `license_formats` memuat 3 dan tanda tangan sah) dan
   `mdm_installed_sequence` dari setiap check-in. Instalasi lama mendapat v2 sampai MDM-nya check-in
   dengan kapabilitas. **Check-in ber-kapabilitas pertama langsung dikonversi**: LS membangun set v3
   pertama (`sequence 1`) dari paket `base` yang dimigrasi (§4.3) dan mengirimnya di respons check-in itu
   juga (tidak menunggu grace v2 habis — keputusan revisi 4, §3.7).
5. **MDM lama pada instalasi v3** (downgrade biner): tanpa header kapabilitas, LS tidak mengirim v3. Bila
   instalasi punya set v3 dan paket aktif >1, LS tidak mengirim lisensi (MDM lama menerima
   `ErrLicensePending`, berkas v3 tersimpan gagal verifikasi di biner lama → `invalid`/baca-saja) dan
   menandai `legacy_mdm_on_v3` + peringatan operator. Jalur rollback yang didukung: operator void semua
   paket kecuali `base`; pada check-in berikutnya tanpa header, LS menerbitkan v2 dari paket `base` itu
   (`SignLicenseV2`), mencatat set `sequence+1` format 2, dan mengosongkan `supports_v3` — MDM lama kembali
   jalan dengan aturan v2 legacy. MDM baru yang menerima v2 saat masih memegang riwayat v3? Tidak terjadi:
   penolakan downgrade §3.4 poin 5 tetap berlaku untuk MDM yang sudah memasang set v3 (rollback 0.2.9
   mengharuskan biner lama dipasang ulang terlebih dahulu).
6. **Status pengantaran LS**: v2 → aturan `deliveryState` lama (`installed_issued_at`). v3 →
   `mdm_installed_sequence == latest.sequence` terpasang; `<` belum terpasang (pending); `>` →
   `mdm_ahead` (LS tertinggal, mis. restore cadangan) dengan peringatan operator; alokasi berikutnya
   memakai `GREATEST(last_sequence, mdm_installed_sequence)+1` (§4.1). `license_sha256` yang dikirim MDM
   bila berbeda dari set terbaru dengan sequence sama → ditandai `set_conflict`.
7. **MDM baru ↔ LS lama**: perilaku v2 legacy berlaku penuh (termasuk grace 14 hari) sampai operator
   menaikkan LS; tidak ada fitur paket, dan itu konsisten dengan keputusan "grace hanya milik v2".

### 3.7 Konversi langsung v2 → v3 dan penghangusan sisa tenggang

Keputusan pemilik (revisi 4): konversi berlaku langsung ke aturan v3, walau sisa tenggang v2 hangus; sistem
**tidak boleh diam-diam menyatakan hak aktif** setelah konversi. Titik konversi:

1. **Otomatis (jalur utama): check-in pertama MDM ≥ 0.3.0** pada instalasi yang artefaknya masih v2
   (`supports_v3=false`; artefak terpasang masih v2). Di check-in yang sama LS membangun set v3
   `sequence 1` dengan satu paket `base` berisi nilai v2 (seats, edition, term, issued_at, expires_at,
   maintenance_until; `package_id` = uuid v5 identik dengan backfill §4.3) dan mengirimnya bersama
   `license_sequence: 1`. Bila paket `base` masih berlaku (`expires_at > now` atau perpetual) tidak ada
   yang hangus. Bila `expires_at <= now`: pada v2 itu adalah `grace` (sampai `expires_at + 14 hari`) atau
   `expired`; pada v3 paket tidak dihitung → **state `expired`, `seats_total` 0, dashboard baca-saja
   seketika saat set diterima**. MDM memverifikasi set (sah), memasangnya (bukan menolak), dan pada
   `GET /v1/license` melaporkan `state: "expired"`, `writes_blocked: true`, `legacy_v2: false`, notice
   konversi berisi `previous_expires_at` dan `grace_forfeited_until = expires_at + 14 hari`.
2. **Manual: aksi operator pada instalasi ber-`supports_v3` yang masih menyimpan artefak v2** (mis.
   `expires_at` lama sudah lewat lalu operator menerbitkan paket baru): respons set v3 langsung
   menggantikan v2; pratinjau dampak (§5.2) menampilkan status sebelum (`grace v2`) vs sesudah
   (`expired`/`valid`) dan wajib `confirm_conversion`.
3. **Instalasi yang tidak pernah menerima set v3** (MDM tetap < 0.3.0) tetap v2 dengan grace-nya; tidak ada
   konversi, tidak ada penghangusan.

Tidak diam-diam menyatakan aktif — kewajiban tiap permukaan:
- **MDM** `GET /v1/license`: untuk set v3 tidak pernah mengeluarkan `grace` atau `valid` untuk paket yang
  `expires_at <= t`; `seats`, `edition`, `state`, `writes_blocked` dihitung `Aggregate` (0/0/expired/true).
  `licenseStateDTO` menambah `conversion_notice` (sekali tampil di kartu/banner sampai ditutup admin):
  "Lisensi v2 berakhir <tanggal> dan sedang dalam masa tenggang 14 hari; konversi ke format versi 0.3.0
  berlaku langsung sehingga masa tenggang tidak berlaku lagi — perpanjang untuk membuka tulis"; field
  `legacy_v2` menjadi `false`. Hero tidak boleh menampilkan "aktif"/"masa tenggang".
- **LS**: `GET /v1/installations/{id}/packages` dan tabel instalasi menampilkan status v3 (`expired`)
  beserta anotasi `grace_forfeited_until` (kolom `license_installation.grace_forfeited_until`, §4.1 —
  atau diturunkan dari `license_issued` v2 terakhir saat konversi) dan alasan konversi; status turunan
  `computeAuthoritativeLicenseState` untuk set v3 tidak pernah `grace`. Audit `license.convert_v3` (aktor
  `system:checkin` atau operator) berisi seats/edition/expires_at/grace_forfeited_until.
- **Alert/reminder sekali** pada konversi yang menghanguskan grace: `license.v2_grace_forfeited`
  (severity warning, termasuk kedaluwarsa) dikirim ke penerima berwenang yang sama dengan §7 (tujuan
  Email/Telegram terkonfigurasi + transport siap, banner sesi ber-`devices.read`), memakai kunci dedup
  `('expired@<expires_at>')` yang sama sehingga tidak dobel dengan reminder kedaluwarsa.
- **Operator / pra-rilis**: panduan rilis 0.3.0 (Fase E) dan catatan upgrade LS menegaskan: (a) setiap MDM
  0.2.x yang naik ke 0.3.0 langsung dikonversi pada check-in pertama; (b) lisensi v2 yang sudah lewat
  sebagai `expired` di v2 maupun v3. Tidak ada cara upgrade yang menghindari konversi ini selain menaikkan
  biner sebelum `expires_at`, memperpanjang v2 sebelum upgrade, atau renew paket `base` di LS baru setelah
  `expires_at` (paket yang sudah lewat tetap boleh di-renew, §5.1 poin 1).

Status gabungan transisi (ringkas):

| Artefak terpasang | v2 berakhir di masa depan | v2 `expires_at <= now < expires_at+14h` | v2 lewat grace |
|---|---|---|---|
| MDM tetap 0.2.x / LS lama | valid (v2 legacy) | grace (v2 legacy) | expired |
| MDM ≥ 0.3.0 + LS baru (setelah check-in/aksi) | v3 valid, paket `base` berjalan | **v3 expired, grace hangus**, notice + alert | v3 expired, notice konversi saja |
| MDM 0.2.x → 0.3.0 tetapi LS masih lama (belum ada set v3) | v2 legacy valid | v2 legacy grace | v2 legacy expired |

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
  sha256 text NOT NULL DEFAULT '',        -- sha256 kanonik set/berkas untuk deteksi set_conflict
  reason text NOT NULL DEFAULT '',       -- issue | add_package | renew | upgrade | trial | void | rekey | rollback_v2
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
  ADD COLUMN IF NOT EXISTS supports_v3 boolean NOT NULL DEFAULT false,     -- dari header kapabilitas check-in
  ADD COLUMN IF NOT EXISTS last_sequence bigint NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS trial_used_at timestamptz,                      -- sekali per instalasi, permanen
  ADD COLUMN IF NOT EXISTS mdm_installed_sequence bigint,                  -- dilaporkan header (bisa > last_sequence)
  ADD COLUMN IF NOT EXISTS mdm_installed_sha256 text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS legacy_mdm_on_v3 boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS converted_v3_at timestamptz,                    -- saat artefak v2 → set v3 (auto/manual)
  ADD COLUMN IF NOT EXISTS grace_forfeited_until timestamptz;              -- expires_at v2 + 14 hari bila > converted_v3_at
```
- `license_issued` (v2) tetap dipertahankan untuk MDM lama dan riwayat; untuk instalasi v3 (`supports_v3`),
  `license_issued` tidak lagi ditulis — set yang otoritatif. Setiap penerbitan v2 (legacy) tetap
  meng-upsert baris `license_package` `base` di transaksi yang sama agar daftar paket akurat.
- **Alokasi `sequence`** dalam satu transaksi `SELECT ... FROM license_installation ... FOR UPDATE` (lock
  yang sudah ada di `IssueLicense` `store.go:1004`):
  `next = GREATEST(last_sequence, COALESCE(mdm_installed_sequence, 0)) + 1`; sisipkan set, perbarui
  `last_sequence`. `UNIQUE (installation_id, sequence)` adalah pengaman terakhir sekaligus jawaban race
  penerbitan bersamaan (§8). `MemStore` mencerminkan struktur & aturan yang sama (map per instalasi +
  mutex yang sudah ada).
- **Renew** memperbarui baris `license_package` di tempat (`kind` hanya bisa `trial`→`base`, `seats`,
  `edition`, `term`, `expires_at`, `maintenance_until`, `issued_at`, `updated_set_id`, `updated_at`); nilai
  lama tetap terbaca di `signed_file` set-set sebelumnya (disimpan selamanya, Q #5). Void/trial superseded
  mengisi `ended_*` dalam transaksi yang sama.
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
  converted_from_v2 boolean NOT NULL DEFAULT false,
  grace_forfeited_until timestamptz,       -- diisi bila konversi v2→v3 melewati expires_at v2 dalam grace
  notice_ack_at timestamptz,               -- admin menutup notice konversi (tidak menghapus riwayat)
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
  anti-replay (role privileged seperti `instance_license`; `cendoryx_app` hanya SELECT). `format_version`
  di `license_set` menentukan aturan evaluasi: `2` → aturan v2 legacy (grace), `3` → aturan v3 tanpa grace.
- **Migrasi data**: `license.signed_file` (atau `instance_license`) v2 yang ada menjadi `license_set`
  `format_version=2, sequence=0` dengan satu paket `base` (`package_id = uuid v5(<instance_id>:<issued_at
  RFC3339Nano>)` deterministik, rumus sama dengan §4.3); isi berkas v2 tidak diubah. Idempoten:
  `INSERT ... ON CONFLICT (singleton) DO NOTHING`; aman dijalankan ulang (PG). Proyeksi `license_package`
  ditulis dalam transaksi yang sama.
- Setiap set baru yang diterima mengganti proyeksi `license_set` + `license_package` secara atomik dalam
  satu transaksi (hapus/isi ulang proyeksi paket); set lama tidak perlu disimpan di MDM (riwayat ada di LS).
- **High-water**: pakai `instance_settings['license.high_water_at']` yang ada (`store/license.go:23`);
  tidak ada kolom baru.

### 4.3 Migrasi data lisensi LS yang ada
Instalasi yang sudah punya `license_issued` non-revoked: baris terbaru yang non-revoked menjadi
`license_package` `base` (`package_id = uuid v5(<installation_id>:<issued_at RFC3339Nano>)` deterministik),
`license_license_set` `format_version=2, sequence=0` dengan `signed_file` lama, dan `supports_v3=false`.
`trial_used_at` diisi dari `MIN(created_at)` baris `license_issued` ber-`kind='trial'` bila ada.
`last_sequence` tetap 0. Idempoten via `ON CONFLICT DO NOTHING`. Penerbitan v3 pertama untuk instalasi itu
`sequence 1` (Q #4) **segera** saat check-in ber-kapabilitas pertama atau aksi operator; grace v2 tidak
ditunda (§3.7). Saat konversi, `converted_v3_at = now` dan bila `expires_at <= now < expires_at + 14 hari`
maka `grace_forfeited_until = expires_at + 14 hari` dan audit `license.convert_v3` dicatat.

## 5. API baru/berubah

### LS — rute operator (origin check seperti rute yang ada; step-up `verifyOperatorStepUp` untuk aksi
penerbitan/void seperti rute revoke `server.go:1010`)
- `POST /v1/installations/{id}/licenses` — **berubah**: body
  `{ "action": "new"|"renew"|"seats"|"edition"|"trial", "package_id"?: uuid, "seats"?: int, "edition"?: string,
  "term"?: string, "months"?: int, "add_months"?: int, "maintenance_months"?: int,
  "expected_sequence"?: int64, "acknowledge_downgrade"?: bool, "confirm_conversion"?: bool }`.
  - `new` → paket `kind=base` baru.
  - `seats` → paket `kind=seats` baru (tambah seat; edisi = edisi efektif saat itu, informasi; butuh `base`
    aktif).
  - `edition` → paket `kind=edition` baru (`seats` dipaksa 1 penanda; `edition` harus lebih tinggi dari
    edisi `base` aktif; **tidak menambah kuota**; butuh `base` aktif).
  - `trial` → paket trial (sekali per instalasi; ditolak 409 `trial_not_allowed` bila ada paket lain atau
    `trial_used_at` terisi).
  - **`renew`** (Q #3 B) — aturan aman lengkap §5.1 (termasuk penurunan seat/edisi dengan
    `acknowledge_downgrade`).
  - Instalasi MDM lama (`supports_v3=false`) dengan ≥1 paket aktif → 409 `legacy_mdm_single_package`
    ("MDM instalasi ini < 0.3.0; hanya satu paket diizinkan"); paket pertama (dan renew/ubah seat/edisi
    paket tunggal itu) → dijawab berkas v2 lewat `SignLicenseV2` lama (satu berkas v2 dengan seat/edisi/
    masa berlaku baru, setara "menggantikan" hari ini) + upsert baris `license_package` `base`.
  - Instalasi `supports_v3=true` yang artefaknya masih v2: aksi apa pun (renew/new/seats/edition/trial/void)
    menerbitkan set v3 `sequence 1` (konversi manual, §3.7); bila aksi itu memperpanjang `base` yang sudah
    lewat `expires_at`, hasilnya langsung `valid` dengan `expires_at` baru — bila tidak, hasilnya `expired`
    dan request wajib `confirm_conversion: true` (409 `confirm_conversion_required`, pratinjau §5.2).
  - Respons: `{ set, packages:[...], legacy: bool, sequence: int, plan: {...} }`.
- `POST /v1/installations/{id}/packages/{package_id}/void` — void per paket (alasan wajib); set baru
  `sequence+1` tanpa paket itu; audit `license.package_void`. Void paket terakhir (termasuk `base`) →
  `packages: []`; tidak ada 409 khusus (Q #1). Void langsung berlaku saat set diterima MDM.
- `POST /v1/installations/{id}/rekey` (perilaku baru pada `RekeyInstallation`): setelah kunci baru terdaftar,
  terbitkan set `sequence+1` untuk semua paket aktif.
- `GET /v1/installations/{id}/packages` — daftar paket (aktif, void, habis) + status turunan per paket
  dihitung pada `now` LS (dihitung / tidak dihitung; tanpa grace).
- `GET /v1/installations/{id}/license-sets` dan `.../license-sets/latest` — semua set (Q #5: disimpan
  selamanya) dan set terbaru untuk operator.
- Check-in `POST /v1/installations/checkin`: header kapabilitas §3.6 (body tidak berubah); respons membawa
  `license` (v3 set untuk klien ber-kapabilitas, v2 untuk legacy) + `license_sequence`/`license_sha256`
  hanya untuk klien ber-kapabilitas.
- `computeAuthoritativeLicenseState` (`types.go:1196`) untuk set v3 memakai `Aggregate` (tanpa grace);
  untuk v2 tetap rumus lama dengan `LicenseGraceWindow` 14 hari.

### 5.1 Aturan aman `renew` (Q #3 B)

Semua validasi dijalankan **di dalam transaksi `FOR UPDATE`** terhadap paket aktif terkini di DB (bukan
tampilan klien); satu `renew` = satu set baru `sequence+1`, atomik (set + baris paket + audit).

1. **Target**: `package_id` (default = `base` aktif). Harus milik instalasi itu dan aktif
   (`ended_at IS NULL`); paket void → 409 `package_voided`. Paket yang sudah `expired` (lewat
   `expires_at`) tetap boleh di-renew: ia hidup kembali mulai `now` (`max(expires_at, now)` = `now`).
2. **Optimistic guard**: bila `expected_sequence` dikirim (wizard selalu mengirim), harus sama dengan
   `GREATEST(last_sequence, mdm_installed_sequence)` saat ini; beda → 409 `sequence_conflict` (wizard memuat
   ulang). `package_id` yang sudah berubah/void ditangkap poin 1.
3. **Minimal satu perubahan**: `add_months`, `maintenance_months`, `seats`, atau `edition` harus diisi;
   kosong semua → 400 `no_change`.
4. **Masa berlaku** (boleh sekaligus dengan seat/edisi):
   - Berjangka (`monthly`/`annual`): `add_months` 1..120; `new_expires_at = addMonths(max(old.expires_at, now), add_months)`
     (UTC, pola `addMonths`/`monthsCover` wizard `app.js:2623-2650`); `term` dinormalkan `annual` bila total
     bulan ≥ 12, selain itu `monthly`. `add_months` kosong → `expires_at` tidak berubah (renew seat/edisi saja).
   - Perpetual: `maintenance_months` 1..120; `new_maintenance_until = addMonths(max(old.maintenance_until, now), n)`.
   - **Term tidak boleh berpindah keluarga** lewat renew (berjangka ↔ perpetual ditolak 400
     `term_change_not_allowed`; subscription → perpetual adalah paket berdasarkan produk baru). `add_months`
     pada perpetual atau `maintenance_months` pada berjangka → 400 `invalid_request`.
   - `issued_at` paket = `issued_at` set baru; `expires_at`/`maintenance_until` harus > `issued_at`.
5. **Seat** (opsional, eksplisit): 1..1.000.000; hanya `kind` `base`/`seats`; untuk `edition`/`trial` →
   400 `seats_not_editable`. Mengganti seat paket target (bukan menambah). Seat tidak pernah berubah karena
   field `edition`.
6. **Edisi** (opsional, eksplisit): `edition` ∈ vocabulary; hanya `kind` `base`/`edition`; untuk `seats`
   → 400 `edition_not_editable`.
   - `base`: boleh edisi mana pun (naik/turun), tetapi bila ada paket `edition` aktif, hasil setelah renew
     wajib tetap membuat paket `edition` **lebih tinggi** dari `base`; bila tidak → 409
     `edition_package_conflict` (operator void paket `edition` dulu atau pilih edisi lebih rendah).
   - `edition`: hasilnya wajib tetap lebih tinggi dari edisi `base` aktif pada set yang sama → selain itu
     428/400 `edition_not_above_base`.
7. **Trial → berbayar**: `renew` pada `kind: trial` mengubahnya menjadi `base` (`package_id` tetap,
   `trial_used_at` tetap terisi). Wajib menyertakan `edition` (tidak ada default otomatis) dan
   `add_months` ≥ 1 (atau `term: perpetual` + `maintenance_months` bila menaikkan ke perpetual — satu-
   satunya pengecualian pindah keluarga, karena trial bukan produk berbayar); `seats` opsional, default
   seat trial. Trial tidak boleh di-renew sebagai trial.
8. **Konfirmasi penurunan** (keputusan revisi 4: penurunan **boleh** dengan konfirmasi operator): bila
   hasil renew membuat `edition` efektif turun (peringkat lebih rendah dari sebelum renew) **atau**
   `seats_total` hasil agregat set baru `<` seat efektif sebelumnya **atau** (pada v2 legacy) `seats`/
   `edition` turun, server mewajibkan `acknowledge_downgrade: true`; tanpa itu → 409
   `downgrade_requires_confirm` dengan pratinjau dampak (§5.2) berisi sebelum/sesudah: seat total, edisi
   efektif, fitur yang hilang (`HasFeature` dicabut), `devices_used`, `over_capacity` dan apakah dashboard
   akan baca-saja. Server membandingkan terhadap `seats_total`/edisi efektif pada `now` (paket yang sudah
   kedaluwarsa tidak dihitung sebelum renew). Penurunan seat di bawah `devices_used` tetap diterima dengan
   konfirmasi; akibatnya `devices_used > seats_total` → baca-saja sampai perangkat di-retire atau paket
   ditambah (§3.5 poin 6–7). Konfirmasi dicatat di audit (`acknowledged_downgrade: true`,
   `before`/`after`). Penurunan hanya berlaku untuk paket target (`base`/`seats`/`edition`); paket `trial`
   tidak bisa diturunkan.
9. **Batasan lain**: `seats_total` hasil ≤ 64×1.000.000 tetap dijaga CHECK/validasi; tidak ada perubahan pada
   paket lain; tidak ada perubahan `package_id`.
10. **Audit**: `license.renew` dengan `{package_id, before:{seats,edition,term,expires_at,maintenance_until,kind},
    after:{...}, sequence}`; set `reason='renew'`. Nilai sebelum tetap ada di `signed_file` set lama.
11. **MDM lama**: renew pada paket tunggal tetap menghasilkan satu berkas v2 lewat `SignLicenseV2` (aturan
    seat/edisi/masa berlaku sama dengan wizard sekarang; tanpa `edition` package). Penurunan seat/edisi pada
    v2 legacy juga wajib `acknowledge_downgrade` (pratinjau §5.2 mode v2).

### 5.2 Pratinjau dampak dan konfirmasi operator

Satu fungsi perencanaan murni (`licenseserver.PlanChange`) dipakai bersama oleh endpoint pratinjau dan
eksekusi (server tidak menandatangani apa pun yang tidak sama dengan pratinjau — pola yang sama dengan
`wizPlan`/`wizPreview` di `app.js:2620-2750`):

- `POST /v1/installations/{id}/license-plan` (body sama dengan `POST .../licenses` + `{action:"void"|"convert"}`
  untuk aksi lain; operator, tanpa efek samping, tidak menandatangani). Respons `plan`:
  `{ sequence_before, sequence_after, format_before: 2|3, format_after: 3, legacy_mdm: bool,
  before: {seats_total, edition, state, expires_at, maintenance_until, devices_used, over_capacity,
  writes_blocked, grace: bool}, after: {...}, grace_forfeited: {applies: bool, until: timestamp,
  reason}, downgrade: {seats: bool, edition: bool, removed_features: [...], becomes_read_only_without_action:
  bool}, requires: ["acknowledge_downgrade"|"confirm_conversion"], warnings: [{code, message}],
  packages_before/after: [...] }`.
- **Konversi yang menghanguskan grace** (`format_before: 2`, `state_before: grace`, `state_after:
  expired`): `warnings` memuat `grace_forfeited` dengan pesan eksplisit: "Lisensi v2 berakhir <tgl> dan
  masih dalam masa tenggang sampai <tgl+14>. Setelah konversi ke format v3, masa tenggang tidak berlaku:
  status menjadi kedaluwarsa dan dashboard masuk baca-saja sampai paket diperpanjang." `requires` memuat
  `confirm_conversion`; endpoint terbit/renew/void menolak 409 `confirm_conversion_required` tanpa
  `confirm_conversion: true`. Respons sukses menyertakan `plan` yang sama untuk ditampilkan/diaudit.
- **Penurunan seat/edisi** (renew): `downgrade.seats`/`downgrade.edition`, daftar fitur yang hilang
  (mis. `remote_view`, `geofence`, `shift_mode`), `becomes_read_only_without_action` bila
  `devices_used > after.seats_total` pada state `valid`. `requires` memuat `acknowledge_downgrade`.
- UI wizard menampilkan `plan` (tabel sebelum/sesudah + peringatan) dan checkbox konfirmasi wajib sebelum
  tombol "Terbitkan" aktif; nilai `confirm_conversion`/`acknowledge_downgrade` dikirim bersama request.
  Bila server mengembalikan 409 (`sequence_conflict`, `confirm_conversion_required`,
  `downgrade_requires_confirm`), wizard memuat ulang `license-plan` dan menampilkan ulang pratinjau.
- Eksekusi tetap memvalidasi ulang di dalam transaksi `FOR UPDATE` (§5.1); bila hasil aktual berbeda dari
  pratinjau (mis. paket lain berubah di antara), server menolak 409 `plan_changed` dan klien mengulang
  pratinjau.

### 5.3 Respons instalasi dan status konversi
- Check-in ber-kapabilitas pertama: LS membuat set v3 `sequence 1` lalu mengembalikan
  `license` = set, `license_sequence: 1`, `license_sha256`; `grace_forfeited_until` disimpan di
  `license_installation` (§4.1) dan tercermin di `GET /v1/installations/{id}/packages`/detail.
- `GET /v1/installations/{id}/packages` menambah `grace_forfeited_until` dan `converted_v3_at`.
- Audit: `license.convert_v3`, `license.renew` (dengan flag konfirmasi), `license.package_void`,
  `license.package_issue` — semua memuat `plan` ringkas.

### MDM
- `GET /v1/license` — DTO `licenseStateDTO` (`httpapi/license.go:312`) menambah:
  `set_sequence`, `packages: [{package_id, kind, seats, edition, term, issued_at, expires_at,
  maintenance_until, status: active|expired, days_left, counted: bool}]` (paket void tidak ada di daftar;
  UI menampilkannya sekali lewat banner saat set baru menghapusnya), `aggregate: {seats_total, edition,
  state: valid|expired|revoked|invalid, maintenance_until, expires_at, over_capacity: bool}`,
  `checkin_stale_days` (> 14 hari sejak `last_check_in` sukses terakhir; `checkin_never: true` sebagai info
  bila belum pernah check-in), `reminders: [...]` untuk banner, `legacy_v2: bool` (true bila artefak v2;
  `grace` dipertahankan hanya di sini), `conversion_notice: {previous_expires_at, grace_forfeited_until,
  acknowledged: bool} | null` (diisi bila set v3 berasal dari konversi v2 yang `expires_at`-nya sudah lewat;
  `grace_forfeited_until` hanya bila masih dalam 14 hari; ditutup lewat `POST /v1/license/notice-ack`
  oleh sesi ber-`devices.manage`/instance admin — hanya menyembunyikan banner di MDM, riwayat tetap di
  LS). Field lama (`seats`, `edition`, dll.) diisi dari agregat.
- `POST /v1/instance/license` (impor berkas) dan jalur task queue `ApplySignedLicense` menerima v3 dengan
  aturan §3.4 yang sama (termasuk idempoten); impor v2 tetap jalan (set sintetis).
- `POST /v1/license/notice-ack` (baru, `requireWriteOrigin` + sesi ber-`devices.manage` atau instance
  admin): menyembunyikan `conversion_notice` di MDM (`license_set.notice_ack_at`); tidak mengubah entitlement
  atau riwayat LS. Idempoten.
- `POST /v1/instance/license/check-now` tidak berubah; check-in mengirim header kapabilitas §3.6.
- Gate tulis `writeBlockedReason` (`handler.go:532`): v3 → blokir bila state expired/revoked/invalid atau
  (state valid dan) `devices_used > seats_total`, dengan pengecualian retire (§3.5 poin 6) serta
  `/v1/auth/*`, `/v1/instance/license*`, `/v1/instance/license/check-now`, `POST /v1/license/notice-ack`
  seperti jalur pemulihan yang sudah ada; v2 → perilaku lama.
- Semua rute baca lisensi (`GET /v1/license`, banner/reminder) tetap mensyaratkan `devices.read`; tidak ada
  endpoint baru yang membuka `devices_used`/daftar paket ke peran tanpa `devices.read`.

## 6. UI

- **Wizard LS** (`ui/app.js:2579`, `KINDS`): menjadi "Tambah paket seat" (menambah paket `seats`, **tidak
  lagi mengganti total** — label & deskripsi berubah; riwayat lama tetap "menggantikan"), "Naik edisi"
  (paket `edition`; 1 seat penanda, **tidak menambah kuota**, hanya naik, butuh `base` aktif), "Perpanjang
  paket" (pilih `package_id`, default `base`; tambah bulan; field **seat** aktif untuk `base`/`seats`; field
  **edisi** aktif untuk `base`/`edition` — mengubah edisi tidak menambah seat; **pratinjau dampak** dari
  `POST /v1/installations/{id}/license-plan` (§5.2): tabel sebelum/sesudah berisi format, status, seat
  total, edisi efektif, tanggal berakhir/maintenance, perangkat terpakai, kelebihan kuota, fitur yang
  hilang, tenggang v2 yang hangus; penurunan seat/edisi atau hilangnya grace **tidak diblokir** tetapi
  tombol "Terbitkan" baru aktif setelah centang konfirmasi `acknowledge_downgrade` /
  `confirm_conversion`; mengirim `expected_sequence`), "Trial", "Paket baru (dasar)".
  `kindAvailability` (`app.js:2591`) disesuaikan; instalasi MDM lama hanya menampilkan opsi yang
  menghasilkan v2 dan tambah paket ke-2 dinonaktifkan dengan alasan. Konfirmasi void paket terakhir:
  peringatan "instalasi tanpa lisensi → baca-saja". Banner konversi di detail instalasi LS untuk
  `grace_forfeited_until`.
- **Detail instalasi LS**: tabel paket (`package_id` pendek, jenis, seat, edisi, berakhir, status
  aktif/kedaluwarsa/void — tanpa grace, aksi Perpanjang/Ubah edisi/Void), total seat (dengan catatan
  penanda edisi tidak dihitung), edisi efektif, riwayat set (`sequence` naik; semua set tersimpan),
  peringatan `mdm_ahead`/`legacy_mdm_on_v3`, dan kolom `converted_v3_at`/`grace_forfeited_until` untuk
  instalasi yang dikonversi dari v2 dalam tenggang.
- **Kartu MDM** (`LicenseCard.tsx:38`): hero tetap (edisi efektif, seat terpakai/total, tanggal); tambah
  **daftar paket** (jenis, seat, berakhir, badge status active/expired; label grace hanya untuk berkas v2
  legacy), peringatan bila `devices_used > seats_total` ("kelebihan perangkat: mode baca-saja — retire
  perangkat atau tambah/perpanjang paket"), peringatan bila `expired` ("lisensi/ paket berakhir — perpanjang
  untuk membuka tulis"), dan peringatan/info "belum check-in N hari". Tombol "Retire perangkat" tetap
  tersedia saat baca-saja karena kapasitas. **Notice konversi** (`conversion_notice`): banner merah
  "Lisensi v2 berakhir <tgl> dan masih dalam masa tenggang sampai <tgl+14>. Konversi ke format 0.3.0 berlaku
  langsung sehingga masa tenggang tidak berlaku lagi dan dashboard baca-saja sampai paket diperpanjang."
  Hero menampilkan status `expired`, tidak pernah "aktif"/"grace" untuk set v3. Tombol ack hanya
  menyembunyikan banner di MDM setelah admin membacanya (sesi ber-`devices.manage`/instance admin).
- **Banner reminder**: di atas halaman (komponen banner yang ada di settings/overview), per paket yang
  berakhir dalam 60/14/7/1 hari (plus 30 hari), yang baru habis, dan pemberitahuan sekali saat paket
  di-void/disupersede (terdeteksi dari set baru), dengan tombol "Tutup untuk hari ini" (klien). Sesi
  dashboard hanya menerima banner/reminder bila ber-`devices.read` (lihat §7).

## 7. Reminder kedaluwarsa

- **Titik ambang**: 60, 30, 14, 7, 1 hari sebelum `expires_at` paket berjangka yang dihitung; saat
  kedaluwarsa (pertama kali `EffectiveTime > expires_at`, saat paket berhenti dihitung); saat void (paket
  hilang dari set baru yang diterima).
- **Aturan tepat ambang** (UTC, memakai `t = EffectiveTime`):
  - `days_left = (expires_at - t)`; ambang `N` berlaku saat `t >= expires_at - N*24h` dan `t <= expires_at`.
  - Pada setiap evaluasi dipilih **satu** ambang: `N` terkecil dari {60,30,14,7,1} yang sudah terlewati;
    bila MDM mati sehingga beberapa ambang terlewat, hanya ambang terkecil (paling mendesak) yang dikirim
    dan ambang lain yang sudah terlewati ditandai selesai agar tidak ada ledakan notifikasi.
  - Kedaluwarsa: dikirim sekali saat pertama `t > expires_at` (tik yang sama dengan berkurangnya kapasitas).
  - Void: dikirim sekali per kejadian saat set baru (`sequence` naik) tidak lagi memuat `package_id` yang
    sebelumnya ada, dan tidak ada penanda trial-superseded (trial yang diganti paket berbayar → info saja
    di kartu, bukan warning).
- **Dijalankan di MDM** (setiap tick lifecycle `lifecycle.go:822` `tick`, dievaluasi minimal tiap jam dan
  sekali saat startup `Run`), karena paket ada di set lokal dan jamnya monoton (`EffectiveTime`); LS tidak
  bisa menjamin email terkirim (konfigurasi ada di MDM). Reminder tetap jalan saat paket sudah
  kedaluwarsa dan instalasi baca-saja (tick lifecycle tidak lewat gate tulis dashboard).
- **Kanal**: banner dashboard (`GET /v1/license.reminders`) dan Email/Telegram lewat `alert` +
  `alert_notification` yang sudah ada (`store/backup_health.go:151-172` `raiseInstanceAlert`,
  `store/notification.go:78-105` `enqueueAlertNotifications`, `notify/notify.go`), jenis alert
  `license.package_expiring` (warning), `license.package_expired`/`license.package_voided` (warning), dan
  `license.v2_grace_forfeited` (warning, sekali, §3.7). Isi menyebut `package_id`/jenis paket, tanggal
  berakhir, jumlah seat/edisi yang akan/telah berkurang, dan langkah perpanjang; khusus konversi v2
  menyebut bahwa masa tenggang 14 hari hangus dan status menjadi kedaluwarsa. Karena kapasitas berkurang
  langsung tanpa grace, reminder ini adalah kontrol pengimbang utama; kegagalan kirim tetap meninggalkan
  banner.
- **Penerima = hanya yang dikonfigurasi dan berwenang** (Q #6) — berlaku untuk semua jenis alert di atas,
  termasuk `license.v2_grace_forfeited` dan banner:
  - Email/Telegram hanya ke tujuan yang diatur lewat jalur berizin: per tenant `alert_email_to`/
    `alert_telegram_chat_id` di `tenant_settings` (diubah lewat `PUT /v1/settings`, butuh `settings.write` =
    owner, `httpapi/settings.go:27`, validasi `:88-102`), dengan fallback default instalasi
    `alerts.email_to`/`alerts.telegram_chat_id` (diubah instance admin lewat `/v1/instance/settings`,
    `httpapi/instance_settings.go:27-46`, atau env operator `config/config.go:380-391`). String kosong per
    tenant mematikan kanal itu untuk tenant tersebut (`tenantAlertDelivery` `store/settings.go:112-132`).
  - Hanya kanal yang transportnya siap (`EmailTransport`/`TelegramTransport`, `store/notification.go:37-46`).
  - **Tidak** diturunkan dari alamat email akun admin, tidak menerima tujuan dari request/input pengguna,
    tidak ada broadcast ke tenant yang tidak mengonfigurasi kanal (dan tanpa default instalasi). Tidak ada
    notifikasi ke LS/operator pusat secara otomatis selain melalui konfigurasi yang sama.
  - Alert tersimpan terlihat oleh peran ber-`alerts.read`; banner dan `GET /v1/license` hanya untuk sesi
    dashboard terautentikasi ber-`devices.read` (`requireCap` `httpapi/license.go:217`) — isi sama dengan
    data lisensi yang memang sudah boleh dibaca peran itu. Tombol tutup banner/`notice-ack` hanya untuk
    sesi ber-`devices.manage` atau instance admin.
- **Deduplikasi**: `license_reminder_log` kunci `(package_id, threshold, ref)` — ambang memakai
  `ref = expires_at RFC3339`, kedaluwarsa `ref = 'expired@<expires_at>'`, void `ref = 'voided@<sequence>'`;
  renew mengubah `expires_at` sehingga ambang berlaku lagi untuk masa baru. Konversi yang menghanguskan grace
  memakai `ref = 'expired@<expires_at>'` pada paket `base` hasil konversi sehingga alert
  `license.v2_grace_forfeited` menggantikan (bukan menambah) reminder kedaluwarsa untuk `expires_at` itu.
  Baris `alert_notification` mengikuti aturan antrean yang ada (satu baris per kanal terkonfigurasi).
- Setelah habis: reminder "habis" dikirim sekali; pengurangan seat/edisi dan mode baca-saja terjadi
  otomatis pada `Aggregate` (tanpa grace) pada tik yang sama.
- Urutan saat konversi (tik check-in pertama MDM 0.3.0 yang memasang set v3 dengan `base` sudah lewat
  `expires_at`): set dipasang → `Aggregate` langsung `expired` → notice `conversion_notice` muncul di kartu
  → alert `license.v2_grace_forfeited`/`package_expired` sekali ke penerima berkonfigurasi. MDM tidak boleh
  menunggu check-in berikutnya untuk menampilkan notice (state dihitung dari set lokal).

## 8. Celah keamanan dan mitigasi

| Celah | Mitigasi |
|---|---|
| Inflasi edisi (paket kecil/trial menaikkan edisi) | Edisi hanya dari `base`/`edition` (peringkat tertinggi); paket `edition` wajib `seats=1`, tidak dihitung di total seat, harus lebih tinggi dari `base`; `seats` mewarisi; `trial` tidak pernah jadi kandidat. Divalidasi di LS (terbit/renew) dan di `Aggregate` (MDM & LS). |
| Perubahan edisi/seat lewat renew (Q #3 B) | Hanya operator LS terautentikasi (origin check + `verifyOperatorStepUp`, di dalam transaksi `FOR UPDATE`, `expected_sequence`), audit `license.renew` sebelum/sesudah; ditandatangani dalam set; edisi tidak menambah seat; penurunan edisi/seat butuh `acknowledge_downgrade`; aturan `edition_package_conflict`/`edition_not_above_base` mencegah set tidak sah. |
| Paket penyedia edisi tertinggi habis → fitur turun mendadak | Tanpa grace, penurunan terjadi tepat di `expires_at`; diimbangi peringatan 60/30/14/7/1 sampai H-0 dan saat habis; renew dapat menaikkan edisi `base`/`edition`; tanpa lock-in di kode. Bila `base` habis dan hanya `seats` tersisa, edisi efektif `essential` (konsekuensi Q27, ditampilkan di kartu). |
| Kapasitas turun mendadak → kelebihan perangkat | Perangkat tidak dihapus; dashboard masuk baca-saja (`devices_used > seats_total`), enroll ditolak, agent tetap menjalankan kebijakan; retire tetap diizinkan selama baca-saja karena kapasitas; perpanjang/tambah paket memulihkan; peringatan dini H-60..H-1. |
| Replay set lama / paket void dikembalikan | Signature + `sequence` monoton; `sequence < S` ditolak (`stale_set`); void = set baru `sequence+1` yang langsung berlaku saat diterima. MDM offline tetap memakai set terpasang sampai check-in berikutnya (batas yang diterima Q28). |
| Set sama diterima ulang (check-in berulang, impor ganda, task central) | `sequence == S` + hash kanonik identik → idempoten no-op (tanpa pasang ulang/audit ganda); `sequence == S` + hash berbeda → `set_conflict` ditolak (equivocation/tamper). `Aggregate` murni atas (set, `EffectiveTime`) → menerima ulang set tidak membekukan/memundurkan waktu dan tidak memperpanjang paket. |
| LS restore/rollback tertinggal dari MDM | Check-in membawa `installed_sequence`/`installed_sha256`; bila `> latest.sequence` LS menandai `mdm_ahead`, memberi peringatan operator, dan alokasi berikutnya `GREATEST(last_sequence, mdm_installed_sequence)+1`; MDM menolak set lebih rendah sampai itu terjadi. |
| Rollback jam | `EffectiveTime` (max jam dinding, high-water, issued_at, lastCheckIn) yang ada; v3 menolak `issued_at` > jam + 5 menit; high-water maju di setiap simpan (`lifecycle.go:188`); kedaluwarsa dan reminder dievaluasi pada `t = EffectiveTime`, jadi memundurkan jam dinding tidak memperpanjang paket. Batas jujur: root host yang menghapus baris DB bisa memundurkan (risiko terdokumentasi `license.go:77`). |
| Pencurian set | Set terikat `set_id = instance_id` + `instance_key_fingerprint`; kunci privat instalasi di MDM tidak keluar; salinan di mesin lain ditolak. |
| Header kapabilitas palsu | Header ditandatangani kunci instalasi dan terikat nonce/timestamp request check-in; verifikasi gagal → 401; LS tidak pernah mengirim v3 atau field bertanda tangan baru ke MDM yang tidak membuktikan kapabilitas. |
| Race penerbitan bersamaan (dua operator menambah/mengubah paket) | Transaksi `FOR UPDATE` pada `license_installation` + `UNIQUE (installation_id, sequence)`; `expected_sequence` menolak perubahan atas tampilan basi (409 `sequence_conflict`); renew pada paket yang void di transaksi lain → 409 `package_voided` — tidak pernah dua set ber-sequence sama. |
| Multi-paket di MDM lama | LS menolak (`supports_v3` false), tidak mengirim v3; MDM lama pada instalasi v3 tidak dikirimi v3 (§3.6 poin 5). |
| Trial berulang | `trial_used_at` permanen + partial unique `license_package_one_trial` + cek "tidak ada paket lain"; trial hilang otomatis dari set saat paket berbayar pertama terbit atau saat trial di-renew menjadi `base`; trial tolak grace. |
| Set terpotong/downgrade v3→v2 | `VerifySetForInstallation` menolak format <3 bila `license_set` terpasang v3; rollback biner ke 0.2.9 hanya lewat void paket tambahan + penerbitan v2 eksplisit operator (§3.6 poin 5). |
| Reminder salah sasaran / kebocoran | Hanya tujuan yang dikonfigurasi lewat jalur berizin dan transport siap; tidak ada derivasi dari akun admin/input; banner hanya sesi ber-`devices.read`; `alert_notification` menyimpan tujuan saat enqueue. |
| Field asing | Decode ketat (tidak dikenal → tolak) seperti `decodeJSON` LS saat ini; body check-in tidak ditambah field baru. |

## 9. Rencana implementasi, uji, risiko, dan asumsi

### 9.1 Tahapan & commit (cabang `release/0.3.0-stacked-licenses`)
- **Fase A** — format+agregasi+DB (~2–3 hari): `license.Set`/`VerifySet`/`Aggregate`/`PackageCounted` (tanpa
  grace) + unit test (termasuk golden JSON kanonik, batas `t == expires_at`, idempotensi hash), migrasi
  central `0015` + `MemStore`, migrasi MDM `0067` + permintaan data. Commit:
  `feat(license): format v3 set bertanda tangan dan agregasi paket`; `feat(db): tabel set/paket lisensi`.
- **Fase B** — LS API+UI (~4–5 hari): `SignLicenseV3`, `IssueLicenseSet` (transaksi+sequence), renew
  gabungan aturan §5.1, penurunan dengan `acknowledge_downgrade`, `PlanChange` + `POST .../license-plan`
  (§5.2), `confirm_conversion`, konversi langsung check-in pertama + `license.convert_v3`, void per paket,
  rekey set, endpoint daftar paket/set, header kapabilitas + `license_sequence`/`license_sha256` +
  `mdm_ahead` + rollback v2, wizard (pratinjau + centang konfirmasi) & tabel UI. Commit per endpoint:
  `feat(licenseserver): terbitkan set v3 dan paket bertumpuk`; `feat(licenseserver-ui): wizard paket`.
- **Fase C** — MDM terapan+kartu+reminder (~3–4 hari): `ApplySignedLicense`/check-in v3 (idempoten, header
  kapabilitas), `ResolveEffectiveLicense` dari agregat + gate baca-saja kapasitas + pengecualian retire,
  `GET /v1/license` paket + `conversion_notice` + `POST /v1/license/notice-ack`, `LicenseCard.tsx` daftar
  paket + banner + notice konversi, reminder + dedup + alert (`license.package_*` dan
  `license.v2_grace_forfeited`). Commit: `feat(mdm): terapkan set v3 dan kartu paket`;
  `feat(mdm): reminder kedaluwarsa paket`.
- **Fase D** — migrasi+kompatibilitas+uji (~2–3 hari): backfill data, uji kompatibilitas dua arah + header,
  e2e, dan tes penerimaan §9.2.1. Commit: `test(license): kompatibilitas MDM lama/baru dan e2e paket`;
  `test(license): penerimaan batas waktu, kirim ulang, downgrade, kelebihan kuota`.
- **Fase E** — dokumen+build 0.3.0 (~1 hari): panduan rilis `docs/release/0.3.0` (termasuk "tanpa grace
  untuk paket v3", **peringatan konversi langsung: sisa tenggang v2 hangus**, rollback), ADR status
  Diterapkan. Total estimasi: **~12–15 hari kerja** (1 pengembang).

### 9.2 Rencana uji
- Unit (`go test ./server/internal/license`): kanonik v3, tolak field asing, 2 base, trial bercampur,
  `edition` seats≠1 / tidak di atas base, `seats`/`edition` tanpa base ditolak validasi terbit,
  sequence sama/lebih kecil, set sama identik = idempoten, sequence sama hash beda = `set_conflict`,
  downgrade v3→v2, `issued_at` masa depan, batas waktu (`t == expires_at` dihitung; `t == expires_at + 1ns`
  tidak), agregasi (seat total, edisi dari base/edition, trial tidak menaikkan edisi, `seats` mewarisi,
  `base` habis → edisi turun ke `edition`/`essential`, `seats` yatim tetap dihitung, `edition` tidak
  dihitung seat, maintenance max, kelebihan kapasitas baca-saja, `devices_used == seats_total` boleh tulis,
  renew mengubah seat/edisi tanpa menambah seat, trial→base), v2 legacy tetap 14 hari grace selama belum
  dikonversi.
- PG-backed (`*_pg_test.go` mengikuti pola `audit_029_pg_test.go`): migrasi idempoten, `UNIQUE(installation_id,
  sequence)` pada dua transaksi paralel, `expected_sequence` basi → 409, renew memperbarui baris di tempat
  dan set lama menyimpan nilai lama, penolakan `edition_package_conflict`, `acknowledge_downgrade`, void →
  set baru, void base terakhir → set kosong, rekey semua paket, trial sekali (termasuk setelah renew),
  `trial_used_at` backfill, `mdm_ahead` menaikkan alokasi sequence, konversi langsung pada check-in pertama
  (termasuk grace v2 yang hangus, `grace_forfeited_until`, audit `license.convert_v3`), rollback v2 saat
  `legacy_mdm_on_v3`, `PlanChange` sama dengan hasil eksekusi.
- End-to-end dua proses (pola `E:\gotmp-k2\cdx-audit\e2e-audit.cjs` / `server/dev/e2e-license-server.cjs`):
  LS + MDM berjalan, check-in v3 via header kapabilitas, tambah paket seat, renew seat+edisi+masa sekaligus,
  void → MDM read-only bila perangkat > seat, retire perangkat membuka tulis, paket habis tepat di
  `expires_at` → seat turun & baca-saja & reminder, set sama dikirim ulang → tidak ada pasang/audit ganda.
  Kompatibilitas: MDM lama (0.2.9) ↔ LS baru (v2, tolak paket ke-2, tanda tangan respons utuh); MDM baru ↔
  LS lama (header diabaikan, tidak ada 400, v2 → set sintetis sequence 0, grace legacy jalan).

#### 9.2.1 Tes penerimaan wajib (kasus batas, kirim ulang, downgrade, kelebihan kuota)

Setiap baris adalah skenario yang harus lulus di e2e dua proses (bila memungkinkan) atau di uji unit/PG
setara, dengan `EffectiveTime` dapat diatur lewat jam uji.

| # | Skenario | Harapan |
|---|---|---|
| T1 | Batas waktu tepat: paket `base` `expires_at = X`; evaluasi pada `t = X` | Masih dihitung: `seats_total` penuh, `state = valid`, tulis boleh |
| T2 | Batas waktu + 1 ns: `t = X + 1ns` | Paket tidak dihitung: `seats_total` berkurang, `edition` sesuai kandidat tersisa, `state = expired` bila 0, tulis 403; reminder `license.package_expired` sekali; tidak ada state `grace` |
| T3 | Paket `seats` habis saat `base` masih hidup | `seats_total` turun sebesar paket itu; `edition` tetap edisi `base`; bila `devices_used > seats_total` → baca-saja; enroll ditolak; tidak ada fitur yang dicabut |
| T4 | Paket `edition` habis saat `base` masih hidup | Edisi efektif turun ke edisi `base`; `seats_total` tidak berubah (penanda tidak dihitung); gate fitur memakai edisi baru |
| T5 | `base` habis, `seats` masih hidup | `seats_total` = Σ `seats` yatim; `edition = essential` (tanpa `edition` aktif); `devices_used > seats_total` → baca-saja; retire diizinkan |
| T6 | Jam mundur: `high_water` > `expires_at` lalu jam dinding dimundurkan | Evaluasi memakai `EffectiveTime`, paket tetap tidak dihitung; tidak ada perpanjangan |
| T7 | `issued_at` set > `EffectiveTime + 5 menit` | Set ditolak (`future_set` versi `set`), set lama tetap |
| T8 | Kirim ulang set sama (check-in berulang / impor ulang / task central): `sequence == S`, hash identik | 200 idempoten; tidak ada pasang ulang, audit `license.installed` tidak bertambah, `installed_sequence` tetap, tidak ada reminder dobel; agregat pada `t` lebih lambat mengikuti waktu (bukan snapshot) |
| T9 | `sequence == S` dengan isi berbeda | Ditolak `set_conflict`; alert/log; set lama tetap; check-in melaporkan `mdm_installed_sha256` |
| T10 | Set lama dikirim lagi setelah void: `sequence < S` | Ditolak `stale_set`; paket void tidak hidup kembali; LS menandai `mdm_ahead` bila S > latest dan mengalokasikan `> S` |
| T11 | Void paket (termasuk `base` terakhir) diterapkan saat MDM online | Set baru diterima di check-in berikutnya; paket hilang seketika dari `seats_total`; `packages: []` → `expired`/baca-saja; reminder `license.package_voided` sekali |
| T12 | Void saat MDM offline | MDM tetap memakai set lama sampai check-in (batas Q28); begitu menerima set baru, efek langsung; tidak ada jam keberlakuan mundur |
| T13 | Downgrade edisi lewat renew (`base` enterprise → professional) tanpa `acknowledge_downgrade` | 409 `downgrade_requires_confirm` + pratinjau (fitur hilang: `remote_view`, `geofence`); tidak ada set diterbitkan |
| T14 | Downgrade edisi dengan `acknowledge_downgrade: true` | Set baru `sequence+1`; MDM setelah check-in: edisi efektif baru, gate fitur menolak fitur edisi atas; audit mencatat konfirmasi dan before/after |
| T15 | Downgrade seat lewat renew dari 50 → 20 dengan 30 perangkat aktif, `acknowledge_downgrade: true` | Set diterima; `devices_used(30) > seats_total(20)` → tulis 403 `over_capacity`, enroll ditolak `ErrSeatLimitReached`; perangkat tidak dihapus; `DELETE /v1/devices/{id}` (retire) diizinkan sampai 20 → tulis terbuka otomatis tanpa set baru |
| T16 | Naik edisi lewat renew tanpa field `seats` | `seats_total` tidak berubah; `package_id` sama; audit before/after |
| T17 | Naik edisi lewat renew dengan `seats` diisi | Seat mengikuti nilai eksplisit; bukan penambahan otomatis; bila nilai lebih kecil dari sebelumnya → butuh `acknowledge_downgrade` |
| T18 | Penurunan edisi `base` saat ada paket `edition` aktif yang tidak lagi lebih tinggi | 409 `edition_package_conflict`; tidak ada set diterbitkan |
| T19 | `devices_used == seats_total` (mis. 20/20) | Bukan kelebihan: tulis dashboard boleh, enroll baru ditolak `ErrSeatLimitReached` |
| T20 | Renew perpanjang paket yang sudah `expired` (`t > expires_at`) | Paket dihitung lagi mulai `now`, `expires_at = now + add_months` (tanggal lama tidak diakumulasi); baca-saja terbuka; reminder ambang baru berlaku untuk `expires_at` baru |
| T21 | Konversi v2 grace: instalasi v2 `expires_at = now - 3 hari`, MDM 0.2.9 naik ke 0.3.0 lalu check-in ber-kapabilitas pertama | LS menerbitkan set v3 `sequence 1` berisi `base` dengan `expires_at` lama; MDM memasangnya; `GET /v1/license` → `state: expired`, `writes_blocked: true`, `legacy_v2: false`, `conversion_notice.grace_forfeited_until = expires_at + 14 hari`; tidak pernah `valid`/`grace`; LS mencatat `grace_forfeited_until` + audit `license.convert_v3`; alert `license.v2_grace_forfeited` terkirim sekali ke penerima berkonfigurasi (dan tidak ke tenant tanpa kanal) |
| T22 | Konversi v2 yang masih aktif (`expires_at = now + 10 hari`) pada check-in pertama 0.3.0 | Set v3 `sequence 1`, `state: valid`, seat/edisi sama dengan v2, tidak ada grace hangus, tidak ada alert konversi |
| T23 | Instalasi grace v2 dengan MDM tetap 0.2.9 (LS baru) | Tetap v2 legacy: `grace` berlaku, tulis boleh, enroll menghitung seat selama grace; tidak ada set v3 |
| T24 | Konversi manual operator pada instalasi `supports_v3` yang masih v2 dalam grace tanpa `confirm_conversion` | 409 `confirm_conversion_required` + pratinjau menampilkan `state_before: grace`, `state_after: expired`; tidak ada set |
| T25 | Konversi manual dengan `confirm_conversion: true` | Set v3 terbit; notice MDM dan kolom LS terisi; audit memuat plan |
| T26 | Trial habis tepat di `expires_at + 1ns` | Trial tidak dihitung; `seats_total` turun; `trial_used_at` tetap; tidak bisa trial lagi (409 `trial_not_allowed`) |
| T27 | Void lalu kirim ulang set sebelum void (T10) dan renew paket yang sudah void | `stale_set` untuk set lama; `POST .../licenses` `renew` target void → 409 `package_voided` |
| T28 | Dua operator renew bersamaan dengan `expected_sequence` sama | Satu 200, satu 409 `sequence_conflict`; hanya satu set `sequence+1`; `UNIQUE(installation_id, sequence)` tidak dilanggar |
| T29 | Pratinjau vs eksekusi berubah di antaranya (`plan_changed`) | 409 `plan_changed`; tidak ada set diterbitkan; klien mengulang pratinjau |
| T30 | Penerima reminder: tenant tanpa `alert_email_to`/`alert_telegram_chat_id` dan tanpa default instalasi | Tidak ada baris `alert_notification` untuk tenant itu; banner hanya untuk sesi ber-`devices.read` |
| T31 | Grace hangus lalu paket baru diterbitkan sebelum `grace_forfeited_until` berakhir | Status kembali `valid`; `conversion_notice` tetap bisa ditutup admin; riwayat LS tetap ada |

### 9.3 Risiko dan konsekuensi operasional
- **Tanpa grace berarti tepat di `expires_at` (UTC)**: paket berhenti dihitung; bila `base` habis, seat dan
  edisi turun bersamaan → dashboard baca-saja sampai diperpanjang. Jam MDM harus sinkron (aturan
  `issued_at` +5 menit); batas memakai UTC sehingga operator WIB melihat perubahan pada dini hari lokal
  (mis. tanggal berakhir 00:00 UTC = 07:00 WIB). Peringatan 60/30/14/7/1 + H-0 adalah kontrol pengimbang;
  panduan rilis wajib menyarankan renew sebelum tanggal berakhir.
- **Instalasi dengan grace v2 yang sedang berjalan** saat upgrade ke 0.3.0: **konversi langsung** — sisa
  tenggang hangus, lisensi langsung `expired`/baca-saja di v3 (§3.7, A8, T21), diumumkan lewat
  `conversion_notice` di kartu MDM, kolom `grace_forfeited_until` di LS, audit `license.convert_v3`, alert
  `license.v2_grace_forfeited` ke penerima berwenang, dan catatan upgrade di panduan rilis 0.3.0. Operator
  yang tidak ingin kehilangan tenggang: naikkan MDM ke 0.3.0 sebelum `expires_at` atau perpanjang lisensi
  v2 lebih dulu; bila sudah lewat `expires_at`, renew paket `base` setelah upgrade (paket yang sudah lewat
  boleh di-renew dari `now`, §5.1 poin 1) atau biarkan MDM tetap 0.2.x sampai grace habis.
- **Penurunan seat/edisi lewat renew**: diperbolehkan dengan konfirmasi operator eksplisit
  (`acknowledge_downgrade`) dan pratinjau dampak (§5.2); tanpa konfirmasi ditolak 409. Penurunan seat di
  bawah `devices_used` langsung berakibat baca-saja karena kapasitas (perangkat tidak dihapus; retire tetap
  diizinkan untuk kembali ke kuota).
- **MDM offline melewati `expires_at`**: paket tetap berhenti dihitung di MDM karena evaluasi memakai jam
  dinding/`EffectiveTime` lokal (tidak butuh check-in); void dan paket baru butuh check-in.
- **Renew setelah habis** menghidupkan kembali paket mulai `now` (tanggal lama hilang, tidak ada akumulasi).
- Dua sumber kebenaran sementara (`license_issued` v2 vs set v3) — mitigasi: satu instalasi hanya satu rezim
  (`supports_v3`), `license_issued` dibekukan untuk v3, rollback eksplisit.
- MDM lama yang menerima berkas v3 (salah kirim manual/downgrade biner): ditolak verifikasi →
  `invalid`/baca-saja, bukan kembali ke lisensi lama; jalur rollback ada di §3.6 poin 5.
- Renew gabungan memperbesar permukaan perubahan: jaminan "edisi tidak menambah seat", konfirmasi penurunan,
  validasi `edition_package_conflict`, dan kecocokan `PlanChange` dengan eksekusi harus diuji di unit, PG,
  dan UI. Penurunan yang menghanguskan fitur atau masuk baca-saja adalah hak operator yang dikonfirmasi —
  server tidak memblokir, hanya mencatat audit dan menampilkan akibatnya sebelum terbit.
- **Dampak migrasi (komunikasi wajib)**: upgrade 0.3.0 tidak menunggu grace v2 habis; admin MDM/LS harus
  diberi tahu sebelum upgrade (panduan rilis, pesan rilis LS) bahwa lisensi v2 dalam tenggang (14 hari
  setelah `expires_at`) berubah menjadi `expired` saat check-in pertama MDM 0.3.0. Jendela risiko: instalasi
  yang `expires_at`-nya jatuh pada hari-hari upgrade; karena itu Fase E memuat catatan upgrade dan skrip/
  prosedur upgrade menyarankan memeriksa daftar instalasi berstatus `grace` sebelum menaikkan biner.
  Prosedur yang didokumentasikan (tanpa opsi aplikasi): (a) periksa daftar instalasi `grace` di LS dan
  `license_state` MDM (status v2 `grace` terlihat di `GET /v1/license`/detail instalasi); (b) renew v2
  yang akan jatuh tempo sebelum upgrade, atau (c) tunda upgrade MDM/LS instalasi itu sampai `expires_at`
  terlewati dan sudah `expired` di v2 (tidak ada yang hangus), atau (d) terima status `expired` lalu renew
  paket `base` dari LS 0.3.0 (hidup mulai `now`). Tidak ada set v3 yang menyatakan lisensi melewati
  `expires_at` masih aktif (§3.7).
- `resolveEffectiveLicense` untuk v3 perlu menghitung `CountInstallationDevices` pada setiap mutasi untuk
  gate kapasitas — satu query tambahan per request mutasi; pantau latensi.

### 9.4 Asumsi desain (tidak ada keputusan bisnis yang masih terbuka)

Semua keputusan pemilik sudah masuk: #1–#7 (revisi 2), #3 B, kedaluwarsa langsung tanpa grace dan
penerima reminder terbatas (revisi 3), **konversi langsung v2→v3 walau sisa tenggang v2 hangus**,
**penurunan seat/edisi lewat renew boleh dengan konfirmasi operator**, pratinjau dampak + konfirmasi
(revisi 4). Tidak ada pertanyaan yang memblokir implementasi. Hal berikut adalah asumsi desain yang
dipilih agar keputusan di atas konsisten; koreksi bila salah (bukan pertanyaan terbuka):

- A1. Batas kedaluwarsa inklusif: paket masih dihitung pada `t == expires_at`, berhenti pada `t > expires_at`
  (sama dengan batas `StateValid` v2 `!now.After(ExpiresAt)`); semua waktu UTC. Tidak ada toleransi jam
  tambahan selain high-water dan penolakan `issued_at` > jam + 5 menit.
- A2. `devices_used == seats_total` bukan kelebihan → tulis dashboard tetap boleh; hanya `>` yang
  memicu baca-saja; enroll baru tetap ditolak saat `used >= seats_total` seperti hari ini.
- A3. Retire perangkat (`DELETE /v1/devices/{id}`) diizinkan selama baca-saja karena kapasitas (tetapi tidak
  saat `expired`/`revoked`/`invalid`); tanpa ini admin tidak bisa keluar dari kelebihan kapasitas tanpa
  membeli paket.
- A4. Trial mengikuti aturan paket berjangka (habis langsung tidak dihitung, tanpa grace, tidak menaikkan
  edisi); renew trial menjadi `base` wajib menyebut `edition` dan masa berlaku.
- A5. Renew tidak boleh berpindah keluarga term (berjangka ↔ perpetual) kecuali trial → `base`;
  perpanjangan dari tanggal lama yang sudah lewat dihitung dari `now`.
- A6. Penurunan edisi/seat lewat renew diizinkan dengan konfirmasi eksplisit (`acknowledge_downgrade`)
  + pratinjau dampak; tanpa konfirmasi ditolak 409. Termasuk penurunan yang membuat `devices_used >
  seats_total` (masuk baca-saja; perangkat tetap aman; tombol retire tetap tersedia).
- A7. Reminder dijalankan di MDM; bila beberapa ambang terlewat saat MDM mati, hanya ambang terkecil yang
  dikirim. Kanal Email/Telegram memakai konfigurasi tujuan yang sudah ada. Tenggat 60/30/14/7/1 + H-0 tetap
  sesuai keputusan; tidak ada frekuensi tambahan.
- A8. Konversi ke v3 terjadi pada check-in ber-kapabilitas pertama (otomatis, tanpa konfirmasi operator
  karena tidak ada operator di jalur itu) atau pada aksi operator pertama untuk instalasi ber-`supports_v3`
  yang artefaknya masih v2. Lisensi v2 yang `expires_at <= now` (termasuk yang masih dalam tenggang) menjadi
  paket `base` ber-`expires_at` sama → langsung `expired` di v3; tidak ada retensi grace, tidak ada set v3
  berstatus aktif. Pengumuman wajib: notice di kartu/banner MDM (`conversion_notice`), kolom
  `grace_forfeited_until` di LS, audit `license.convert_v3`, alert `license.v2_grace_forfeited` sekali ke
  penerima berwenang, dan catatan upgrade di panduan rilis 0.3.0. Konversi otomatis tidak bisa ditunda atau
  ditolak oleh admin MDM (administrator dapat memilih menunda upgrade biner 0.3.0 atau memperpanjang v2 lebih
  dulu; itu keputusan operasional yang didokumentasikan, bukan opsi di dalam aplikasi).
- A9. Pratinjau dampak (`license-plan`) adalah perhitungan murni server yang sama dengan eksekusi; eksekusi
  memvalidasi ulang dalam transaksi dan menolak 409 `plan_changed` bila pratinjau basi.

### 9.5 Pertanyaan lain
Tidak ada pertanyaan terbuka tersisa dari #1–#7 maupun revisi 4.
