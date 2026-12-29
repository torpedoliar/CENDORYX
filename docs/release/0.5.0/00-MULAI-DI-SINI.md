# Mulai di sini: paket deployment Cendoryx 0.5.0

Panduan ini disusun untuk administrator IT yang baru pertama kali memasang atau memperbarui Cendoryx versi 0.5.0. Setelah membacanya, Anda dapat memilih berkas installer yang tepat, mengikuti urutan pemasangan, dan membuka panduan lanjutan sesuai platform server. Sebelum memulai, ekstrak seluruh isi paket rilis ini ke penyimpanan lokal yang dapat diakses oleh server tujuan.

Paket 0.5.0 hadir sebagai satu paket standar tanpa pemisahan berkas produksi dan uji coba. Di dalamnya terdapat installer Linux online dan offline (`amd64` dan `arm64`), installer Windows (MSI, yaitu berkas pemasangan seperti program Windows biasa), installer agen Windows, APK agen Android (berkas pemasangan untuk ponsel Android), arsip image Docker khusus `amd64` (wadah aplikasi siap pakai untuk server Linux ber-Docker), serta paket peta Indonesia `2026.12.16-z15` (`id-basemap-indonesia`) yang sama dengan rilis sebelumnya dan tetap valid dengan kunci peta `m1`.

**Batas pengujian:** **Docker** (Ubuntu 24.04, Docker 29.1.3) dan **Linux** (Ubuntu 22.04, Ubuntu 24.04, Debian 12) sudah **diuji pada paket 0.5.0** dalam container offline (bukan server fisik): pasang baru, pembaruan dari 0.4.0 dan 0.3.0, backup/restore, serta rollback ke 0.4.0 lulus. Manifest dan `SHA256SUMS` terverifikasi (857 entri, 0 gagal; 15 dan 9 artefak, `key_id=r1`). **Windows (VM Windows 11, bukan Windows Server):** pasang baru License Server dan MDM (+ peta), pembaruan MSI License Server dan MDM dari 0.4.0, backup/restore 0.5.0, pembaruan dashboard tanpa internet, tombol Rollback (setelah MSI 0.4.0 ada di `updater-cache`), rollback manual License Server dan MDM 0.5.0 ke 0.4.0, serta pasang baru/update/rollback/pencopotan agen Windows lulus. Tidak diuji: dashboard update di Docker (compose standar tanpa updater), `arm64`, paket Linux `online`, peta saat pembaruan, reboot server, Windows Server, asal 0.3.0/0.2.9 di Windows, PC fisik; lisensi aktif dan Kode Koneksi yang diterima dengan program resmi belum diuji (hanya build uji/simulasi). **HP fisik belum pernah diuji.** **Kapasitas 10.000 HP belum diuji di 0.5.0** (pada simulasi 0.4.0 satu server 4 vCPU dan 8 GB tidak mampu). **Uji memori (3.000 HP simulasi, 24 jam pada kode akhir):** selesai tanpa galat dan tanpa server mati. Memori server naik bertahap dari sekitar 307 ke 368 MiB, lalu turun ke 58 MiB saat beban dihentikan (ditahan sementara, bukan bocor). Perkiraan pemakaian 280–400 MiB saat tenang dan sekitar 600–650 MiB saat semua HP check-in serentak. Dasarnya 24 jam nyata dan uji dipercepat, bukan pengamatan 30 atau 90 hari. **APK rilis (0.5.0, `versionCode 29`):** diuji pada **emulator Android 15** (bukan HP fisik) dengan image paket Docker 0.5.0: naik dari APK rilis 0.4.0 (`28`) lewat rollout 30% lalu 100%, kunci saat unduhan 80 MB, lanjut unduhan 60 MB sesudah jaringan putus, filter web dan CPU menganggur, jam lokasi, hapus data ditolak, restart + PIN, serta lepas dan daftar ulang lulus. **HP fisik, pendaftaran QR, HTTPS publik, dan pembaruan banyak HP sekaligus belum diuji.** Angka kelancaran 5.000 HP dan pengiriman bertahap 3.000/5.000 HP di catatan rilis berasal dari simulasi. Rincian dan batasan ada di `40-Update/Temuan-Update-0.5.0.md`. Tetap jalankan langkah verifikasi di tiap panduan.

## Panduan berdasarkan tugas

