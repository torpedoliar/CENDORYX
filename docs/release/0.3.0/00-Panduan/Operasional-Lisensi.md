# Panduan operasional lisensi (0.3.0)

Panduan ini disusun untuk operator **License Server (LS)** dan administrator **Cendoryx MDM** dalam menangani kegiatan lisensi sehari-hari pada rilis 0.3.0. Anda akan menemukan jadwal sinkronisasi otomatis, cara menangani pencabutan lisensi, pemasangan ulang, pemulihan database, serta aturan lisensi bertumpuk (*v3*).

Peringatan keamanan: jangan pernah membagikan frasa sandi Paket Pemulihan, kunci privat otoritas, atau berkas lisensi secara terbuka. Selalu periksa sidik jari (*fingerprint*) otoritas SHA-256 melalui jalur komunikasi terpisah yang terpercaya (bukan email biasa).

## 1. Jadwal sinkronisasi dan aturan dasar

- **Pemeriksaan otomatis (*check-in*) dari MDM ke LS:**
  - Status aktif atau normal: setiap **24 jam**.
  - Status **Menunggu lisensi** atau **Dicabut (void)**: mencoba ulang setiap **15 menit**. Membuka halaman **Pengaturan**, lalu **Lisensi** di MDM juga langsung memicu *check-in* jika percobaan terakhir sudah lewat **1 menit**.
  - Status tidak terjangkau (`unreachable`) atau ditolak: mencoba ulang setiap **1 jam**.
- **Pemeriksaan manual:** klik tombol **Periksa sekarang** di kartu **Lisensi** pada dashboard MDM (dibatasi jeda minimal 10 detik antar-klik).
- **Masa tenggang (*grace period*):**
  - Hanya berlaku untuk **lisensi v2 (MDM sebelum 0.3.0, atau MDM 0.3.0 yang masih terhubung ke License Server 0.2.9)** selama **14 hari** setelah tanggal kedaluwarsa (`expires_at`). Selama masa tenggang, pengaturan MDM masih berjalan; setelah 14 hari, MDM berubah menjadi **hanya-baca**.
  - **Tidak ada masa tenggang untuk paket v3 (MDM 0.3.0).** Begitu paket melewati `expires_at`, paket langsung tidak dihitung.
- **Aturan waktu penerbitan (*replacement floor*):** MDM menolak berkas lisensi yang nilai `issued_at`-nya lebih lama daripada lisensi yang sedang terpasang. Setelah **Void**, MDM hanya menerima lisensi baru yang diterbitkan setelah waktu pencabutan atau *check-in* terakhir.

## 2. Prosedur penanganan berdasarkan kondisi

### A. Lisensi dicabut (Void)

Gejala: dashboard MDM menampilkan status **Dicabut**, perubahan pengaturan ditolak dengan status hanya-baca (`403`), atau LS menampilkan status **Dicabut** beserta peringatan *Void*.

Artinya: operator LS telah mencabut lisensi terbaru atau aktif (dengan alasan, kata sandi, dan kode TOTP). Pada format v3, LS menerbitkan set kosong bernomor urut `sequence+1` (`reason: "revoke"`). Perangkat yang sudah terdaftar tetap sinkron, tetapi penambahan perangkat dan perubahan pengaturan diblokir. **Pencabutan bersifat permanen dan tidak dapat dibatalkan.** Mencabut lisensi lama di riwayat tidak mengubah set aktif.

Langkah pemulihan tercepat:
1. Di LS, buka halaman pelanggan terkait, klik **Terbitkan Lisensi** untuk instalasi yang sama, lalu pilih jenis **Baru**.
2. MDM akan pulih otomatis pada *check-in* berikutnya (paling lama 15 menit, atau 1 menit saat halaman **Lisensi** dibuka), atau Anda dapat langsung mengklik **Periksa sekarang** di MDM.

Catatan: status **Dicabut** bertahan pada *check-in* MDM lama maupun v3 sampai paket atau lisensi baru diterbitkan. Membuat kode registrasi baru dan memakai **Hubungkan ulang** diperbolehkan selama pelanggan dan kuncinya sama, tetapi tidak menghapus status **Dicabut**.

### B. Pasang ulang MDM atau pindah ke server MDM baru

Artinya: program MDM dipasang ulang pada mesin baru atau dengan folder data dan kunci identitas MDM yang baru.

Langkah:
1. Jika kode registrasi lama sudah terpakai (`code_used`), buat kode registrasi baru di LS (menu **Pelanggan**, buka detail pelanggan, tab **Kode**, lalu **Buat Kode Registrasi**).
2. Jika `instance_id` tetap sama tetapi kunci identitas MDM berubah atau instalasi dipindahkan ke pelanggan lain, akun **Owner** di LS harus melakukan **Rekey** pada halaman detail instalasi (mengisi kata sandi dan kode TOTP) sebelum MDM dapat melakukan *check-in*.
3. Terbitkan lisensi baru untuk instalasi tersebut jika belum ada lisensi aktif yang sesuai dengan kunci baru.

