# Daftar agen Android (MDM Docker)

Panduan ini untuk petugas IT yang memegang langsung HP atau handheld Android yang akan didaftarkan ke server MDM Cendoryx. Hasil akhirnya: HP muncul di dashboard dan dikelola penuh oleh agen (*Device Owner*). Siapkan komputer dengan dashboard MDM, berkas APK, dan HP yang boleh direset pabrik.

## 1. Prasyarat

- Khusus **Docker**, di berkas `.env` port perangkat sudah dibuka: `CENDORYX_AGENT_BIND` dan `CENDORYX_AGENT_PORT` (bawaan `127.0.0.1:8443`). Bila HP harus langsung menghubungi server, ubah menjadi `CENDORYX_AGENT_BIND=0.0.0.0` (atau IP LAN server), batasi dengan firewall, lalu dari folder yang berisi `.env` dan `compose.prod.yml` jalankan `docker compose --env-file .env -f compose.prod.yml up -d api`. Alamat perangkat diisi di wizard atau di **Pengaturan**, **Server**, **Jaringan**; jangan menambahkan `CENDORYX_AGENT_PUBLIC_URL` atau `CENDORYX_AGENT_SPKI_PINS` di `.env` (lihat `30-Instalasi-MDM-Docker.md` bagian 3). APK tersimpan di volume `cendoryx_apk`.
- Berkas `cendoryx-agent-0.5.0.apk` (`versionCode MENUNGGU-UJI-050`) dari folder `01-INSTALLER/Agent/Android/`.
- HP dapat menjangkau server pada **port perangkat `8443`**, langsung atau lewat *reverse proxy* mode *passthrough* (meneruskan enkripsi apa adanya). Bila Anda tidak mengelola jaringan, minta tim jaringan membuka port itu.
- Alamat perangkat sudah diisi di **Pengaturan**, **Server**, **Jaringan**, dan bagian **Sertifikat** menampilkan **Pin di QR baru** (penanda sertifikat server yang dipakai HP).
- Lisensi punya jatah perangkat yang masih kosong, dan minimal satu grup sudah dibuat.
- HP memakai **Android 8 atau lebih baru**, sudah direset pabrik, dan belum ditambahi akun Google atau akun kerja.

Cara membuka dashboard: pakai Chrome atau Edge, buka alamat dashboard MDM Anda, lalu masuk dengan email dan kata sandi.

## 2. Tambah HP (4 langkah)

Buka **Perangkat**, lalu tekan **Tambah HP**.

### Langkah 1: Cek syarat

1. Biarkan **Android** terpilih pada **Jenis perangkat**.
2. Baca keempat baris: **Grup perangkat**, **Jatah perangkat**, **Alamat server dan sidik jari sertifikat**, dan **APK agent**. Tiap baris bertanda **Siap**, **Sebagian**, atau **Kurang**.
3. Bila **APK agent** kurang, tekan **Siapkan APK**. Anda dibawa ke **Pengaturan**, **Server**, **APK Agent**. Pilih `cendoryx-agent-0.5.0.apk` pada **File APK agent**, pilih penawaran pada **Tawarkan juga ke perangkat terdaftar** (**Ya, di kanal stable**, **Hanya kanal pilot**, atau **Tidak, hanya untuk QR baru**), lalu tekan **Unggah**. Kembali lewat **Kembali ke panduan Tambah HP**.
4. Baris lain punya tombol perbaikan sendiri: **Buat grup**, **Sambungkan lisensi** atau **Atur lisensi**, dan **Atur server**.
5. Tekan **Periksa ulang**, lalu **Lanjut**.

Bila APK agent berstatus **Sebagian** dengan tulisan bahwa QR pabrik butuh HTTPS publik, pakai skrip kabel USB di **Lanjutan: token, skrip ADB, & daftar kode**, atau minta tim jaringan menyediakan alamat HTTPS dengan sertifikat publik.

### Langkah 2: Pilih perangkat

1. Pilih grup pada **Masuk ke grup**.
2. Bila perlu, isi **Nama Wi-Fi kantor** dan **Kata sandi Wi-Fi** agar HP yang baru direset tersambung sendiri.
3. Di **Lanjutan**, Anda bisa mengubah **Berlaku selama** (1 jam, 24 jam, atau 7 hari; bawaan 24 jam) dan **Maksimum perangkat** (bawaan 1).
4. Tekan **Tampilkan petunjuk**.

