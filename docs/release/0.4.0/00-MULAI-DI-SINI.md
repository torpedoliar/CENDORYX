# Mulai di sini: paket deployment Cendoryx 0.3.0

Panduan ini disusun untuk administrator IT yang baru pertama kali memasang atau memperbarui Cendoryx versi 0.3.0. Setelah membacanya, Anda dapat memilih berkas installer yang tepat, mengikuti urutan pemasangan, dan membuka panduan lanjutan sesuai platform server. Sebelum memulai, ekstrak seluruh isi paket rilis ini ke penyimpanan lokal yang dapat diakses oleh server tujuan.

Paket 0.3.0 hadir sebagai satu paket standar tanpa pemisahan berkas produksi dan uji coba. Di dalamnya terdapat installer Linux online dan offline (`amd64` dan `arm64`), installer Windows (MSI, yaitu berkas pemasangan seperti program Windows biasa), installer agen Windows, APK agen Android (berkas pemasangan untuk ponsel Android), arsip image Docker khusus `amd64` (wadah aplikasi siap pakai untuk server Linux ber-Docker), serta paket peta Indonesia `2026.12.16-z15` (`id-basemap-indonesia`) yang sama dengan rilis 0.2.9 dan tetap valid dengan kunci peta `m1`. Pemasangan baru maupun pembaruan dari 0.2.9 ke 0.3.0 lewat installer belum diuji di mesin atau mesin virtual nyata, jadi jalankan langkah verifikasi di tiap panduan setelah memasang.

## Panduan berdasarkan tugas

| Jika Anda ingin | Buka dokumen |
|---|---|
| Memasang server MDM di Windows (MSI) | `10-Instalasi-MDM/Windows/10-Instalasi-MDM-Windows-MSI.md` |
| Memasang server MDM di Linux (tar.gz) | `10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` |
| Memasang server MDM di Docker | `10-Instalasi-MDM/Docker/30-Instalasi-MDM-Docker.md` |
| Memasang License Server untuk menerbitkan lisensi (vendor) | `20-License-Server/Docker/42-Instalasi-License-Server-Docker.md` |
| Mendaftarkan MDM, menerbitkan lisensi, dan memeriksa sinkronisasinya | `00-Panduan/Alur-Lisensi-Lengkap.md` |
| Memasang atau memperbarui peta Indonesia secara terpisah | `30-Peta-Indonesia/00-BACA-SAYA.md` |
| Memperbarui server yang sudah berjalan ke 0.3.0 | `40-Update/00-README.md` |
| Mendaftarkan perangkat Android ke MDM | `10-Instalasi-MDM/Linux/22-Daftar-Agent-Android.md` atau `10-Instalasi-MDM/Docker/32-Daftar-Agent-Android.md` |
| Mendaftarkan komputer Windows ke MDM | `10-Instalasi-MDM/Windows/12-Pendaftaran-Agent-Windows.md` |
| Menyiapkan *reverse proxy* (server perantara HTTPS di depan MDM) | `10-Instalasi-MDM/33-Reverse-Proxy.md` |
| Memeriksa keaslian berkas rilis dengan hash dan manifest | `50-Manifest/` dan `80-Verifikasi/` |
| Menelusuri gangguan saat instalasi atau operasional | `00-Panduan/90-Masalah-Umum.md` |
| Mengembalikan sistem ke versi lama atau memulihkan cadangan | `00-Panduan/91-Rollback-dan-Pemulihan.md` |

## Lokasi berkas installer

Seluruh installer berada di dalam folder `01-INSTALLER/`. Untuk Linux (berkas `.tar.gz`, yaitu arsip terkompresi mirip `.zip`), pilih arsitektur `<arch>`: `amd64` untuk prosesor server umum Intel atau AMD, atau `arm64` untuk server berbasis ARM. Lalu pilih `online` bila server bisa mengakses internet saat pemasangan, atau `offline` bila server tidak terhubung ke internet sehingga membutuhkan paket PostgreSQL bawaan. Ganti teks `<arch>` dan `<online|offline>` pada nama berkas sesuai pilihan Anda.

