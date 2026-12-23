# Panduan Operasional Lisensi (0.3.0)

Runbook ringkas untuk operator **License Server (LS)** dan administrator **Cendoryx MDM** setelah perbaikan integrasi pada `0.3.0`.

> **Catatan keamanan:** Jangan pernah membagikan frasa sandi Paket Pemulihan, kunci privat otoritas, atau berkas lisensi secara terbuka. Verifikasi selalu *fingerprint* otoritas (SHA-256) melalui kanal terpisah yang tepercaya.

---

## Ringkasan Mekanisme Sinkronisasi

- **Check-in otomatis MDM ke LS:**
  - Status aktif/normal: setiap **24 jam**.
  - Status **Menunggu lisensi** atau **Dicabut (void)**: otomatis mencoba ulang setiap **15 menit**, serta langsung memicu check-in saat halaman Pengaturan Lisensi dibuka bila percobaan terakhir sudah lewat **1 menit**.
  - Status tidak terjangkau (*unreachable*) / ditolak: mencoba ulang setiap **1 jam**.
- **Check-in manual:** Tombol **Periksa sekarang** di kartu Lisensi MDM (jeda minimum antar-klik 10 detik).
- **Masa tenggang (Grace Period):** **14 hari** setelah tanggal kedaluwarsa. Selama masa tenggang, tulis/kelola MDM masih berjalan; lewat 14 hari, MDM masuk mode **hanya-baca** (perangkat yang sudah terdaftar tetap sinkron, tetapi perubahan kebijakan/penambahan perangkat ditolak sampai lisensi diperpanjang).
- **Aturan lantai penggantian (*replacement floor*):** MDM menolak berkas lisensi yang `issued_at`-nya lebih lama daripada lisensi yang sedang terpasang, dan setelah **Void** hanya menerima lisensi baru yang diterbitkan **setelah** waktu pencabutan/check-in terakhir.

---

## Runbook: Kondisi → Artinya → Yang Dilakukan