### C. Kunci tidak cocok (`untrusted_authority` atau `key_mismatch`)

Ada dua kemungkinan berbeda:
- **Kasus A (`untrusted_authority`, kunci otoritas tidak dipercaya):** biner MDM membawa kunci publik otoritas `k1` yang berbeda dari LS tujuan (misalnya biner salah, atau LS dipasang ulang tanpa Paket Pemulihan). Pastikan memakai paket Cendoryx resmi yang sesuai dengan kunci publik otoritas tersebut, atau pulihkan LS dari cadangan database ditambah **Paket Pemulihan** yang benar (`restore-recovery-pack`).
- **Kasus B (`key_mismatch`, butuh *rekey*):** kunci identitas MDM berbeda dari yang tercatat di LS untuk `instance_id` tersebut. Akun **Owner** di LS melakukan **Rekey** pada halaman instalasi (masukkan kata sandi, kode TOTP, pilih pelanggan tujuan, dan cocokkan *fingerprint* kunci baru MDM), lalu klik **Periksa sekarang** di MDM.

### D. Lisensi kedaluwarsa (`kedaluwarsa`)

Artinya: tanggal `expires_at` telah lewat. Pada MDM sebelum 0.3.0 (v2), ada masa tenggang 14 hari sebelum berubah menjadi hanya-baca. Pada MDM 0.3.0 (v3), tidak ada fase masa tenggang sehingga paket `base` yang lewat langsung mengubah MDM menjadi mode **hanya-baca** (`expired`).

Langkah:
1. Di LS, buka wizard **Terbitkan Lisensi**, pilih instalasi tersebut, lalu pilih **Perpanjang** (untuk paket `base` pada v3, atau terbitkan lisensi reguler baru). Anda tidak dapat memakai **Trial** lagi karena Trial hanya berlaku satu kali per instalasi yang belum pernah berlisensi.
2. Paket yang sudah kedaluwarsa tetap boleh diperpanjang dan masa berlaku barunya dihitung mulai saat itu.
3. Di MDM, klik **Periksa sekarang** (atau tunggu *check-in* otomatis). Mode hanya-baca langsung terbuka setelah lisensi baru lolos verifikasi.

### E. Memulihkan database License Server (DR)

Artinya: database LS dipulihkan saat migrasi server atau pemulihan bencana memakai salinan database (*DB dump*) dan Paket Pemulihan Terenkripsi.

Langkah:
1. Jalankan perintah `restore-recovery-pack` dengan variabel lingkungan `CENDORYX_RECOVERY_PASSPHRASE` sebelum menyalakan layanan LS.
2. Jika kunci otoritas `k1` tetap sama, seluruh MDM yang sudah terhubung tetap mempercayai LS dan lanjut melakukan *check-in* otomatis tanpa registrasi ulang.
3. Jika LS dipasang ulang dengan kunci baru (`k1` berbeda tanpa Paket Pemulihan), MDM akan menolak dengan pesan otoritas tidak dipercaya (*untrusted authority*). Jangan memakai LS berkunci baru untuk instalasi lama tanpa membangun ulang biner MDM.
4. MDM yang **tidak bisa online** tetap dapat diberi lisensi lewat file permintaan offline (bagian G). Pastikan jam server LS benar, isi formulir, klik **Periksa isian**, lalu baca kalimat pertama di layar:
   - **"Server ini BELUM tercatat"** (biasanya database kosong): isi **total** *seat* semua paket dan edisi tertinggi yang berhak dimiliki pelanggan. File baru menggantikan semua paket di MDM.
   - **"Server ini sudah tercatat"** (biasanya database dari cadangan lama): **jangan isi total**. Isi *seat* **paket dasar** saja (total kontrak dikurangi tambahan yang tercantum). Bulan yang diisi **ditambahkan** ke sisa masa paket dasar. Contoh: dasar 40 + tambahan 10, isi 40 menghasilkan 50; isi 60 menghasilkan 70 (berlebih). Bila MDM punya paket yang tidak tercantum di layar, terbitkan ulang paket itu dulu sebelum menandatangani.
   - Cocokkan **Setelah ditandatangani** dengan kontrak sebelum klik **Tanda tangani file**. Bila pelanggan tidak butuh perubahan, jangan tanda tangani apa pun: lisensi yang terpasang tetap berlaku.

### F. Rekey (mengganti kunci identitas MDM atau pindah pelanggan)

Gunakan saat kunci identitas MDM hilang atau dibuat ulang, atau saat instalasi perlu dipindahkan ke pelanggan lain di LS yang sama.