| Komponen | Jalur berkas dari akar paket | Panduan terkait |
|---|---|---|
| Server MDM di Windows | `01-INSTALLER/MDM-Server/Windows/cendoryx-server-0.3.0-x64.msi` | `10-Instalasi-MDM/Windows/10-Instalasi-MDM-Windows-MSI.md` |
| Server MDM di Linux | `01-INSTALLER/MDM-Server/Linux/cendoryx-0.3.0-linux-<arch>-<online\|offline>.tar.gz` | `10-Instalasi-MDM/Linux/20-Instalasi-MDM-Linux.md` |
| Server MDM di Docker | `01-INSTALLER/MDM-Server/Docker/` (arsip image `*.tar.gz` dan `build.log`) | `10-Instalasi-MDM/Docker/30-Instalasi-MDM-Docker.md` |
| License Server di Windows | `01-INSTALLER/License-Server/Windows/cendoryx-license-server-0.3.0-x64.msi` | `20-License-Server/Windows/40-Instalasi-License-Server-Windows.md` |
| License Server di Linux | `01-INSTALLER/License-Server/Linux/cendoryx-license-server-0.3.0-linux-<arch>-<online\|offline>.tar.gz` | `20-License-Server/Linux/41-Instalasi-License-Server-Linux.md` |
| License Server di Docker | `01-INSTALLER/License-Server/Docker/` (arsip image `*.tar.gz`) | `20-License-Server/Docker/42-Instalasi-License-Server-Docker.md` |
| Agen Windows untuk komputer klien | `01-INSTALLER/Agent/Windows/cendoryx-agent-0.3.0-x64.msi` | `10-Instalasi-MDM/Windows/12-Pendaftaran-Agent-Windows.md` |
| Agen Android untuk ponsel klien | `01-INSTALLER/Agent/Android/*.apk` | `10-Instalasi-MDM/Linux/22-Daftar-Agent-Android.md` |
| Peta Indonesia (opsional) | `30-Peta-Indonesia/Peta-Indonesia/package/` | `30-Peta-Indonesia/00-BACA-SAYA.md` |

Ukuran dan hash SHA-256 tiap installer tercantum di `01-INSTALLER/RINGKASAN-ARTEFAK.md` dan `01-INSTALLER/SHA256SUMS.txt`.

## Urutan pemasangan yang disarankan

1. **Siapkan data dan jaringan.** Buka `00-Panduan/01-Persiapan-Server-dan-Jaringan.md`, lalu catat daftar port (nomor pintu koneksi di server), alamat IP, dan kebutuhan server yang akan dipakai pada wizard installer. Jika Anda tidak mengelola DNS, sertifikat HTTPS, router, atau *reverse proxy* (server perantara HTTPS di depan MDM), minta bantuan tim jaringan sejak tahap ini dan siapkan pertanyaan tentang nama domain, alamat IP *reverse proxy*, serta port yang boleh dibuka.
2. **Pasang License Server terlebih dahulu bila Anda operator penerbit lisensi.** Gunakan panduan di `20-License-Server/` sesuai platform Anda. Jika Anda hanya memasang MDM dengan lisensi dari vendor, lanjutkan ke langkah berikutnya.
3. **Pasang server MDM.** Buka panduan di `10-Instalasi-MDM/` sesuai platform Anda hingga layanan MDM berjalan pada port dashboard yang ditentukan.
4. **Selesaikan wizard pengaturan awal dan autentikasi dua faktor (2FA).** 2FA menambahkan verifikasi kode enam digit dari aplikasi autentikator saat masuk. Buka panduan wizard sesuai platform: `10-Instalasi-MDM/Windows/11-Wizard-Setup-dan-2FA-MDM.md`, `10-Instalasi-MDM/Linux/21-Wizard-Setup-dan-2FA-MDM.md`, `10-Instalasi-MDM/Docker/31-Wizard-Setup-dan-2FA-MDM.md`, atau `20-License-Server/2FA-License-Server.md` untuk License Server.
5. **Simpan Paket Pemulihan Terenkripsi License Server.** License Server membuat kunci otoritas acak saat pertama kali menyala di database kosong. Menghapus atau memasang ulang License Server produksi tanpa paket pemulihan akan membuat semua MDM gagal memvalidasi lisensi. Segera setelah setup License Server selesai, ekspor paket pemulihan melalui menu **Pengaturan** dan simpan di luar server. Untuk server cadangan atau pengganti, pilih **Opsi B: Pulihkan dari Paket Pemulihan Lama (DR)** pada wizard awal sebelum setup diselesaikan.
6. **Pastikan peta Indonesia tersedia.** Jika paket peta berada di samping installer, sistem memasangnya otomatis. Bila peta belum muncul di dashboard setelah instalasi, ikuti `30-Peta-Indonesia/00-BACA-SAYA.md`.
7. **Hubungkan dan aktifkan lisensi.** Di dashboard MDM, buka menu **Pengaturan**, lalu pilih **Lisensi**. Rilis ini menanam satu kunci otoritas `k1` milik License Server vendor dengan *fingerprint* (sidik jari SHA-256 penanda keaslian kunci) berawalan `53e39545...`. Jika registrasi ditolak dengan pesan "kunci otoritas tidak dipercaya", bandingkan *fingerprint* server tujuan dengan nilai di `00-Panduan/Memahami-Kunci.md`.
8. **Daftarkan satu perangkat uji.** Uji koneksi dengan satu ponsel Android atau komputer Windows terlebih dahulu sebelum mendaftarkan seluruh perangkat.