| Jika Anda ingin | Buka dokumen |
|---|---|
| Mengikuti jalur terpendek, dari License Server kosong sampai HP pertama terdaftar | `01-MULAI-CEPAT.md` |
| Melepas HP, kiosk, hapus isi HP, dan perilaku HP lainnya | `00-Panduan/95-Mengelola-HP-Sehari-hari.md` |
| Mencari menu yang dulu ada di tempat lain | `00-Panduan/Menu-Lama-ke-Baru.md` |
| Membuat backup dari layar dan memulihkannya | `00-Panduan/92-Backup-dan-Restore.md` |
| Menghapus aplikasi dari grup, atau menerima tugas dari License Server | `00-Panduan/93-Aplikasi-Grup-dan-Tugas-Pusat.md` |
| Memasang server MDM di Windows (MSI) | `10-Instalasi-MDM/Windows/10-Instalasi-MDM-Windows-MSI.md` |
| Memasang server MDM di Linux (tar.gz) | `10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` |
| Memasang server MDM di Docker | `10-Instalasi-MDM/Docker/30-Instalasi-MDM-Docker.md` |
| Memasang License Server untuk menerbitkan lisensi (vendor) | `20-License-Server/Docker/42-Instalasi-License-Server-Docker.md` |
| Mendaftarkan MDM, menerbitkan lisensi, dan memeriksa sinkronisasinya | `00-Panduan/Alur-Lisensi-Lengkap.md` |
| Memasang atau memperbarui peta Indonesia secara terpisah | `30-Peta-Indonesia/00-BACA-SAYA.md` |
| Memperbarui server yang sudah berjalan ke 0.5.0 | `40-Update/00-README.md` |
| Mendaftarkan perangkat Android ke MDM | `10-Instalasi-MDM/Linux/22-Daftar-Agent-Android.md` atau `10-Instalasi-MDM/Docker/32-Daftar-Agent-Android.md` |
| Mendaftarkan komputer Windows ke MDM | `10-Instalasi-MDM/Windows/12-Pendaftaran-Agent-Windows.md` |
| Menyiapkan *reverse proxy* (server perantara HTTPS di depan MDM) | `10-Instalasi-MDM/33-Reverse-Proxy.md` |
| Memeriksa keaslian berkas rilis dengan hash dan manifest | `50-Manifest/` dan `80-Verifikasi/` |
| Menelusuri gangguan saat instalasi atau operasional | `00-Panduan/90-Masalah-Umum.md` |
| Mengembalikan sistem ke versi lama atau memulihkan cadangan | `00-Panduan/91-Rollback-dan-Pemulihan.md` |

## Pelanggan edisi Essential

Mulai rilis ini fitur Professional benar-benar terkunci di Essential. Baca `00-Panduan/94-Edisi-Essential.md` sebelum memperbarui pelanggan Essential.

## Lokasi berkas installer

Seluruh installer berada di dalam folder `01-INSTALLER/`. Untuk Linux (berkas `.tar.gz`, yaitu arsip terkompresi mirip `.zip`), pilih arsitektur `<arch>`: `amd64` untuk prosesor server umum Intel atau AMD, atau `arm64` untuk server berbasis ARM. Lalu pilih `online` bila server bisa mengakses internet saat pemasangan, atau `offline` bila server tidak terhubung ke internet sehingga membutuhkan paket PostgreSQL bawaan. Ganti teks `<arch>` dan `<online|offline>` pada nama berkas sesuai pilihan Anda.

