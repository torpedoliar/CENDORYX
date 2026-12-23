# Alur lengkap lisensi: daftar, terbitkan, ambil, cabut, dan periksa

Panduan ini disusun untuk operator vendor (pengelola License Server) dan administrator server MDM. Pada Cendoryx, lisensi **selalu ditarik oleh server MDM** melalui pemeriksaan berkala (*check-in*) yang bertanda tangan digital; License Server tidak pernah mendorong data secara paksa ke MDM. Jalur utama adalah koneksi online otomatis, sedangkan mode offline (mengunggah berkas lisensi) hanya dipakai sebagai cadangan bila server MDM tidak dapat menjangkau License Server. Satu instalasi MDM memiliki satu lisensi aktif.

Langkah dan perilaku di bawah disusun berdasarkan kode program serta pengujian otomatis, dan belum dicoba langsung pada database PostgreSQL maupun server License Server dan MDM yang terpisah secara nyata. Perilaku *check-in* segera, status menunggu (`pending_license`), masa uji coba (*trial*) sekali pakai, serta sinkronisasi alasan pencabutan (*void*) hanya tersedia pada rilis 0.3.0 (dan kandidat akhir 0.2.9). Server MDM yang dibuat sebelum perbaikan tersebut tetap berjalan, tetapi mengambil lisensi baru paling cepat pada *check-in* terjadwal berikutnya (hingga 24 jam) dan License Server belum dapat menandainya sebagai **Terpasang di MDM**.

## Peta menu antarmuka 0.3.0

**License Server** memiliki tujuh menu di bilah samping:
- **Operasional:** **Ringkasan** (indikator utama, daftar perlu perhatian, grafik penyaluran, dan aktivitas), **Pelanggan** (klik pelanggan untuk membuka tab **Instalasi**, **Lisensi (riwayat)**, dan **Kode**), serta **Lisensi** (daftar seluruh lisensi dari semua pelanggan). Tombol **Terbitkan Lisensi** membuka wizard 4 langkah.
- **Keamanan dan Rilis:** **Keamanan** (pengelolaan operator, Kunci Publik Otoritas, dan Fingerprint Otoritas) serta **Rilis**.
- **Sistem:** **Pengaturan** (keamanan 2FA saya, Paket Pemulihan, backup, dan pembaruan mandiri) serta **Log Audit**.

**Dashboard MDM:** buka menu **Pengaturan**, lalu pilih **Lisensi**. Di sini terdapat kartu status, tombol **Hubungkan ke License Server**, tautan **Mode offline…**, dan tombol **Periksa sekarang**.

## Istilah penting

- **Check-in:** proses server MDM menghubungi License Server secara bertanda tangan untuk melaporkan kondisi serta waktu penerbitan lisensi yang sedang terpasang (`installed_issued_at`), lalu menerima lisensi terbaru atau status pencabutan (*void*) bila ada.
- **Menunggu lisensi (`pending_license`):** License Server sudah merespons, tetapi operator belum menerbitkan lisensi untuk instalasi tersebut. Ini bukan gangguan jaringan.
- **Status penyaluran (`delivery_state`):** penanda alur lisensi pada License Server, terdiri atas **Belum terbit** (`belum_terbit`), **Terbit, belum diambil MDM** (`terbit_belum_diambil`), **Terpasang di MDM** (`terpasang`), dan **Dicabut** (`dicabut`).

## 1. Persiapan di License Server (operator vendor)

