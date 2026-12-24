# Menu lama ke menu baru

Panduan ini untuk Anda yang sudah terbiasa dengan Cendoryx 0.2.9 atau 0.3.0. Versi 0.4.0 menata ulang menu di License Server dan MDM. Cari nama lama di kolom kiri, lalu ikuti letak barunya di kolom kanan. Data Anda tidak berpindah atau berubah; yang berubah hanya letak tombol dan beberapa nama.

Tanda `>` berarti "lalu pilih". Misalnya, **Pengaturan > Keamanan**: buka menu **Pengaturan**, lalu pilih **Keamanan** di bagian atas halaman.

## License Server

Menu samping sekarang berisi empat: **Beranda**, **Pelanggan**, **Lisensi**, dan **Pengaturan**.

| Di 0.2.9 dan 0.3.0 | Di 0.4.0 |
|---|---|
| Menu **Ringkasan** | **Beranda** |
| Perlu perhatian | **Beranda**, kotak **Perlu tindakan** |
| Tombol **Terbitkan Lisensi** (wizard 4 langkah) | Tombol **Beri lisensi** (satu halaman) |
| Detail pelanggan, tab **Instalasi** | Halaman pelanggan, kotak **Server MDM** |
| Detail pelanggan, tab **Lisensi (riwayat)** | Halaman pelanggan, kotak **Lisensi** |
| Detail pelanggan, tab **Kode** | Halaman pelanggan, kotak **Kode** |
| **Buat Kode Registrasi** | **Buat Kode Koneksi**. Isian lama ada di **Lanjutan: isi manual di MDM** |
| **File offline** | **Beri lisensi > Cara lain > Tanpa internet (pakai file)** |
| Kode aktivasi | **Beri lisensi > Cara lain > Buat kode aktivasi**, atau **Buat kode aktivasi…** di kotak **Kode** |
| Daftar kode aktivasi semua pelanggan | **Lisensi > Kode** |
| **Void** | **Batalkan** |
| Rekey | Klik server, lalu **Lanjutan > Ganti identitas server…** (Pemilik) |
| Menu **Keamanan** (operator, sidik jari, kunci otoritas) | **Pengaturan > Keamanan** |
| Menu **Rilis** | **Pengaturan > Rilis** |
| **Pengaturan**, alamat publik, email, dan Telegram | **Pengaturan > Server & pemberitahuan** |
| **Pengaturan**, jadwal backup | **Pengaturan > Backup** |
| **Pengaturan**, pembaruan | **Pengaturan > Pembaruan** |
| **Pengaturan**, 2FA saya dan Paket Pemulihan | **Pengaturan > Keamanan** (**Kode pengaman saya** dan **Paket Pemulihan Terenkripsi**) |
| Menu **Log Audit** | **Pengaturan > Riwayat aktivitas** |

Menu **Server & pemberitahuan**, **Backup**, dan **Pembaruan** hanya tampil untuk akun Pemilik. Isian email dan Telegram di License Server belum mengirim pemberitahuan apa pun.

## MDM

Menu samping sekarang berisi lima: **Beranda**, **Perangkat**, **Grup & Aplikasi**, **Laporan**, dan **Pengaturan**.

| Di 0.2.9 dan 0.3.0 | Di 0.4.0 |
|---|---|
| Menu **Ringkasan** | **Beranda > Ringkasan** |
| Menu **Peringatan** | **Beranda > Semua peringatan** |
| Menu **Perangkat** | **Perangkat > Daftar HP** |
| Menu **Pendaftaran** | **Perangkat**, tombol **Tambah HP** |
| Menu **Pemegang perangkat** | **Perangkat > Serah terima** |
| Menu **Operator & shift** | **Perangkat > Operator & shift** |
| Menu **Grup** | **Grup & Aplikasi > Grup** |
| Menu **Aplikasi** | **Grup & Aplikasi > Katalog aplikasi** |
| Aturan kiosk, aplikasi, web, dan keamanan | Buka satu grup, lalu pilih **Kiosk**, **Aplikasi**, **Web**, atau **Keamanan** |
| Menu **Laporan** | **Laporan > Laporan** |
| Menu **Log audit** | **Laporan > Riwayat aktivitas** |
| Menu **Organisasi** | **Pengaturan > Organisasi** |
| **Pengaturan**, kartu **Lisensi** | **Pengaturan > Lisensi** |
| **Pengaturan**, kartu **Pengaturan instalasi** | **Pengaturan > Server** |
| **Pengaturan**, kartu 2FA | **Pengaturan > Organisasi** |
| Menu **Kesehatan sistem** | **Pengaturan > Kesehatan sistem** |

Bahasa, tema, dan kepadatan tampilan ada di tombol **ID** (Preferensi) di kanan atas. Tombol **Keluar** ada di bagian bawah menu samping.

## Yang namanya berubah di layar

| Sebelumnya | Sekarang |
|---|---|
| Kode registrasi, sidik jari, dan alamat diisi satu per satu | Satu **Kode Koneksi** yang ditempel di MDM |
| Seat | Jatah perangkat |
| Void | Batalkan |
| Rekey | Ganti identitas server |