| Komponen | Jalur berkas dari akar paket | Panduan terkait |
|---|---|---|
| Server MDM di Windows | `01-INSTALLER/MDM-Server/Windows/cendoryx-server-0.5.0-x64.msi` | `10-Instalasi-MDM/Windows/10-Instalasi-MDM-Windows-MSI.md` |
| Server MDM di Linux | `01-INSTALLER/MDM-Server/Linux/cendoryx-0.5.0-linux-<arch>-<online\|offline>.tar.gz` | `10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` |
| Server MDM di Docker | `01-INSTALLER/MDM-Server/Docker/` (arsip image `*.tar.gz`) | `10-Instalasi-MDM/Docker/30-Instalasi-MDM-Docker.md` |
| License Server di Windows | `01-INSTALLER/License-Server/Windows/cendoryx-license-server-0.5.0-x64.msi` | `20-License-Server/Windows/40-Instalasi-License-Server-Windows.md` |
| License Server di Linux | `01-INSTALLER/License-Server/Linux/cendoryx-license-server-0.5.0-linux-<arch>-<online\|offline>.tar.gz` | `20-License-Server/Linux/41-Instalasi-License-Server-Linux.md` |
| License Server di Docker | `01-INSTALLER/License-Server/Docker/` (arsip image `*.tar.gz`) | `20-License-Server/Docker/42-Instalasi-License-Server-Docker.md` |
| Agen Windows untuk komputer klien | `01-INSTALLER/Agent/Windows/cendoryx-agent-0.5.0-x64.msi` | `10-Instalasi-MDM/Windows/12-Pendaftaran-Agent-Windows.md` |
| Agen Android untuk ponsel klien | `01-INSTALLER/Agent/Android/*.apk` | `10-Instalasi-MDM/Linux/22-Daftar-Agent-Android.md` |
| Peta Indonesia (opsional) | `30-Peta-Indonesia/Peta-Indonesia/package/` | `30-Peta-Indonesia/00-BACA-SAYA.md` |

Ukuran dan hash SHA-256 tiap installer tercantum di `01-INSTALLER/RINGKASAN-ARTEFAK.md` dan `01-INSTALLER/SHA256SUMS.txt`.

## Urutan pemasangan yang disarankan

1. **Siapkan data dan jaringan.** Buka `00-Panduan/01-Persiapan-Server-dan-Jaringan.md`, lalu catat daftar port (nomor pintu koneksi di server), alamat IP, dan kebutuhan server yang akan dipakai pada wizard installer. Jika Anda tidak mengelola DNS, sertifikat HTTPS, router, atau *reverse proxy* (server perantara HTTPS di depan MDM), minta bantuan tim jaringan sejak tahap ini dan siapkan pertanyaan tentang nama domain, alamat IP *reverse proxy*, serta port yang boleh dibuka.
2. **Pasang License Server terlebih dahulu bila Anda operator penerbit lisensi.** Gunakan panduan di `20-License-Server/` sesuai platform Anda. Jika Anda hanya memasang MDM dengan lisensi dari vendor, lanjutkan ke langkah berikutnya.
3. **Pasang server MDM.** Buka panduan di `10-Instalasi-MDM/` sesuai platform Anda hingga layanan MDM berjalan pada port dashboard yang ditentukan.
4. **Selesaikan wizard pengaturan awal dan autentikasi dua faktor (2FA).** 2FA menambahkan verifikasi kode enam digit dari aplikasi autentikator saat masuk. Buka panduan wizard sesuai platform: `10-Instalasi-MDM/Windows/11-Wizard-Setup-dan-2FA-MDM.md`, `10-Instalasi-MDM/Linux/21-Wizard-Setup-dan-2FA-MDM.md`, `10-Instalasi-MDM/Docker/31-Wizard-Setup-dan-2FA-MDM.md`, atau `20-License-Server/2FA-License-Server.md` untuk License Server.
5. **Simpan Paket Pemulihan Terenkripsi License Server.** License Server membuat kunci otoritas acak saat pertama kali menyala di database kosong. Menghapus atau memasang ulang License Server produksi tanpa paket pemulihan akan membuat semua MDM gagal memvalidasi lisensi. Setup awal License Server mewajibkan Anda mengunduh paket pemulihan; simpan berkasnya di luar server dan frasa sandinya di tempat terpisah. Untuk server cadangan atau pengganti, buka **Sudah punya paket pemulihan lama? Pulihkan di sini** pada wizard awal sebelum setup diselesaikan.
6. **Pastikan peta Indonesia tersedia.** Jika paket peta berada di samping installer, sistem memasangnya otomatis. Bila peta belum muncul di dashboard setelah instalasi, ikuti `30-Peta-Indonesia/00-BACA-SAYA.md`.
7. **Hubungkan dan aktifkan lisensi.** Di License Server, buka halaman pelanggan lalu tekan **Buat Kode Koneksi**. Di dashboard MDM, buka **Pengaturan**, **Lisensi**, tempel kode itu, lalu tekan **Periksa kode**. Sesudah tersambung, beri lisensinya dari License Server dengan **Beri lisensi**. Rilis ini menanam satu kunci otoritas `k1` milik License Server vendor dengan *fingerprint* (sidik jari SHA-256 penanda keaslian kunci) berawalan `53e39545...`. Jika registrasi ditolak dengan pesan "kunci otoritas tidak dipercaya", bandingkan *fingerprint* server tujuan dengan nilai di `00-Panduan/Memahami-Kunci.md`.
8. **Daftarkan satu perangkat uji.** Di dashboard MDM, buka **Perangkat**, tekan **Tambah HP**, lalu ikuti empat langkahnya. Coba dengan satu ponsel Android atau komputer Windows sebelum mendaftarkan seluruh perangkat.

