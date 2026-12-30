# Mengaktifkan 2FA dengan kode QR di License Server

Panduan ini berlaku untuk ketiga cara pemasangan License Server (Windows MSI, Linux, dan Docker). License Server mewajibkan **autentikasi dua faktor (2FA)**, di layar disebut **kode pengaman**, menggunakan kode sekali pakai 6 digit (**TOTP**) dari aplikasi autentikator di ponsel (seperti Google Authenticator atau Microsoft Authenticator) bagi akun pemilik (*owner*) maupun operator.

Setiap layar yang menampilkan kunci teks (*secret*) juga menampilkan **kode QR** di sampingnya. Kode QR dibuat langsung di dalam peramban Anda (*offline*), sehingga server tanpa koneksi internet tetap dapat menampilkannya.

## 1. Tempat kode QR muncul

| Layar | Kapan |
|---|---|
| Setup awal, **Langkah 1 Akun Pemilik** | mendaftarkan kode pengaman akun Pemilik |
| **Pasang kode pengaman (wajib)** | akun yang belum punya kode pengaman saat masuk pertama |
| **Pengaturan**, **Keamanan**, kartu **Kode pengaman saya** | Pemilik yang melewati kode pengaman saat setup |
| **Pengaturan**, **Keamanan**, **Tambah Operator** atau **Daftar Operator** (**Pasang kode pengaman**) | menambah atau memasang untuk operator |

## 2. Langkah memindai kode QR

1. Buka aplikasi pengaman di ponsel (Google Authenticator, Microsoft Authenticator, atau sejenisnya).
2. Pilih **Scan QR code** / **Pindai kode QR**, lalu arahkan kamera ke kode QR di layar komputer.
3. Bila kamera tidak bisa membaca layar, pilih ketik manual di aplikasi, lalu masukkan deretan teks rahasia yang tampil di dekat kode QR.
4. Aplikasi menampilkan kode 6 angka yang berubah tiap 30 detik. Ketik di layar, lalu tekan tombol verifikasi (misalnya **Verifikasi & aktifkan**).
5. Sesudah aktif, sesi Anda bisa diakhiri. Masuk lagi dengan email, kata sandi, dan kode 6 angka. Satu kode hanya bisa dipakai sekali; bila ditolak, tunggu kode berikutnya.

Simpan teks rahasia itu di tempat aman di luar server (misalnya brankas kata sandi), untuk berjaga bila ponsel hilang.

## 3. Saat setup awal

Kotak **Akun Pemilik wajib memakai kode 6 angka dari aplikasi pengaman** sudah tercentang. Ada pilihan **Lewati untuk sekarang**, tetapi **tidak disarankan**: selama kode pengaman belum aktif, tindakan sensitif (paket pemulihan, ganti kunci, ganti identitas server, dan mengatur akun lain) tetap terkunci.

## 4. Operator

- **Operator baru:** saat Pemilik menambahkannya, kode QR operator itu hanya tampil satu kali. Operator memindainya saat itu juga.
- **Operator kehilangan ponsel:** Pemilik menekan **Reset kode pengaman** di **Daftar Operator**, lalu mengisi kata sandi dan kode Pemilik. Operator memasang kode pengaman baru saat masuk berikutnya. Teks rahasia lama tidak bisa ditampilkan lagi.

## 5. Cara memastikan berhasil

- Saat masuk lagi, License Server meminta kode 6 angka.
- **Daftar Operator** menunjukkan kode pengaman sudah aktif untuk akun itu.
- Reset dan perubahan lain tercatat di **Pengaturan**, **Riwayat aktivitas**.

## 6. Bila ada kendala

| Yang terjadi | Yang dilakukan |
|---|---|
| Kode QR tidak terbaca kamera | Perbesar tampilan peramban, atau ketik teks rahasia secara manual. |
| Kode 6 angka selalu ditolak | Aktifkan tanggal dan waktu otomatis di ponsel, pastikan jam server benar, lalu pakai kode yang baru muncul. |
| Ponsel hilang | Minta Pemilik lain mereset. Bila tidak ada Pemilik lain, pulihkan server dari cadangan beserta Paket Pemulihan. |
| Tombol tindakan sensitif terkunci | Aktifkan dulu di **Pengaturan**, **Keamanan**, **Kode pengaman saya**. Pesan di layar menyebut syarat yang belum dipenuhi. |
