# Migrasi lisensi 0.2.9 ke 0.3.0: baca sebelum memperbarui

- **Apakah saya perlu dokumen ini?** **Wajib** dibaca operator License Server dan administrator MDM sebelum menaikkan instalasi **0.2.9** ke **0.3.0** (berlaku untuk Windows MSI, Linux, Docker, maupun pembaruan dari dashboard).
- **Cadangan wajib:** Simpan **Paket Pemulihan Terenkripsi** License Server secara *offline* beserta frasa sandinya, serta buat cadangan database/data License Server dan MDM sebelum pembaruan.
- **Berapa layanan yang berhenti:** Dokumen ini tidak menjalankan pembaruan sendiri; jumlah layanan yang berhenti mengikuti dokumen installer yang Anda gunakan (`60`, `61`, `62`, atau `63`).
- **Titik di mana masih bisa mundur:** Sebelum MDM 0.3.0 melakukan *check-in* pertama ke License Server 0.3.0, lisensi masih berada di format **v2**. Setelah konversi ke **v3** terjadi, kembali bersih ke 0.2.9 memerlukan *restore* cadangan pra-update di **kedua sisi** (License Server dan MDM); lihat bagian 6.

## 1. Apa yang berubah dari v2 ke v3

- **Format lama (v2):** satu berkas lisensi per instalasi dengan masa tenggang **14 hari** setelah tanggal berakhir (`expires_at`).
- **Format baru (v3 — lisensi bertumpuk):** satu **set** bertanda tangan bernomor urut berisi beberapa **paket**:
  - `base`: paket dasar utama.
  - `seats`: paket tambahan kuota perangkat.
  - `edition`: paket peningkatan edisi (dipilih edisi tertinggi di antara paket `base` dan `edition` yang aktif).
  - `trial`: paket uji coba (hanya untuk instalasi yang belum pernah berlisensi).
- **Aturan v3 tidak memiliki masa tenggang.** Paket berjangka (bulanan, tahunan, atau `trial`) dihitung hanya sampai tanggal berakhir (`expires_at`). Begitu lewat satu detik pun, paket itu langsung berhenti dihitung. Sebagai gantinya, MDM dan License Server menampilkan pengingat pada **60, 30, 14, 7, dan 1 hari** sebelum kedaluwarsa serta saat kedaluwarsa.
- **Kelebihan perangkat dibanding *seat*:** di v2 hanya peringatan; di v3, dashboard berubah menjadi **hanya-baca** sampai jumlah perangkat dikurangi (hapus/pensiun perangkat tetap diizinkan) atau paket `seats` ditambah.

## 2. Contoh perhitungan *seat* sederhana

Bayangkan sebuah kantor memiliki dua paket di dalam satu set lisensi v3:
1. Paket dasar (`base`): **10 seat**, berlaku sampai **31 Desember 2026**.
2. Paket tambahan (`seats`): **5 seat**, berlaku sampai **30 Juni 2026**.

| Tanggal | Paket yang masih dihitung | Total seat aktif | Jika terdaftar **10** perangkat | Jika terdaftar **12** perangkat |
|---|---|---|---|---|
| 1 Juni 2026 | `base` (10) + `seats` (5) | **15 seat** | Normal (masih ada sisa 5) | Normal (masih ada sisa 3) |
| 1 Juli 2026 (paket tambahan lewat tanggal) | `base` (10) saja | **10 seat** | Pas **10 = 10**: dashboard **masih bisa ditulis**, tetapi pendaftaran perangkat ke-11 ditolak | **Kelebihan kapasitas (12 > 10)**: dashboard **hanya-baca** sampai 2 perangkat dipensiunkan atau ditambah paket `seats` minimal 2 seat |
| 1 Januari 2027 (paket dasar lewat tanggal) | Tidak ada | **0 seat** | Status **`expired`**, dashboard **hanya-baca** (tanpa masa tenggang 14 hari) | Status **`expired`**, dashboard **hanya-baca** (tanpa masa tenggang 14 hari) |

Catatan penting: perangkat yang sudah terdaftar tetap berjalan normal walau dashboard berstatus hanya-baca; yang dikunci adalah perubahan konfigurasi dan pendaftaran perangkat baru.