### Langkah 3: Sambungkan

Kode QR tampil. Kode ini memuat kunci pendaftaran dan mungkin kata sandi Wi-Fi, jadi simpan hasil cetaknya secara pribadi. Tombol **Cetak lembar QR** membuat lembaran yang bisa dibawa.

Peringatan: reset pabrik menghapus semua isi HP. Pastikan data yang diperlukan sudah dipindahkan.

1. Reset pabrik HP sampai muncul layar Selamat datang.
2. Ketuk layar itu 6 kali di tempat yang sama sampai pembaca QR terbuka. Sambungkan Wi-Fi bila diminta.
3. Arahkan kamera ke kode QR di layar komputer.
4. Tunggu sampai HP selesai memasang aplikasi. Jangan mematikan HP.

### Langkah 4: Selesai

Halaman memeriksa sendiri. Bila lama, tekan **Periksa status**. Setelah HP benar-benar terdaftar tampil **Perangkat tersambung**, dengan tombol **Lihat perangkat**, **Atur aturan grup**, dan **Tambah perangkat lagi**.

## 3. Cara memastikan berhasil

- Di HP muncul notifikasi **Cendoryx Agent aktif** (atau **Cendoryx Agent active** bila HP berbahasa Inggris).
- Di dashboard, **Perangkat**, **Daftar HP**, HP itu muncul di grup yang dipilih dengan waktu laporan terbaru.
- Bila grup sudah punya aturan kiosk atau aplikasi, aturannya mulai diterapkan.
- Dari folder Docker server, `docker compose --env-file .env -f compose.prod.yml logs --tail 50 api` tidak menampilkan galat pendaftaran.

## 4. Membatalkan kode dan mengulang

Skrip USB menulis **SUKSES** hanya bila server menerima HP itu. Komputer teknisi harus bisa menjangkau server agent (port `8443`); bila tidak, skrip menulis **GAGAL** walaupun HP mungkin sudah terdaftar, jadi periksa menu **Perangkat**. Skrip yang diunduh sebelum update perlu diunduh ulang.

- **Kode salah dibuat:** buka **Lanjutan: skrip USB, token, ekspor, dan progres** pada langkah Sambungkan (atau **Lanjutan: token, skrip ADB, & daftar kode** pada langkah pertama), lalu tekan **Cabut**. HP yang sudah terdaftar tidak terpengaruh.
- **HP gagal di tengah jalan:** reset pabrik lagi, lalu ulangi dengan kode QR baru.
- **Jangan menghapus aplikasi agen secara manual.** Untuk melepas HP dari pengelolaan, buka halaman HP itu, gulir ke bagian paling bawah, lalu tekan **Lepas perangkat**. Membaca pilihan di jendela itu penting: **Hilang / Dicuri** menghapus semua data HP. HP baru bebas dari pembatasan saat tersambung ke server; jangan pakai pilihan tanpa hapus data untuk HP hilang (`../../00-Panduan/95-Mengelola-HP-Sehari-hari.md`).

## 5. Jika gagal

| Yang terjadi | Penyebab umum | Yang dilakukan |
|---|---|---|
| HP tidak bisa menghubungi port `8443` | layanan hanya mendengarkan `127.0.0.1` | Periksa `CENDORYX_AGENT_BIND` dan `CENDORYX_AGENT_PORT` di `.env`, buka firewall, lalu jalankan `docker compose --env-file .env -f compose.prod.yml up -d api`. |
| QR tidak terbaca | layar redup, kamera buram, atau kode sudah lewat waktunya | Perbesar tampilan, atau tekan **Ganti perangkat / pengaturan** dan buat kode baru. |
| Aplikasi agen gagal diunduh | APK belum diunggah atau alamat server keliru | Ulangi **Cek syarat** dan perbaiki baris yang kurang. |
| Sertifikat ditolak saat mengunduh | *pin* atau sertifikat tidak cocok, atau *reverse proxy* memutus enkripsi | Minta tim jaringan memastikan port `8443` memakai *passthrough*. |
| Muncul `401` atau `403` sesudah terdaftar | kredensial HP sudah dicabut | Reset HP dan daftarkan lagi dengan kode baru. |
| HP tidak bisa direset lewat pengaturan | *Device Owner* masih aktif | Reset lewat menu pemulihan pabrik HP, atau dari dashboard lewat **Lepas perangkat** dengan pilihan hapus data. |
