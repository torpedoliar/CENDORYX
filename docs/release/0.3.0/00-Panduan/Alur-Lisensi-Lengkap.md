# Alur lengkap lisensi: daftarkan MDM, terbitkan, ambil, void, dan verifikasi

Panduan ini untuk operator vendor (License Server) dan admin MDM. Lisensi **selalu ditarik oleh MDM**
lewat *check-in* bertanda tangan; License Server tidak mendorong apa pun ke MDM. Jalur utama adalah online
otomatis. Mode offline (berkas lisensi) hanya cadangan bila MDM tidak bisa menjangkau License Server.
Satu instalasi MDM = satu lisensi aktif.

> **Status pengujian:** langkah dan perilaku di bawah diturunkan dari kode dan tes otomatis (tes Go
> MemStore + tes UI Playwright dengan API mock). **Belum dicoba langsung di database PostgreSQL maupun
> server License Server dan MDM asli.** Perilaku check-in segera, status menunggu (`pending_license`),
> trial sekali-pakai, dan sinkron alasan void hanya ada pada build 0.3.0 (dan kandidat akhir 0.2.9).
> MDM yang sudah terlanjur dibangun sebelum itu tetap bekerja, tetapi mengambil lisensi baru paling
> cepat pada check-in terjadwal berikutnya (hingga 24 jam), dan License Server belum bisa menandai
> `Terpasang di MDM` untuknya (lihat bagian 8).

## Peta menu UI 0.3.0

- **License Server** (sidebar 7 menu):
  - **Operasional:** **Ringkasan** (dasbor KPI, *Perlu perhatian*, grafik penyaluran, aktivitas) · **Pelanggan** (→ detail pelanggan: tab **Instalasi**, **Lisensi (riwayat)**, **Kode**) · **Lisensi** (daftar seluruh lisensi lintas pelanggan). Tombol **Terbitkan Lisensi** membuka wizard 4 langkah.
  - **Keamanan & Rilis:** **Keamanan** (Operator + Kunci Publik Otoritas + Fingerprint Otoritas) · **Rilis**.
  - **Sistem:** **Pengaturan** (2FA saya, Paket Pemulihan, Backup, Self-Update) · **Log Audit**.
- **MDM Dashboard:** **Pengaturan → Lisensi** (kartu status + wizard **Hubungkan ke License Server** + **Mode offline…** + tombol **Periksa sekarang**).

## Istilah

| Istilah | Arti |
|---|---|
| Check-in | MDM menghubungi License Server (bertanda tangan), melaporkan status dan `installed_issued_at`, serta menerima lisensi terbaru atau status pencabutan (*void*) bila ada. |
| Menunggu lisensi (`pending_license`) | License Server menjawab, tetapi belum ada lisensi yang diterbitkan untuk instalasi ini. Bukan kegagalan jaringan. |
| Status penyaluran (`delivery_state`) | Status pada UI & API License Server: **Belum terbit** (`belum_terbit`), **Terbit, belum diambil MDM** (`terbit_belum_diambil`), **Terpasang di MDM** (`terpasang`), **Dicabut** (`dicabut`). |

## 1. Siapkan di License Server (operator vendor)

1. Masuk License Server. Menu **Pelanggan** → **Tambah Pelanggan** (bila pelanggan belum ada).
2. Buka halaman detail pelanggan (klik baris pelanggan) → tab **Kode** (atau menu **Keamanan**): salin **Fingerprint Otoritas Saat Ini** (SHA-256, 64 hex). Sampaikan ke admin MDM lewat kanal tepercaya, bukan email biasa.
3. Di tab **Kode** pelanggan, isi form **Kode registrasi** (**Masa berlaku** 5–1440 menit dan **Label** opsional), lalu klik **Buat Kode Registrasi**. Kode hanya tampil sekali. Berikan kode + URL License Server (`https://...`) ke admin MDM.
   *(Untuk jaringan terisolasi / pra-aktivasi lewat kode: gunakan **Buat kode aktivasi…** di tab **Kode** atau link pada Wizard Langkah 1.)*

## 2. Hubungkan MDM (admin MDM)

1. Di dashboard MDM: **Pengaturan → Lisensi**, klik **Hubungkan ke License Server** (wizard 3 langkah; hanya muncul di hero bila belum terhubung).
   - Alternatif bila diberi **Kode aktivasi** sekali pakai: klik **Punya kode aktivasi? Aktifkan dengan kode** (atau pilih tab **Kode aktivasi** di dialog).
   - Alternatif bila sudah terhubung dan ingin pindah server: klik **Ganti server…** pada footer kartu.