## Versi komponen dalam rilis 0.3.0

| Komponen | Versi pada rilis 0.3.0 |
|---|---|
| APK agen Android | `versionCode` 21, `versionName` 0.3.0 |
| Installer agen Windows | MSI 0.3.0.0 |
| Paket peta Indonesia | Terpisah dari MSI dan tarball; `id-basemap-indonesia` versi `2026.12.16-z15` |

Nilai akhir ukuran berkas, hash SHA-256, dan metadata manifest berada di `01-INSTALLER/RINGKASAN-ARTEFAK.md` serta folder `50-Manifest/`.

## Perubahan utama dari 0.2.9 ke 0.3.0

Lisensi bertumpuk (format v3) memungkinkan satu instalasi MDM memegang beberapa paket sekaligus (dasar, tambahan kapasitas perangkat, dan edisi) dalam satu set bertanda tangan bernomor urut. Kapasitas total dan edisi dihitung dari paket yang masih berlaku. Paket v3 tidak memiliki masa tenggang (*grace period*): jika paket dasar kedaluwarsa, dashboard MDM langsung masuk mode hanya-baca sampai diperpanjang. Sistem mengirim pengingat 60, 30, 14, 7, dan 1 hari sebelum kedaluwarsa serta saat tanggal berakhir tiba.

Saat MDM 0.3.0 melakukan *check-in* (pemeriksaan berkala ke License Server) pertama ke License Server 0.3.0, lisensi v2 langsung dikonversi ke v3 dan sisa masa tenggang v2 hangus. Bacalah `40-Update/Migrasi-Lisensi-0.3.0.md` sebelum memperbarui instalasi yang lisensinya mendekati atau sudah melewati tanggal berakhir.

Fitur License Server dari 0.2.9 tetap berlaku. Sidebar berisi tujuh menu: **Ringkasan**, **Pelanggan**, **Lisensi**, **Keamanan**, **Rilis**, **Pengaturan**, dan **Log Audit**. Detail pelanggan dibagi ke tab **Instalasi**, **Lisensi (riwayat)**, dan **Kode**. Pencabutan lisensi (*void*) melalui halaman **Lisensi** mewajibkan verifikasi ulang (*step-up*) berupa alasan, kata sandi operator, dan kode 2FA. Lisensi uji coba 1 bulan tetap dibatasi sekali pakai untuk instalasi baru, *fingerprint* otoritas ditampilkan di menu **Keamanan**, dan berkas lisensi bertanda tangan disembunyikan untuk peran *viewer*.

Pada dashboard MDM, bagian **Lisensi** di menu **Pengaturan** menampilkan alasan dan tanggal pencabutan, jeda *check-in*, tombol **Periksa sekarang**, alur aktivasi dengan kode, dan opsi mengganti alamat License Server. Verifikasi paket peta berjalan di latar belakang dengan persentase progres (`progress_bytes` dan `total_bytes` pada `/v1/maps/config`), batas waktu 30 menit, dan salinan *snapshot* di folder `maps-cache` dalam `DATA_DIR` yang membutuhkan minimal 2,4 GB ruang kosong pada drive data.

MDM 0.3.0 tetap mempercayai kunci otoritas `k1` yang sama (`53e39545...`). Selama License Server tidak dihapus bersih atau di-*purge*, lisensi dari versi 0.2.9 tetap berlaku setelah pembaruan.
