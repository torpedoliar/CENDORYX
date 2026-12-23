# Migrasi lisensi 0.2.9 -> 0.3.0: baca sebelum memperbarui

Berlaku untuk semua jenis installer (MSI, Linux, Docker, dashboard). Sumber keputusan: ADR 0066
(`docs/decisions/0066-lisensi-bertumpuk.md`). Di dokumen ini, tanda `[E2E]` berarti perilaku itu
dijalankan pada proses License Server dan MDM sungguhan dengan database sementara; `[Uji kode]` berarti
hanya dibuktikan oleh tes Go di dalam satu proses; `[Belum diuji]` berarti belum dijalankan sama sekali.

## 1. Apa yang berubah

- Lisensi lama (**v2**): satu berkas bertanda tangan per instalasi, dengan masa tenggang 14 hari setelah
  `expires_at`.
- Lisensi baru (**v3**): satu **set** bertanda tangan bernomor urut yang berisi beberapa **paket**
  (`base`, tambahan `seats`, `edition`; `trial` hanya bila belum ada lisensi). Seat total, edisi, dan
  masa berlaku dihitung dari paket yang masih berlaku. Operator bisa **menambah**, **memperpanjang**
  (boleh sekaligus mengubah seat/edisi, penurunan perlu konfirmasi), dan **void** satu paket.
- **Aturan v3 tidak punya masa tenggang.** Paket yang lewat `expires_at` langsung tidak dihitung. Bila
  yang habis adalah paket `base`, status menjadi `expired` dan dashboard MDM hanya-baca. Sebagai
  pengimbang, MDM dan License Server menampilkan pengingat 60/30/14/7/1 hari dan saat kedaluwarsa.
- Kelebihan perangkat di v3 (perangkat lebih banyak dari seat) membuat dashboard hanya-baca sampai
  perangkat dipensiunkan atau seat ditambah (hapus perangkat tetap diizinkan). Di v2 hanya peringatan.

## 2. Dampak masa tenggang yang sudah disetujui (penting)

**Konversi v2 -> v3 berlaku langsung pada check-in pertama MDM 0.3.0 ke License Server 0.3.0. Sisa
tenggang v2 hangus, dan tidak bisa ditunda atau ditolak dari dashboard.**

| Kondisi lisensi v2 saat check-in pertama MDM 0.3.0 | Hasil setelah konversi |
|---|---|
| Masih berlaku (`expires_at` di masa depan) | v3 `valid`, seat dan edisi sama, tidak ada notice. `[E2E]` |
| Sudah lewat `expires_at` tetapi masih dalam 14 hari | v3 **`expired`**, dashboard hanya-baca, kartu menampilkan notice konversi, License Server mencatat `grace_forfeited_until` dan audit `license.convert_v3`, alert `license.v2_grace_forfeited` ke penerima berwenang. `[Uji kode]` (T21) |
| Sudah lewat tenggang | Tetap `expired` (tidak ada yang hangus), notice konversi saja. `[Uji kode]` |

Tidak ada set v3 yang menyatakan lisensi aktif setelah `expires_at`.

### Sebelum memperbarui: periksa instalasi yang sedang dalam tenggang

1. Di License Server 0.2.9: menu **Lisensi** / detail pelanggan, cari instalasi berstatus **Masa tenggang**.
2. Di MDM 0.2.9: `GET /v1/license` (atau kartu **Pengaturan -> Lisensi**), perhatikan `state: "grace"`.
3. Untuk setiap instalasi yang `expires_at`-nya sudah lewat atau jatuh dalam beberapa hari ke depan,
   pilih salah satu:
   - **(a)** Perpanjang lisensi v2 di License Server **sebelum** memperbarui MDM. MDM menerimanya pada
     check-in berikutnya (otomatis, atau **Periksa sekarang**). Setelah itu aman diperbarui.
   - **(b)** Tunda pembaruan MDM instalasi itu sampai lisensi benar-benar `expired` di v2 (lewat
     tenggang). Tidak ada yang hangus karena memang sudah habis.
   - **(c)** Terima status `expired` setelah update, lalu **Perpanjang paket `base`** di License
     Server 0.3.0. Paket yang sudah lewat boleh diperpanjang; masa berlaku baru dihitung dari
     sekarang. MDM pulih pada check-in berikutnya (otomatis, atau **Periksa sekarang**).
4. Beritahu admin instansi sebelum jadwal update. Tidak ada opsi aplikasi untuk menunda konversi
   selain tidak menaikkan biner MDM.

Jendela risiko: instalasi yang `expires_at`-nya jatuh pada hari-hari update.

## 3. Urutan dan kompatibilitas

Urutan wajib: **License Server dulu, baru MDM** (sama seperti rilis sebelumnya).

| MDM \ License Server | LS 0.2.9 | LS 0.3.0 |
|---|---|---|
| MDM 0.2.9 | v2 seperti biasa | LS menerbitkan **v2** satu paket. Menambah paket kedua ditolak (`legacy_mdm_single_package`). Perpanjang tetap jalan dan diterima MDM lama. `[E2E]` |
| MDM 0.3.0 | v2 legacy, grace 14 hari tetap berlaku, tidak ada konversi | **Check-in pertama berkapabilitas langsung dikonversi ke v3** (lihat bagian 2). `[E2E]` |

Aktivasi pertama (kode aktivasi) selalu menghasilkan v2 satu paket; set v3 pertama datang lewat
check-in berikutnya. `[E2E]`

Untuk mempercepat setelah update MDM: **Pengaturan -> Lisensi -> Periksa sekarang** (jeda minimum 10
detik). Tanpa klik, check-in otomatis berjalan sesuai jadwal biasa (hingga 24 jam pada status normal).

## 4. Langkah verifikasi setelah update