2. Pada mode **Kode registrasi** (utama):
   - **Langkah 1 (Alamat server):** isi URL HTTPS License Server.
   - **Langkah 2 (Kode registrasi):** masukkan kode registrasi sekali pakai dari langkah 1.3.
   - **Langkah 3 (Verifikasi & hubungkan):** masukkan **Fingerprint otoritas** (bandingkan dengan nilai di License Server → **Keamanan** atau detail pelanggan → tab **Kode**), centang persetujuan, lalu klik **Hubungkan**.
3. Setelah berhasil, MDM menyimpan koneksi dan **langsung melakukan check-in di latar belakang** (dibatasi satu kali per ±20 detik). Instalasi muncul di License Server (**Pelanggan → detail → tab Instalasi**) dengan status penyaluran **Belum terbit**.
4. Selama belum ada lisensi, kartu MDM menampilkan **Menunggu lisensi** dan mengecek ulang **tiap 15 menit** sampai lisensi terpasang.

## 3. Terbitkan lisensi lewat Wizard 4 langkah (operator vendor)

Klik **Terbitkan Lisensi** (di header **Ringkasan**, **Pelanggan**, detail pelanggan, atau **Lisensi**) atau tombol **Terbitkan**/**Perpanjang** di tab **Instalasi**:

1. **Langkah 1 — Pelanggan & instalasi:** pilih pelanggan dan instalasi target.
2. **Langkah 2 — Jenis lisensi:** pilih salah satu opsi yang tersedia (opsi yang tidak berlaku tampil redup dengan alasan):
   - **Baru:** untuk instalasi yang belum berlisensi, sudah dicabut (*void*), atau sudah kedaluwarsa.
   - **Perpanjang:** menyambung masa berlaku dari tanggal berakhir lisensi saat ini (seat dan edisi dapat disesuaikan). Jika memperpanjang **Trial**, lisensi baru otomatis menjadi lisensi reguler (bukan Trial).
   - **Tambah seat:** menaikkan kuota perangkat sekarang sebagai lisensi baru yang menggantikan.
   - **Ubah edisi:** menaikkan ke edisi yang lebih tinggi (`Essential` → `Professional` → `Enterprise`).
   - **Trial 1 bulan:** lisensi bulanan 1 bulan berlabel `TRIAL`. **Hanya tersedia sekali** per instalasi dan **hanya untuk instalasi yang belum pernah memiliki lisensi** (ditegakkan oleh backend).
3. **Langkah 3 — Seat, edisi & masa berlaku:** atur jumlah seat, edisi, dan durasi (atau *Permanen* dengan pemeliharaan 12 bulan untuk lisensi **Baru**).
4. **Langkah 4 — Ringkasan & terbit:** periksa tabel perbandingan **Sekarang → Lisensi baru**, lalu klik **Terbitkan lisensi**.
5. Status penyaluran menjadi **Terbit, belum diambil MDM**; layar selesai menyediakan tombol lihat detail, salin ID lisensi, dan unduh berkas `.json`.

## 4. MDM mengambil lisensi & memaksa check-in

- **Otomatis:** paling lama **15 menit** selama *Menunggu lisensi*, atau **24 jam** setelah lisensi terpasang (1 jam bila gagal jaringan/ditolak). Memuat halaman `Pengaturan → Lisensi` saat status menunggu/gagal juga memicu check-in latar belakang (dibatasi per ±20 detik).
- **Periksa sekarang:** klik tombol **Periksa sekarang** di kartu **Pengaturan → Lisensi** (`POST /v1/instance/license/check-now`, mengembalikan hasil dalam ≤25 detik, dibatasi paling sering 1 kali per 10 detik / HTTP 429).
- Saat lisensi baru diterima dan lolos verifikasi Ed25519 MDM, MDM langsung check-in sekali lagi untuk melaporkan `installed_issued_at`, sehingga status di License Server segera berubah menjadi **Terpasang di MDM**.
- Satu instalasi hanya memiliki satu lisensi aktif; lisensi lama pada riwayat otomatis berstatus **Digantikan**. Lisensi yang tanda tangannya salah, bukan untuk instalasi ini, atau lebih lama dari yang terpasang ditolak (`rejected`) dan lisensi lama tetap berlaku.

## 5. Halaman Lisensi global & detail lisensi

- Menu **Lisensi** menampilkan seluruh lisensi lintas pelanggan beserta filter **Status penyaluran**, **Masa berlaku** (≤30 hari / kedaluwarsa / permanen), pencarian kode `LIC-...` atau nama pelanggan/instalasi, serta paginasi.
- Klik baris lisensi mana pun (di halaman **Lisensi** atau di **Pelanggan → detail → tab Lisensi (riwayat)**) untuk membuka panel detail: informasi lengkap, riwayat perubahan, status penyaluran, tombol **Salin ID lisensi**, **Unduh berkas lisensi**, dan **Void lisensi…**.

## 6. Void (pencabutan lisensi permanen)

- Operator/owner dapat me-**Void** lisensi mana pun yang belum dicabut melalui tombol **Void** di tabel **Lisensi (riwayat)** (untuk baris aktif) atau tombol **Void lisensi…** di panel detail lisensi (untuk lisensi aktif, digantikan, maupun kedaluwarsa).
- Dialog **Void lisensi** mewajibkan: **Alasan void** (bebas, 1–500 karakter, dicatat di **Log Audit**), **Kata sandi** operator, **Kode TOTP (6 digit)**, dan centang konfirmasi.
- Void bersifat **permanen** (tidak ada fitur "batalkan void").
- Jika lisensi terbaru/aktif yang di-void:
  - Pada v3, License Server menerbitkan set kosong bernomor urut `sequence+1` (`reason: "revoke"`). Instalasi di License Server tidak kembali otomatis ke lisensi lama; statusnya menjadi tanpa lisensi aktif (`Dicabut`), dan banner panduan menawarkan **Terbitkan lisensi baru untuk instalasi ini**.
  - Status **Dicabut** bertahan pada check-in MDM lama maupun v3 sampai paket/lisensi baru diterbitkan. Mencabut lisensi lama di riwayat hanya menandainya tanpa mengubah set aktif.
  - Pada check-in berikutnya (atau setelah MDM offline dihubungkan ke License Server), kartu MDM menampilkan **Dicabut**, alasan operator, dan tanggal pencabutan.
  - Perangkat yang sudah terdaftar tetap berjalan, namun pengelolaan dashboard menjadi **hanya-baca** (`403`) dan **penambahan perangkat baru diblokir** tanpa masa tenggang baru sampai lisensi baru terpasang.

## 7. Verifikasi

| Di mana | Yang diperiksa | Hasil benar |
|---|---|---|
| MDM, **Pengaturan → Lisensi** | Hero status, penggunaan seat, edisi, masa berlaku, **Terakhir diperiksa** + hasil | `Aktif` (`Berhasil — lisensi terbaru sudah terpasang`); `issued_at` di `GET /v1/license` cocok |
| License Server, **Pelanggan → detail → tab Instalasi** | **Status penyaluran** dan **Check-in terakhir** | `Terpasang di MDM` |
| License Server, **Lisensi** | Baris `LIC-...` terkait | Status penyaluran `Terpasang di MDM` |

Arti hasil pemeriksaan (`last_result`): `ok` (lisensi terbaru terpasang), `pending_license` (menunggu terbit), `revoked` (dicabut), `rejected` (ditolak: tanda tangan/format/HTTP 4xx), `unreachable` (License Server tidak terjangkau; dicoba ulang tiap jam).

## 8. Jika tidak jalan

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| MDM terus `Menunggu lisensi` (`pending_license`) | Lisensi belum diterbitkan untuk instalasi itu | Terbitkan lewat wizard (bagian 3); tunggu ≤15 menit atau klik **Periksa sekarang** |
| `Terbit, belum diambil MDM` lama | MDM mati/terisolasi, atau MDM build lama tanpa `installed_issued_at` | Cek **Check-in terakhir** di LS; klik **Periksa sekarang** di MDM |
| `unreachable` | URL/jaringan/TLS ke License Server | Periksa URL, DNS, proxy, sertifikat |
| `rejected` | Fingerprint/kunci otoritas tidak cocok, atau lisensi lebih lama | `Memahami-Kunci.md`; terbitkan ulang lisensi yang lebih baru |
| MDM menampilkan `Dicabut` setelah void | Lisensi aktif telah di-void oleh operator | Terbitkan lisensi baru di License Server, lalu klik **Periksa sekarang** di MDM |
| MDM tidak bisa menjangkau License Server sama sekali | Jaringan terisolasi | Cadangan offline: di MDM buka **Mode offline…** → **Unduh permintaan offline**, tandatangani di License Server (**Pelanggan → tab Kode → Buat kode aktivasi…** / **File offline**; wajib **kata sandi + TOTP** operator dan centang **konfirmasi penurunan** bila menurunkan seat/edisi), lalu **Unggah berkas lisensi bertanda tangan** di MDM |