## 3. Dampak masa tenggang v2 saat naik ke 0.3.0

**Konversi v2 ke v3 terjadi otomatis pada *check-in* pertama MDM 0.3.0 ke License Server 0.3.0.** Sisa masa tenggang 14 hari pada lisensi v2 **langsung hangus** dan tidak dapat ditunda dari dalam dashboard.

| Kondisi lisensi v2 saat *check-in* pertama MDM 0.3.0 | Hasil setelah konversi ke v3 |
|---|---|
| Masih berlaku (`expires_at` di masa depan) | Menjadi v3 **`valid`** dengan jumlah *seat* dan edisi yang sama; tidak ada pemberitahuan konversi. |
| Sudah lewat `expires_at`, tetapi masih dalam masa tenggang 14 hari | Langsung menjadi v3 **`expired`**, dashboard hanya-baca, kartu menampilkan pemberitahuan konversi, dan License Server mencatat audit serta peringatan hangusnya masa tenggang. |
| Sudah lewat masa tenggang 14 hari | Tetap **`expired`** (tidak ada sisa tenggang yang hangus), disertai pemberitahuan konversi. |

### Langkah wajib sebelum menaikkan MDM

1. Di License Server 0.2.9, buka menu **Lisensi** atau detail pelanggan, lalu cari instalasi berstatus **Masa tenggang**.
2. Di MDM 0.2.9, periksa kartu **Pengaturan → Lisensi** atau `GET /v1/license` (cari `state: "grace"`).
3. Untuk instalasi yang sudah lewat `expires_at` atau jatuh tempo dalam beberapa hari ke depan, pilih salah satu:
   - **(a) Disarankan:** perpanjang lisensi v2 di License Server **sebelum** memperbarui MDM. Pastikan MDM sudah menerimanya lewat *check-in* atau tombol **Periksa sekarang**, baru naikkan MDM.
   - **(b)** Tunda pembaruan MDM instalasi tersebut sampai masa tenggang v2 selesai sepenuhnya.
   - **(c)** Terima status `expired` sesaat setelah pembaruan, lalu **Perpanjang paket `base`** di License Server 0.3.0; masa berlaku baru dihitung dari saat perpanjangan dan MDM pulih pada *check-in* berikutnya.
4. Kabari administrator instansi sebelum jadwal pembaruan.

## 4. Urutan wajib dan tabel kompatibilitas

Urutan wajib selalu sama: **License Server dulu ke 0.3.0, baru MDM ke 0.3.0.**

| Versi MDM \ Versi License Server | License Server 0.2.9 | License Server 0.3.0 |
|---|---|---|
| **MDM 0.2.9** | Format v2 seperti biasa | License Server mengirim **v2** satu paket. Penambahan paket kedua ditolak. Perpanjangan tetap berjalan normal. |
| **MDM 0.3.0** | Tetap v2 lama (masa tenggang 14 hari tetap berlaku, belum dikonversi) | **Konversi otomatis ke v3** pada *check-in* pertama (lihat bagian 3). |

Aktivasi pertama memakai kode aktivasi selalu menerbitkan v2 satu paket; set v3 pertama dikirim pada *check-in* berikutnya. MDM yang sudah berlisensi v3 menolak kode aktivasi tanpa menghabiskannya. Setelah memperbarui MDM, klik **Pengaturan → Lisensi → Periksa sekarang** (jeda minimum 10 detik) agar tidak perlu menunggu jadwal otomatis hingga 24 jam.

## 5. Verifikasi setelah pembaruan