Langkah:
1. Di MDM, hubungkan atau daftarkan ulang untuk memperoleh identitas serta *fingerprint* baru, atau baca *fingerprint* pada kartu **Lisensi** di dashboard MDM.
2. Di LS, masuk sebagai **Owner**, buka detail instalasi, lalu pilih **Rekey**. Pilih pelanggan target, pastikan kunci atau kode valid, dan konfirmasi dengan **kata sandi** serta **kode TOTP**.
3. Lisensi lama yang terikat pada *fingerprint* lama tidak berlaku bagi kunci identitas baru. Terbitkan lisensi baru untuk instalasi tersebut, lalu klik **Periksa sekarang** di MDM.

### G. Jaringan terputus atau mode offline

Artinya: MDM tidak dapat menjangkau LS (`unreachable`, mencoba ulang setiap 1 jam) atau server berada di jaringan terisolasi (*air-gapped*).

- **Jika gangguan jaringan sementara:** minta tim jaringan memperbaiki rute, DNS, atau sertifikat TLS ke LS. Lisensi aktif tetap valid di MDM sampai `expires_at` (tanpa masa tenggang untuk v3; masa tenggang 14 hari hanya untuk v2).
- **Jika permanen offline:**
  1. Di MDM, buka **Pengaturan**, lalu **Lisensi**, klik **Mode offline…**, lalu unduh berkas permintaan offline.
  2. Pindahkan berkas itu ke komputer yang bisa mengakses LS. Di LS, buka halaman **Aktivasi lewat kode atau file offline**, klik **File offline**, lalu unggah berkas permintaan tersebut.
  3. Klik **Periksa isian** dan baca ringkasannya (belum ada yang ditandatangani). Masukkan **kata sandi** dan **kode TOTP** operator, lalu klik **Tanda tangani file**. Centang **konfirmasi penurunan** jika lisensi baru menurunkan jumlah *seat*, edisi, atau saat mengganti periode.
  4. Unduh berkas `.json` lisensi bertanda tangan, lalu impor ke dashboard MDM. Jika MDM sebelumnya terhubung online ke LS, centang konfirmasi pindah ke mode offline.

## 3. Aturan lisensi bertumpuk di 0.3.0 (format v3)

Pada rilis 0.3.0, satu instalasi MDM memegang satu **set** lisensi bertanda tangan bernomor urut yang terdiri atas beberapa **paket** (`base`, tambahan `seats`, `edition`, serta `trial` sebelum ada lisensi lain).

| Hal | Aturan format v3 |
|---|---|
| Total *seat* dan edisi | Dihitung dari semua paket yang masih berlaku; paket `seats` menambah kuota dan mewarisi edisi dasar. |
| Tambah *seat* atau edisi | Melalui wizard **Terbitkan Lisensi** untuk menambah paket; mensyaratkan paket `base` aktif. |
| Perpanjang | Pilih paket lalu tambah durasi bulan; dapat sekaligus mengubah *seat* atau edisi. Penurunan menampilkan pratinjau dampak dan wajib dikonfirmasi operator. |
| Void | Dilakukan per paket (wajib alasan, kata sandi, dan kode TOTP). Berlaku segera saat MDM menerima set baru. |
| Masa tenggang | **Tidak ada untuk paket v3.** Paket yang melewati `expires_at` langsung tidak dihitung; jika `base` habis, status menjadi `expired` dan dashboard hanya-baca. |
| Kelebihan perangkat | Jika jumlah perangkat melebihi total *seat*, dashboard berubah menjadi hanya-baca (hapus perangkat tetap diizinkan) sampai *seat* ditambah atau perangkat dipensiunkan. |
| Pengingat | Peringatan muncul pada 60, 30, 14, 7, dan 1 hari sebelum habis serta saat kedaluwarsa, disertai notifikasi ke penerima berwenang. |
| Pemeriksaan (*check-in*) | Jadwal sama seperti bagian 1; tombol **Periksa sekarang** mengambil set terbaru. |

Saat MDM dinaikkan dari versi di bawah 0.3.0 ke 0.3.0, lisensi v2 dikonversi langsung ke v3 dan sisa masa tenggang 14 hari hangus. Baca `../40-Update/Migrasi-Lisensi-0.3.0.md` sebelum melakukan pembaruan.

MDM lama (di bawah 0.3.0) yang terhubung ke License Server 0.3.0 hanya dapat menerima **satu paket** (v2). License Server menolak penambahan paket kedua untuk instalasi lama tersebut (`legacy_mdm_single_package`).

## Dokumen terkait

- [Alur Lisensi Lengkap](Alur-Lisensi-Lengkap.md)
- [Memahami Kunci & Paket Pemulihan](Memahami-Kunci.md)
- [Rollback dan Pemulihan](91-Rollback-dan-Pemulihan.md)
- [Masalah Umum](90-Masalah-Umum.md)