1. Masuk ke dashboard License Server melalui peramban.
2. Buka menu **Pelanggan**. Jika organisasi pelanggan belum terdaftar, klik **Tambah Pelanggan** lalu lengkapi datanya.
3. Klik baris nama pelanggan untuk membuka halaman detail, lalu buka tab **Kode** (atau buka menu **Keamanan**). Salin **Fingerprint Otoritas Saat Ini** (deretan 64 karakter huruf dan angka SHA-256). Kirimkan nilai ini kepada administrator MDM melalui jalur terpercaya (misalnya telepon atau pesan kerja terverifikasi), bukan melalui email biasa yang mudah dipalsukan.
4. Masih di tab **Kode**, isi formulir **Kode registrasi** dengan **Masa berlaku** (antara 5 sampai 1440 menit) dan **Label** bila perlu, lalu klik **Buat Kode Registrasi**. Kode ini hanya muncul satu kali. Kirimkan kode tersebut beserta alamat URL HTTPS License Server (`https://...`) kepada administrator MDM.
   Untuk jaringan terisolasi yang tidak bisa terhubung langsung ke License Server, gunakan **Buat kode aktivasi…** di tab **Kode** atau melalui tautan pada langkah pertama wizard. Kode aktivasi tetap membutuhkan MDM yang dapat menjangkau License Server, dan ditolak oleh MDM yang sudah berlisensi v3 (lisensi lamanya tidak berubah); tanpa koneksi, pakai [mode offline](#cadangan-mode-offline-jika-mdm-tidak-dapat-menjangkau-license-server).

## 2. Menghubungkan MDM ke License Server (administrator MDM)

1. Masuk ke dashboard MDM, buka menu **Pengaturan**, lalu pilih **Lisensi**.
2. Klik **Hubungkan ke License Server**. Jika Anda menerima kode aktivasi sekali pakai, klik **Punya kode aktivasi? Aktifkan dengan kode**. Jika server sudah pernah terhubung dan Anda ingin berpindah server, klik **Ganti server…** di bagian bawah kartu.
3. Pada jalur utama (**Kode registrasi**), ikuti tiga langkah wizard:
   - **Langkah 1 (Alamat server):** masukkan alamat URL HTTPS License Server dari operator vendor.
   - **Langkah 2 (Kode registrasi):** masukkan kode registrasi sekali pakai dari bagian 1.
   - **Langkah 3 (Verifikasi dan hubungkan):** masukkan **Fingerprint otoritas** yang diterima lewat jalur terpercaya, pastikan sama persis dengan nilai di menu **Keamanan** License Server, centang persetujuan, lalu klik **Hubungkan**.
4. Setelah berhasil, MDM menyimpan koneksi dan langsung melakukan *check-in* di latar belakang (dibatasi sekitar satu kali per 20 detik). Instalasi MDM akan muncul di License Server (halaman detail pelanggan, tab **Instalasi**) dengan status **Belum terbit**.
5. Selama lisensi belum diterbitkan, kartu MDM menampilkan **Menunggu lisensi** dan akan mencoba memeriksa ulang setiap 15 menit secara otomatis.

## 3. Menerbitkan lisensi lewat wizard 4 langkah (operator vendor)

Klik tombol **Terbitkan Lisensi** (di header **Ringkasan**, **Pelanggan**, detail pelanggan, atau **Lisensi**), atau klik tombol **Terbitkan** / **Perpanjang** pada tab **Instalasi**:

1. **Langkah 1 (Pelanggan dan instalasi):** pilih organisasi pelanggan dan instalasi MDM tujuan.
2. **Langkah 2 (Jenis lisensi):** pilih salah satu opsi yang aktif (opsi yang tidak berlaku tampil redup beserta alasannya):
   - **Baru:** untuk instalasi yang belum memiliki lisensi, sudah dicabut (*void*), atau sudah kedaluwarsa.
   - **Perpanjang:** menyambung masa berlaku dari tanggal berakhir saat ini (jumlah *seat* atau kuota perangkat dan edisi dapat disesuaikan). Jika memperpanjang **Trial**, lisensi baru otomatis berubah menjadi lisensi reguler.
   - **Tambah seat:** menaikkan kuota perangkat saat ini sebagai lisensi baru.
   - **Ubah edisi:** menaikkan tingkatan edisi (`Essential`, ke `Professional`, lalu ke `Enterprise`).
   - **Trial 1 bulan:** lisensi uji coba satu bulan berlabel `TRIAL`. Opsi ini **hanya tersedia satu kali** per instalasi dan **hanya untuk instalasi yang belum pernah memiliki lisensi**.
3. **Langkah 3 (Seat, edisi, dan masa berlaku):** atur jumlah perangkat (*seat*), edisi, dan durasi (atau pilih *Permanen* dengan pemeliharaan 12 bulan untuk lisensi **Baru**).
4. **Langkah 4 (Ringkasan dan terbit):** periksa tabel perbandingan antara lisensi sekarang dan lisensi baru, lalu klik **Terbitkan lisensi**.
5. Status penyaluran berubah menjadi **Terbit, belum diambil MDM**. Layar selesai menyediakan tombol untuk melihat detail, menyalin ID lisensi, dan mengunduh berkas `.json`.

## 4. Pengambilan lisensi oleh MDM dan check-in manual

- **Otomatis:** MDM mengecek paling lama setiap **15 menit** saat berstatus **Menunggu lisensi**, atau setiap **24 jam** setelah lisensi terpasang (berubah menjadi setiap 1 jam jika terjadi gagal jaringan atau penolakan). Membuka halaman **Pengaturan**, lalu **Lisensi** saat status menunggu atau gagal juga memicu *check-in* otomatis (dibatasi sekitar satu kali per 20 detik).
- **Manual:** klik tombol **Periksa sekarang** di kartu **Pengaturan**, lalu **Lisensi** (`POST /v1/instance/license/check-now`). Permintaan ini selesai paling lama dalam 25 detik dan dibatasi paling sering satu kali per 10 detik (HTTP 429).
- Segera setelah lisensi baru diterima dan lolos pemeriksaan tanda tangan digital Ed25519 oleh MDM, MDM langsung melakukan *check-in* sekali lagi untuk melaporkan `installed_issued_at`. Status di License Server pun berubah menjadi **Terpasang di MDM**.
- Satu instalasi hanya memiliki satu lisensi aktif; lisensi lama pada riwayat otomatis berubah status menjadi **Digantikan**. Lisensi dengan tanda tangan salah, bukan untuk instalasi ini, atau lebih lama dari yang sudah terpasang akan ditolak (`rejected`), dan lisensi lama tetap berlaku.

## 5. Halaman Lisensi global dan panel detail

Menu **Lisensi** menampilkan seluruh lisensi dari semua pelanggan. Anda dapat menyaring berdasarkan **Status penyaluran**, **Masa berlaku** (kurang dari atau sama dengan 30 hari, kedaluwarsa, atau permanen), maupun mencari kode `LIC-...`, nama pelanggan, atau nama instalasi.

Klik baris lisensi mana pun (dari menu **Lisensi** atau tab **Lisensi (riwayat)** pelanggan) untuk membuka panel detail berisi informasi lengkap, riwayat perubahan, status penyaluran, tombol **Salin ID lisensi**, **Unduh berkas lisensi**, dan **Void lisensi…**.

## 6. Void (pencabutan lisensi secara permanen)

Peringatan: **Void bersifat permanen dan tidak ada fitur untuk membatalkannya.** Operator atau pemilik dapat mencabut lisensi yang belum dicabut melalui tombol **Void** di tabel **Lisensi (riwayat)** (untuk baris aktif) atau tombol **Void lisensi…** di panel detail lisensi (untuk lisensi aktif, digantikan, maupun kedaluwarsa).

Dialog **Void lisensi** mewajibkan Anda mengisi:
1. **Alasan void** (teks bebas 1 sampai 500 karakter, akan tercatat di **Log Audit**).
2. **Kata sandi** operator.
3. **Kode TOTP** (6 digit dari aplikasi autentikator).
4. Centang konfirmasi pencabutan.

Akibat jika yang dicabut adalah lisensi terbaru atau aktif:
- Pada format v3, License Server menerbitkan set kosong bernomor urut `sequence+1` (`reason: "revoke"`). Instalasi tidak otomatis kembali ke lisensi lama; statusnya menjadi **Dicabut** tanpa lisensi aktif, dan layar menawarkan tombol **Terbitkan lisensi baru untuk instalasi ini**.
- Status **Dicabut** bertahan pada *check-in* MDM lama maupun v3 sampai paket atau lisensi baru diterbitkan. Mencabut lisensi lama di riwayat hanya menandai baris itu tanpa mengubah set aktif.
- Pada *check-in* berikutnya (atau setelah MDM offline dihubungkan ke License Server), kartu MDM menampilkan **Dicabut**, alasan operator, dan tanggal pencabutan.
- Perangkat yang sudah terdaftar tetap berjalan normal, tetapi pengelolaan di dashboard berubah menjadi **hanya-baca** (`403`) dan **penambahan perangkat baru diblokir** tanpa masa tenggang baru sampai lisensi baru terpasang.

## 7. Memeriksa keberhasilan

- **Di MDM (menu Pengaturan, lalu Lisensi):** status utama tertulis `Aktif` (`Berhasil — lisensi terbaru sudah terpasang`), jumlah *seat*, edisi, masa berlaku, dan waktu **Terakhir diperiksa** sesuai. Nilai `issued_at` pada `GET /v1/license` cocok dengan lisensi yang diterbitkan.
- **Di License Server (detail pelanggan, tab Instalasi):** kolom **Status penyaluran** menampilkan `Terpasang di MDM` dan **Check-in terakhir** terisi waktu terbaru.
- **Di License Server (menu Lisensi):** baris `LIC-...` terkait berstatus `Terpasang di MDM`.

Arti nilai hasil pemeriksaan (`last_result`): `ok` (lisensi terbaru terpasang), `pending_license` (menunggu terbit), `revoked` (dicabut), `rejected` (ditolak karena tanda tangan, format, atau kesalahan HTTP 4xx), dan `unreachable` (License Server tidak dapat dijangkau; dicoba ulang tiap jam).

## 8. Penanganan kendala umum

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| MDM terus menampilkan `Menunggu lisensi` (`pending_license`) | Lisensi belum diterbitkan untuk instalasi tersebut | Terbitkan lisensi lewat wizard (bagian 3), lalu tunggu maksimal 15 menit atau klik **Periksa sekarang**. |
| `Terbit, belum diambil MDM` terlalu lama | Server MDM mati, terputus dari jaringan, atau masih memakai versi lama tanpa `installed_issued_at` | Periksa **Check-in terakhir** di License Server, lalu klik **Periksa sekarang** di MDM. |
| `unreachable` | Alamat URL, jaringan, *reverse proxy*, atau sertifikat HTTPS ke License Server bermasalah | Minta tim jaringan memeriksa akses DNS, firewall, *reverse proxy*, dan sertifikat HTTPS menuju URL License Server. |
| `rejected` | Sidik jari (*fingerprint*) atau kunci otoritas tidak cocok, atau lisensi lebih lama dari yang terpasang | Periksa kecocokan kunci di `Memahami-Kunci.md`, atau terbitkan ulang lisensi yang lebih baru. |
| MDM menampilkan `Dicabut` setelah void | Lisensi aktif telah dicabut operator | Terbitkan lisensi baru di License Server, lalu klik **Periksa sekarang** di MDM. |

### Cadangan mode offline (jika MDM tidak dapat menjangkau License Server)

1. Di dashboard MDM, buka **Pengaturan**, lalu **Lisensi**, klik **Mode offline…**, lalu pilih **Unduh permintaan offline**.
2. Pindahkan berkas permintaan itu ke komputer yang dapat membuka License Server.
3. Di License Server, buka halaman **Aktivasi lewat kode atau file offline**, klik **File offline**, lalu unggah berkas permintaan tersebut. Jangan memakai kode aktivasi untuk jalur ini.
4. Klik **Periksa isian** dan baca ringkasannya: untuk server yang sudah tercatat, isian hanya untuk paket dasar dan bulan ditambahkan ke sisa masa berlaku. Lalu masukkan **kata sandi** dan **kode TOTP** operator dan klik **Tanda tangani file**. Jika lisensi baru menurunkan jumlah *seat* atau edisi, centang kotak **konfirmasi penurunan**.
5. Unduh berkas lisensi bertanda tangan, lalu kembali ke dashboard MDM dan unggah pada bagian **Atau unggah berkas lisensi bertanda tangan**.
