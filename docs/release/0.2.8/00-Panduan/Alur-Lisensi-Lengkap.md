# Alur lengkap lisensi: daftarkan MDM, terbitkan, MDM mengambil, verifikasi

Panduan ini untuk operator vendor (License Server) dan admin MDM. Lisensi **selalu ditarik oleh MDM**
lewat *check-in* bertanda tangan; License Server tidak mendorong apa pun ke MDM. Jalur utama adalah online
otomatis. Mode offline (berkas lisensi) hanya cadangan bila MDM tidak bisa menjangkau License Server.
Satu instalasi MDM = satu lisensi aktif.

> **Status pengujian:** langkah dan perilaku di bawah diturunkan dari kode dan tes otomatis (tes Go).
> **Belum dicoba di License Server dan MDM asli.** Perilaku "segera" dan "menunggu lisensi" hanya ada pada
> build yang memuat perubahan Fase 1 lisensi. MDM 0.2.8 yang sudah terlanjur dibangun sebelum itu
> tetap bekerja, tetapi mengambil lisensi baru paling cepat pada check-in terjadwal berikutnya
> (hingga 24 jam), dan License Server tidak bisa menandai "terpasang" untuknya (lihat bagian 6).

## Istilah

| Istilah | Arti |
|---|---|
| Check-in | MDM menghubungi License Server (bertanda tangan), melaporkan status, dan menerima lisensi terbaru bila ada. |
| Menunggu lisensi (`pending_license`) | License Server menjawab, tetapi belum ada lisensi yang diterbitkan untuk instalasi ini. Bukan kegagalan jaringan. |
| Status pengiriman (`delivery_state`) | Field pada API daftar instalasi License Server: `belum_terbit`, `terbit_belum_diambil`, `terpasang`, `dicabut`. Kolom/lencananya di UI License Server menyusul; sementara baca dari respons API (`GET /v1/installations`). |

## 1. Siapkan di License Server (operator vendor)

1. Masuk License Server. Menu **Pelanggan** → **Tambah Pelanggan** (bila pelanggan belum ada).
2. Di halaman **Pelanggan** (kartu **Fingerprint Otoritas Saat Ini**), catat fingerprint otoritas
   (SHA-256, 64 hex). Sampaikan ke admin MDM lewat kanal tepercaya, bukan email biasa.
3. Di kartu **Buat Kode Registrasi MDM**: pilih **Pelanggan**, isi **Masa berlaku** dan **Label**,
   klik **Buat Kode Registrasi**. Kode hanya tampil sekali. Berikan kode + URL License Server
   (HTTPS) ke admin MDM.

## 2. Daftarkan MDM (admin MDM)

1. Di dashboard MDM: **Pengaturan → Lisensi**, kartu **Hubungkan ke konsol pusat (registrasi)**.
2. Isi **URL Server Lisensi (HTTPS)**, **Kode registrasi sekali pakai**, dan **Fingerprint otoritas**
   (dari langkah 1.2). Centang pernyataan perbandingan fingerprint, lalu **Daftarkan ke konsol pusat**.
3. Setelah berhasil, MDM menyimpan koneksi (belum ada lisensi) dan **langsung melakukan check-in di
   latar belakang** (dibatasi satu kali per ±20 detik). Instalasi muncul di License Server, menu
   **Instalasi**, dengan status pengiriman `belum_terbit`.
4. Selama belum ada lisensi, status koneksi MDM = **menunggu lisensi**. MDM mengecek ulang **tiap 15 menit**
   sampai lisensi terpasang.

## 3. Terbitkan lisensi (operator vendor)

1. Menu **Instalasi** (tabel **Instalasi Terdaftar**), cari instalasi pelanggan. Gunakan **Check-in Terakhir**
   untuk memastikan instalasi benar.
2. Buka panel **Terbitkan / Perpanjang / Ubah Lisensi**: isi **Batas perangkat**, **Edisi**,
   **Jenis lisensi**, **Bulan**, lalu **Terbitkan Lisensi v2**.
3. Status pengiriman instalasi menjadi `terbit_belum_diambil`: lisensi siap, menunggu MDM mengambil.
   (Tidak ada tombol "kirim"; MDM yang menarik.)

## 4. MDM mengambil lisensi

- **Otomatis:** paling lama 15 menit (selama menunggu lisensi), atau 24 jam setelah lisensi terpasang.
- **Paksa sekarang:** lihat bagian 5.
- Saat lisensi baru diterima dan lolos verifikasi tanda tangan MDM, MDM langsung check-in sekali lagi
  untuk melaporkan lisensi yang terpasang, sehingga License Server menandai `terpasang` tanpa menunggu.
- Lisensi yang tanda tangannya salah, bukan untuk instalasi ini, atau lebih lama dari yang terpasang
  **ditolak** (hasil `rejected`); lisensi lama tetap dipakai.

## 5. Memaksa check-in

- **API (untuk UI/skrip):** `POST /v1/instance/license/check-now` (admin instalasi/owner, sesi dashboard).
  Mengembalikan hasil dalam ≤25 detik; paling sering satu kali per 10 detik (selebihnya HTTP 429).
- Memuat status lisensi (`GET /v1/license`) saat check-in terakhir gagal atau menunggu juga memicu
  check-in di latar belakang (dibatasi per ±20 detik).
- Tanpa UI baru: hasil terlihat di `GET /v1/license` (`last_check_in_at`, `last_result`, `issued_at`).
- Perubahan di License Server (menerbitkan lisensi) **tidak** memaksa MDM; yang memaksa adalah check-in
  dari sisi MDM.

## 6. Verifikasi

| Di mana | Yang diperiksa | Hasil benar |
|---|---|---|
| MDM, **Pengaturan → Lisensi** | Edisi, batas perangkat, masa berlaku, **Check-in terakhir yang terverifikasi** | Sesuai lisensi yang diterbitkan; waktu check-in baru |
| MDM, `GET /v1/license` | `last_result`, `last_check_in_at`, `issued_at` | `ok`, waktu baru, `issued_at` = waktu terbit di License Server |
| License Server, **Instalasi** | **Check-in Terakhir**; `delivery_state` pada API | `terpasang` |

Arti `last_result`: `ok` (lisensi terbaru terpasang), `pending_license` (menunggu terbit),
`revoked` (dicabut), `rejected` (ditolak: tanda tangan/format/HTTP 4xx), `unreachable` (License Server
tidak terjangkau; dicoba ulang tiap jam).

## Jika tidak jalan

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| MDM terus `pending_license` | Lisensi belum diterbitkan untuk instalasi itu | Terbitkan (bagian 3); tunggu ≤15 menit atau paksa check-in |
| `terbit_belum_diambil` lama | MDM mati/tidak terhubung, atau MDM versi lama | Cek **Check-in Terakhir**; paksa check-in dari MDM |
| `unreachable` | URL/jaringan/TLS ke License Server | Periksa URL, DNS, proxy, sertifikat |
| `rejected` | Fingerprint/kunci otoritas tidak cocok, lisensi lebih lama | `Memahami-Kunci.md`; terbitkan ulang lisensi yang lebih baru |
| MDM tidak bisa menjangkau License Server sama sekali | Jaringan terisolasi | Cadangan offline: **Unduh permintaan offline**, tanda tangani di License Server, **Unggah lisensi bertanda tangan** di MDM |

Catatan MDM lama: MDM yang tidak melaporkan `installed_issued_at` tampil `terbit_belum_diambil`
sampai diperbarui, walaupun lisensinya sudah terpasang.