## Versi komponen dalam rilis 0.5.0

| Komponen | Versi pada rilis 0.5.0 |
|---|---|
| APK agen Android | `versionCode` 29, `versionName` 0.5.0 |
| Installer agen Windows | MSI 0.5.0.0 |
| Paket peta Indonesia | Terpisah dari MSI dan tarball; `id-basemap-indonesia` versi `2026.12.16-z15` |

Nilai akhir ukuran berkas, hash SHA-256, dan metadata manifest berada di `01-INSTALLER/RINGKASAN-ARTEFAK.md` serta folder `50-Manifest/`.

## Perubahan utama ke 0.5.0

- **Perilaku HP berubah** (lepas HP, pindah grup, Offline, kiosk, hapus isi HP, skrip USB). **Baca `00-Panduan/95-Mengelola-HP-Sehari-hari.md` sebelum memperbarui server.**
- **Menu baru di kedua produk.** License Server punya empat menu (**Beranda**, **Pelanggan**, **Lisensi**, **Pengaturan**) dan tombol **Beri lisensi** di bagian atas. Dashboard MDM punya lima menu (**Beranda**, **Perangkat**, **Grup & Aplikasi**, **Laporan**, **Pengaturan**). Tabel letak lama dan baru ada di `00-Panduan/Menu-Lama-ke-Baru.md`.
- **Kode Koneksi.** Satu kode dari License Server ditempel di MDM; tidak perlu lagi menyalin alamat dan kode registrasi satu per satu. MDM yang belum 0.4.0 tidak mengenal kode ini, jadi pakai isian manual di **Lanjutan**.
- **Beri lisensi** menampilkan perbandingan sebelum dan sesudah sebelum lisensi dibuat.
- **Tambah HP** berjalan dalam empat langkah, mulai dari memeriksa syarat sampai menampilkan QR.
- **Lisensi tanpa internet sesudah License Server dipulihkan** diperbaiki. Rinciannya di `00-Panduan/Operasional-Lisensi.md`.
- Isian email dan Telegram di License Server belum mengirim pemberitahuan apa pun.
- **Backup dari layar** kini berjalan di Docker, dan arsip MDM-nya bisa dipulihkan ke server baru bila kata sandi backup diisi.
- **MDM Linux** harus dipasang atau diperbarui dengan 0.5.0 (atau 0.4.0); installer 0.2.9 dan 0.3.0 bermasalah.
- **Agen Windows** kini paket 64-bit dan tidak perlu diganti namanya. **Pembaruan MDM Windows** berhenti bila backup sebelum pembaruan gagal.

Migrasi database baru sejak 0.4.0 (dijalankan otomatis): MDM `0070`, `0071`, `0072` dan License Server `0016`. Dari 0.3.0, migrasi MDM `0069` ikut dijalankan otomatis. Format lisensi tidak berubah dibanding 0.4.0 dan 0.3.0. Pada server MDM berisi lebih dari satu perusahaan, email dan Telegram berhenti memakai penerima bawaan server untuk perusahaan yang belum mengisi penerimanya sendiri; satu server per perusahaan tetap susunan yang disarankan. Kunci otoritas `k1` (`53e39545...`) tetap sama, jadi selama License Server tidak dihapus bersih atau di-*purge*, lisensi yang sudah terpasang tetap berlaku setelah pembaruan. Perbarui License Server lebih dulu, baru MDM.

Bila Anda naik langsung dari 0.2.9, lisensi v2 dikonversi ke v3 (lisensi bertumpuk) saat MDM baru pertama kali terhubung ke License Server baru, dan sisa masa tenggang v2 hangus. Baca `40-Update/Migrasi-Lisensi-0.5.0.md` sebelum memperbarui instalasi yang lisensinya mendekati atau sudah melewati tanggal berakhir.