1. License Server: `/readyz`, `/v1/version` = `0.3.0`, fingerprint otoritas `k1` tidak berubah, migrasi
   `0015_license_packages.sql` terpasang (backfill idempoten dari lisensi v2; instalasi tercabut tidak
   dihidupkan kembali). `[Uji kode]` (TestFaseDPGMigrationBackfillConcurrencyAndLifecycle, PostgreSQL nyata)
2. MDM: migrasi `0067_license_sets.sql` dan `0068_license_reminders.sql`; `GET /v1/license` menampilkan
   `format_version: 3`, `set_sequence >= 1`, `seats`, `edition`, `state` sesuai tabel bagian 2. `[E2E]`
3. Di License Server, detail instalasi menampilkan paket dan set terbaru; **Terpasang di MDM** muncul
   setelah MDM mengambil set.
4. Tutup notice konversi di MDM (`POST /v1/license/notice-ack`, tombol di kartu) bila ada. Ini hanya
   menyembunyikan notice; entitlement tidak berubah. `[E2E]` (endpoint menerima, 204)

## 5. Operasi harian di 0.3.0 (ringkas)

- **Tambah seat:** terbitkan paket `seats` (butuh paket `base` aktif). MDM mengagregasi seat setelah
  check-in. Contoh teruji: 10 + 5 = 15. `[E2E]`
- **Perpanjang:** pilih paket lalu tambah bulan; masa berlaku bertambah. `[E2E]`
- **Void paket / cabut lisensi:** langsung berlaku saat set diterima MDM; seat kembali ke jumlah semula. `[E2E]`
  Void paket `base` terakhir membuat MDM kehilangan hak (state `expired`). `[E2E]`
  Pada pencabutan (`RevokeLicense`) set v3 terbaru, License Server menerbitkan set kosong bernomor urut `sequence+1` (`reason: "revoke"`) dalam satu transaksi; status **Dicabut (`revoked`)** bertahan pada check-in MDM lama maupun v3 sampai operator menerbitkan paket baru. Mencabut lisensi lama di riwayat hanya menandainya tanpa mengubah set aktif.
- **Tanda tangan offline (`/v1/offline/sign`):** sejak perbaikan `ef28ea7`–`38ba22d`, penandatanganan permintaan offline di License Server dijalankan lewat satu transaksi/plan, mewajibkan **verifikasi kata sandi + TOTP** operator, dan meminta **konfirmasi penurunan (`acknowledge_downgrade`)** bila seat atau edisi diturunkan (termasuk saat mengganti term). Validasi parameter dilakukan sebelum step-up agar galat `400` tidak menghabiskan kode TOTP.
- **Kapasitas:** 5 perangkat dengan 3 seat membuat penulisan ditolak 403 dan `over_capacity: true`;
  menambah paket seat memulihkan penulisan setelah check-in. `[E2E]`
- **Pengingat:** paket sebulan memunculkan banner `expiring`; void memunculkan `voided`. `[E2E]`
- **Kedaluwarsa nyata** (waktu berjalan melewati `expires_at`) hanya diuji dalam satu proses dengan jam
  buatan (`TestFaseDAcceptanceMatrixLSAndMDMLifecycle`, matriks T1-T31). `[Uji kode]` Biner nyata
  tidak punya injeksi jam sehingga ini belum dijalankan di proses sungguhan. `[Belum diuji]`

## 6. Rollback lisensi: batas yang jujur

- Migrasi database 0.3.0 bersifat menambah (tabel/kolom baru) dan **tidak dibatalkan** oleh downgrade
  biner. Pemulihan sejati = **restore backup** yang dibuat sebelum update
  (`00-Panduan/91-Rollback-dan-Pemulihan.md`). Restore backup MDM mengembalikan data MDM, tetapi tidak
  mengembalikan keadaan di License Server; License Server perlu dipulihkan terpisah bila perlu.
- **Biner MDM 0.2.9 pada instalasi yang sudah v3:** MDM lama tidak bisa memverifikasi set v3. Bila
  instalasi punya lebih dari satu paket aktif, License Server tidak mengirim lisensi dan menandai
  `legacy_mdm_on_v3`; MDM lama berstatus `invalid` (hanya-baca). `[E2E]`
- **Jalur mundur yang teruji `[E2E]`:** di License Server, **void semua paket kecuali `base`**. Pada
  check-in berikutnya MDM lama (tanpa header kapabilitas), License Server menerbitkan **v2** dari paket
  `base` (khusus paket aktif ber-kind `base`, bukan `trial`); MDM lama kembali `valid` dengan seat paket itu. Konsekuensi: paket tambahan hilang. Jika MDM kembali check-in sebagai v3 setelah rollback v2, konversi ulang memakai `id` dan `issued_at` paket `base` aktif asli (`6ada36d`–`f15ac55`).
- MDM 0.3.0 yang sudah memasang set v3 menolak turun ke v2; kembali ke 0.2.9 berarti memasang ulang
  biner lama seperti di atas (bukan sekadar menerima v2 di MDM 0.3.0).
- Jalur "restore backup MDM lalu pakai MDM 0.2.9" setelah License Server 0.3.0 sempat memegang set v3
  **belum diuji end-to-end**. `[Belum diuji]`
- Kunci otoritas `k1` tidak berubah. Jangan wipe/Purge License Server atau MDM.

## 7. Ringkasan status uji dokumen ini

Lihat `Temuan-Update-0.3.0.md` untuk hasil uji nyata dan batasannya. Update 0.2.9 -> 0.3.0 pada
**mesin/VM nyata dengan installer MSI/tarball/Docker belum diuji**; yang diuji adalah biner License
Server dan MDM 0.2.9 dan 0.3.0 yang dijalankan langsung dengan PostgreSQL sementara.