| Kondisi yang Terlihat | Artinya | Yang Harus Dilakukan |
| --- | --- | --- |
| **Void (Dicabut):** MDM menampilkan status **Lisensi dicabut** / pill **Dicabut**, mutasi MDM mengembalikan hanya-baca (`403`), atau LS menampilkan status **Dicabut** + banner *Void*. | Operator LS mencabut (*void*) lisensi terbaru/aktif (memerlukan alasan + *step-up* kata sandi & TOTP). Pada v3, LS menerbitkan set kosong bernomor urut `sequence+1` (`reason: "revoke"`). Perangkat terdaftar tetap sinkron, tetapi penambahan perangkat & perubahan manajemen diblokir. Pencabutan **tidak dapat dibatalkan**; mencabut lisensi lama di riwayat tidak mengubah set aktif. | **Opsi tercepat (pemulihan otomatis):**<br>1. Di LS, buka halaman pelanggan terkait → klik **Terbitkan Lisensi** untuk instalasi yang sama → pilih **Baru**.<br>2. MDM akan pulih **otomatis** pada check-in berikutnya (≤ 15 menit, atau ≤ 1 menit saat kartu Lisensi dibuka), atau klik **Periksa sekarang** di MDM.<br>**Catatan:** Status **Dicabut** bertahan pada check-in MDM lama maupun v3 sampai paket/lisensi baru diterbitkan. Membuat kode registrasi baru dan memakai **Hubungkan ulang** diperbolehkan selama pelanggan & kunci sama, tetapi tidak menghapus status **Dicabut**. |
| **Pasang ulang MDM / Server MDM baru** | Biner MDM dipasang ulang pada mesin baru atau dengan data direktori/kunci identitas (`m1`) baru. | 1. Jika kode registrasi lama sudah dipakai (`code_used`), buat kode registrasi baru di LS (**Pelanggan → Buat kode registrasi**).<br>2. Jika `instance_id` tetap sama namun pasangan kunci identitas (`m1`) berubah atau pindah pelanggan, **Owner** di LS harus melakukan **Rekey** (memerlukan konfirmasi kata sandi + TOTP) pada detail instalasi sebelum MDM dapat check-in.<br>3. Terbitkan lisensi baru untuk instalasi tersebut jika belum ada lisensi aktif yang sesuai dengan kunci baru. |
| **Kunci tidak cocok (*untrusted_authority* / *key_mismatch*)** | **Kasus A (`untrusted_authority` / *Kunci otoritas tidak dipercaya*):** Biner MDM membawa kunci publik otoritas (`k1`) yang berbeda dengan LS tujuan (mis. biner salah atau LS dipasang ulang tanpa *Recovery Pack*).<br>**Kasus B (`key_mismatch` / Rekey required):** Kunci identitas MDM (`m1`) berbeda dari yang tercatat di LS untuk `instance_id` tersebut. | **Kasus A:** Pastikan memakai paket/biner Cendoryx resmi yang dibangun dengan kunci publik otoritas yang cocok, ATAU pulihkan LS dari DB backup + **Paket Pemulihan** yang sesuai (`restore-recovery-pack`).<br>**Kasus B:** Owner LS melakukan **Rekey** pada halaman instalasi di LS (input kata sandi + TOTP, pilih pelanggan tujuan + konfirmasi *fingerprint* kunci baru MDM), lalu klik **Periksa sekarang** di MDM. |
| **Kedaluwarsa (`kedaluwarsa` / Masa tenggang)** | Tanggal `expires_at` telah lewat. Dalam **≤ 14 hari** statusnya **Masa tenggang**; lewat **14 hari** statusnya **Kedaluwarsa** dan MDM masuk mode **hanya-baca** (di LS, status & penyaluran tercatat `kedaluwarsa`). | 1. Di LS, buka wizard **Terbitkan Lisensi** → pilih **Perpanjang** (atau terbitkan lisensi reguler baru; tidak bisa memakai **Trial** lagi karena Trial hanya sekali per instalasi tanpa lisensi).<br>2. Klik **Periksa sekarang** di MDM (atau tunggu check-in otomatis).<br>3. Mode hanya-baca otomatis terangkat segera setelah lisensi baru diverifikasi. |
| **Restore / Pemulihan DB License Server** | DB LS dipulihkan (mis. migrasi server atau pemulihan bencana) dengan DB dump + Paket Pemulihan terenkripsi. | 1. Jalankan `restore-recovery-pack` dengan `CENDORYX_RECOVERY_PASSPHRASE` sebelum menjalankan layanan LS.<br>2. **Kunci sama (`k1` tetap sama):** MDM yang sudah terhubung akan tetap mempercayai LS dan lanjut check-in otomatis tanpa perlu registrasi ulang.<br>3. **LS dipasang ulang dengan kunci baru (`k1` berbeda tanpa restore pack):** MDM akan menolak dengan pesan otoritas tidak dipercaya (*untrusted authority*); jangan gunakan LS kunci baru untuk instalasi lama tanpa pembaruan biner MDM. |
| **Rekey (Rotasi kunci identitas MDM / pindah pelanggan)** | Diperlukan saat `m1` MDM hilang/dibuat ulang atau instalasi perlu dipindah ke pelanggan lain pada LS yang sama. | 1. Di sisi MDM, hubungkan/daftarkan untuk mendapatkan identitas & *fingerprint* baru, atau baca *fingerprint* pada kartu Lisensi MDM.<br>2. Di LS, login sebagai **Owner** → buka detail instalasi → **Rekey** → pilih pelanggan target, pastikan kunci/kode valid, dan konfirmasi dengan **kata sandi + TOTP**.<br>3. Lisensi lama yang diikat ke *fingerprint* lama tidak berlaku bagi `m1` baru; terbitkan lisensi baru untuk instalasi tersebut dan klik **Periksa sekarang** di MDM. |
| **Jaringan terputus / Mode Offline** | MDM tidak dapat menjangkau LS (`unreachable`, mencoba tiap 1 jam) atau lingkungan air-gapped. | 1. Bila gangguan jaringan sementara: perbaiki jaringan/TLS ke LS; lisensi aktif tetap valid di MDM sampai kedaluwarsa (tanpa masa tenggang untuk v3; masa tenggang 14 hari hanya untuk v2).<br>2. Bila permanen offline: di MDM buka **Mode offline…** → **Unduh permintaan** → di LS unggah berkas permintaan pada tab **Aktivasi Offline** (mewajibkan **kata sandi + TOTP** operator dan centang **konfirmasi penurunan** bila menurunkan seat/edisi atau saat ganti term) → unduh berkas `.json` lisensi bertanda tangan → impor ke MDM (centang konfirmasi pindah ke mode offline jika sebelumnya terhubung ke LS online). |