1. **License Server:** `/readyz` siap, versi `0.3.0` (dari `/v1/version` pada Windows/Linux atau log awal `version=0.3.0` pada Docker), sidik jari kunci otoritas `k1` tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`, dan migrasi `0015` sudah terpasang (instalasi yang sudah dicabut tidak dihidupkan kembali).
2. **MDM:** migrasi `0067` dan `0068` terpasang; `GET /v1/license` menampilkan `format_version: 3`, `set_sequence >= 1`, serta jumlah *seat*, edisi, dan `state` sesuai bagian 3.
3. **Status penyaluran:** detail instalasi di License Server menampilkan **Terpasang di MDM**.
4. **Tutup pemberitahuan:** bila muncul notice konversi di kartu MDM, menutupnya hanya menyembunyikan pesan dan tidak mengubah hak lisensi.

## 6. Operasi harian di 0.3.0

- **Tambah *seat*:** terbitkan paket `seats` baru (memerlukan paket `base` yang masih aktif).
- **Perpanjang:** pilih paket tertentu lalu tambahkan masa berlaku.
- **Void / cabut lisensi:** jika yang dicabut adalah set aktif terbaru, License Server menerbitkan set kosong bernomor urut berikutnya (`sequence+1`, `reason: "revoke"`). **Void paket `base` terakhir membuat MDM kehilangan hak (`state: expired`, dashboard hanya-baca).** Status **Dicabut** (`revoked`) bertahan pada *check-in* MDM lama maupun baru sampai operator menerbitkan paket baru. Mencabut baris riwayat lama hanya menandai baris tersebut tanpa mengubah set aktif.
- **Tanda tangan *offline*:** penandatanganan berkas permintaan *offline* di License Server kini meminta **kata sandi dan kode TOTP** operator, serta centang konfirmasi penurunan bila *seat* atau edisi turun. Parameter divalidasi lebih dulu agar kesalahan isian tidak menghabiskan kode TOTP. Permintaan dari MDM 0.3.0 ke atas selalu menghasilkan format v3, termasuk untuk server yang belum dikenal License Server; MDM yang lebih lama mendapat v2.

## 7. Batas rollback dari 0.3.0 ke 0.2.9

- Migrasi database 0.3.0 (`0015` di License Server, `0067` dan `0068` di MDM) bersifat menambah saja (*expand-only*), dan perintah `restore` selalu menjalankan ulang migrasi milik program yang sedang terpasang. **Catat nama persis berkas cadangan yang dibuat sebelum naik ke 0.3.0 terlebih dahulu** (memasang ulang 0.2.9 dapat membuat *snapshot* baru berisi data 0.3.0 — jangan memilih yang "terbaru"). Pemulihan bersih ke 0.2.9 memerlukan **pemasangan ulang program 0.2.9 terlebih dahulu tanpa `PURGE`/`--purge` (khusus License Server Windows wajib *uninstall* dulu karena MSI menolak *downgrade*; MDM Windows boleh langsung), baru *restore* memakai cadangan pra-update tersebut di kedua sisi** (MDM **dan** License Server); memulihkan satu sisi saja tidak mengembalikan sisi lainnya. Langkah *rollback* 0.3.0 ke 0.2.9 ini **belum diuji di mesin nyata**.
- **Biner MDM 0.2.9 di atas instalasi yang sudah v3:** MDM lama tidak memahami format set v3. Jika terdapat lebih dari satu paket aktif, License Server tidak mengirim lisensi dan menandai `legacy_mdm_on_v3`, sehingga MDM lama berstatus `invalid` (hanya-baca).
- **Jalur mundur sementara bila terpaksa memakai MDM 0.2.9:** di License Server, **void semua paket kecuali paket `base`**. Pada *check-in* berikutnya, MDM lama menerima format v2 dari paket `base` dan kembali `valid` dengan jumlah *seat* paket `base` (seluruh paket tambahan hilang). Jika MDM nantinya dinaikkan lagi ke v3, konversi ulang tetap memakai identitas asli paket `base`.
- MDM 0.3.0 yang sudah memasang set v3 menolak turun ke v2; untuk kembali ke 0.2.9 Anda harus mengganti biner ke 0.2.9 seperti di atas.
- Sisa masa tenggang v2 yang hangus tidak kembali karena rollback. Kunci otoritas `k1` tetap sama; jangan pernah menghapus bersih (*wipe*/*purge*) License Server atau MDM.

Catatan status uji: perilaku konversi dan pencabutan di atas diuji lewat biner 0.2.9 dan 0.3.0 serta pengujian kode otomatis. Alur kedaluwarsa berjalan waktu nyata pada biner produksi, *restore* cadangan MDM ditambah biner 0.2.9 setelah License Server sempat memegang set v3, serta pembaruan melalui installer di mesin nyata/VM belum diuji langsung.
