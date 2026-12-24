# Mengaktifkan 2FA dengan kode QR di License Server

Panduan ini berlaku untuk ketiga cara pemasangan License Server (Windows MSI, Linux, dan Docker). Konsol License Server mewajibkan **autentikasi dua faktor (2FA)** menggunakan kode sekali pakai 6 digit (**TOTP**) dari aplikasi autentikator di ponsel (seperti Google Authenticator atau Microsoft Authenticator) bagi akun pemilik (*owner*) maupun operator.

Setiap layar yang menampilkan kunci teks (*secret*) juga menampilkan **kode QR** di sampingnya. Kode QR dibuat langsung di dalam peramban Anda (*offline*), sehingga server tanpa koneksi internet tetap dapat menampilkannya.

## 1. Tempat kode QR muncul

| Layar | Waktu kemunculan |
|---|---|
| Wizard setup pertama | Saat mendaftarkan 2FA TOTP untuk akun pemilik (*owner*) |
| Pendaftaran mandiri | Saat akun lama yang belum memiliki 2FA pertama kali masuk |
| Menu **Pengaturan**, bagian **Keamanan 2FA saya** | Saat pemilik mengaktifkan 2FA untuk akunnya sendiri |
| Menu **Keamanan**, aktivasi 2FA | Saat mengaktifkan 2FA untuk operator yang sudah ada |
| Menu **Keamanan**, operator baru | Saat menambahkan operator baru dengan 2FA |

## 2. Langkah memindai kode QR

1. Buka aplikasi autentikator di ponsel Anda (Google Authenticator, Microsoft Authenticator, atau sejenisnya).
2. Pilih tombol tambah atau **Scan QR code** / **Pindai kode QR**, lalu arahkan kamera ke kode QR di layar komputer.
3. Jika kamera ponsel tidak bisa membaca layar, pilih opsi ketik manual di aplikasi lalu masukkan deretan teks **secret** yang tampil di bawah kode QR.
4. Aplikasi akan menampilkan kode 6 digit yang berubah setiap 30 detik. Ketik kode tersebut ke kolom verifikasi di layar, lalu klik tombol verifikasi atau aktifkan.
5. Setelah 2FA aktif, sesi Anda saat ini akan diakhiri otomatis. Masuk kembali menggunakan email, kata sandi, dan kode 6 digit dari ponsel.

Peringatan cadangan: catat dan simpan teks **secret** di tempat aman di luar server (misalnya brankas kata sandi atau catatan fisik terkunci) untuk berjaga-jaga jika ponsel autentikator hilang. Jangan menyimpannya di dalam server.

## 3. Saat menjalankan wizard setup pertama

1. Buat akun pemilik (*owner*) dengan memasukkan email dan kata sandi.
2. Pada bagian **2FA TOTP Wajib untuk akun Owner**, layar menampilkan kode QR dan teks *secret*.
3. Pindai kode QR mengikuti bagian 2, masukkan kode 6 digit, lalu lanjutkan ke tahap berikutnya.
4. Selesaikan pengaturan kunci otoritas: untuk server baru pilih **Opsi A: Unduh Paket Pemulihan Baru** dan simpan berkasnya secara offline; untuk server pengganti atau pemulihan bencana pilih **Opsi B: Pulihkan dari Paket Pemulihan Lama (DR)** (baca `../00-Panduan/Memahami-Kunci.md`).
5. Anda dapat memilih **Lewati untuk sekarang**, tetapi hal ini **tidak disarankan**. Selama 2FA belum aktif, seluruh operasi sensitif (seperti ekspor Paket Pemulihan, rotasi kunci, *rekey*, dan pengelolaan 2FA akun lain) tetap dikunci oleh sistem.

## 4. Pengaturan 2FA untuk operator

- **Operator baru:** saat pemilik membuat akun operator baru, kode QR untuk operator tersebut hanya tampil satu kali. Operator wajib memindainya saat masuk pertama kali.
- **Operator kehilangan akses 2FA:** pemilik lain dapat meresetnya dari menu **Keamanan**, bagian daftar **Operator**, melalui aksi reset 2FA (`reset_2fa`). Tindakan ini memerlukan konfirmasi keamanan (*step-up*, yakni kata sandi dan kode 2FA pemilik). Kunci *secret* lama tidak pernah ditampilkan kembali ke layar.

## 5. Cara memastikan 2FA berhasil aktif

- Saat masuk kembali, konsol meminta kode 6 digit dari aplikasi autentikator.
- Pada menu **Keamanan**, daftar **Operator** menampilkan status 2FA aktif untuk akun terkait.
- Jika pernah dilakukan reset, menu **Log Audit** mencatat entri `operator.2fa_reset`.

## 6. Jika mengalami kendala

| Gejala | Tindakan |
|---|---|
| Kode QR tidak terbaca kamera | Perbesar tampilan peramban, atau masukkan teks **secret** secara manual ke aplikasi autentikator. |
| Kode 6 digit selalu ditolak | Periksa pengaturan tanggal dan waktu otomatis di ponsel Anda (jam yang meleset membuat kode tidak cocok), lalu masukkan kode terbaru yang baru muncul. |
| Perangkat 2FA hilang total | Minta pemilik lain mereset 2FA dari menu **Keamanan**. Jika tidak ada pemilik lain, hubungi operator untuk memulihkan server dari cadangan database beserta Paket Pemulihan. |
| Operasi sensitif tidak dapat diklik | Aktifkan 2FA terlebih dahulu melalui menu **Pengaturan**, bagian **Keamanan 2FA saya**. Pesan di layar menjelaskan syarat yang masih belum terpenuhi. |