---

## Lisensi bertumpuk di 0.3.0 (format v3)

Pada 0.3.0 satu instalasi memegang satu **set** bertanda tangan bernomor urut berisi beberapa **paket**
(`base`, tambahan `seats`, `edition`, dan `trial` sebelum ada lisensi lain). Detail keputusan ada di ADR 0066.

| Hal | Aturan v3 |
|---|---|
| Seat total dan edisi | Dihitung dari paket yang masih berlaku; paket `seats` menambah seat dan mewarisi edisi dasar |
| Tambah seat / edisi | Wizard **Terbitkan Lisensi** -> tambah paket; butuh paket `base` aktif |
| Perpanjang | Pilih paket, tambah bulan; boleh sekaligus ubah seat/edisi. Penurunan menampilkan pratinjau dampak dan perlu konfirmasi operator |
| Void | Per paket (alasan + kata sandi + TOTP). Berlaku langsung saat MDM menerima set baru |
| **Masa tenggang** | **Tidak ada untuk paket v3.** Paket lewat `expires_at` langsung tidak dihitung; bila `base` habis, state `expired` dan dashboard hanya-baca |
| Kelebihan perangkat | Perangkat > seat total: dashboard hanya-baca (hapus perangkat tetap boleh) sampai seat ditambah atau perangkat dipensiunkan |
| Pengingat | Banner 60/30/14/7/1 hari dan saat kedaluwarsa, plus notifikasi ke penerima berwenang; renew sebelum tanggal berakhir |
| Check-in | Jadwal sama seperti di atas; **Periksa sekarang** mengambil set terbaru |

Masa tenggang 14 hari di atas **hanya berlaku untuk lisensi v2 (MDM < 0.3.0)**. Saat MDM naik ke 0.3.0,
lisensi v2 dikonversi langsung ke v3 dan sisa tenggang hangus; baca
[../40-Update/Migrasi-Lisensi-0.3.0.md](../40-Update/Migrasi-Lisensi-0.3.0.md) sebelum memperbarui.

Pada runbook di atas, baris **Kedaluwarsa** untuk MDM 0.3.0 berarti: tidak ada fase *Masa tenggang*;
langkah pemulihannya sama (Perpanjang paket `base` di License Server, lalu **Periksa sekarang**).
Paket yang sudah lewat boleh diperpanjang dan masa berlaku baru dihitung dari sekarang.

MDM lama (< 0.3.0) pada License Server 0.3.0 hanya menerima **satu paket** (v2); License Server menolak
menambah paket kedua untuk instalasi itu (`legacy_mdm_single_package`).

## Dokumen Terkait

- [Alur Lisensi Lengkap](Alur-Lisensi-Lengkap.md)
- [Memahami Kunci & Paket Pemulihan](Memahami-Kunci.md)
- [Rollback dan Pemulihan](91-Rollback-dan-Pemulihan.md)
- [Masalah Umum](90-Masalah-Umum.md)
