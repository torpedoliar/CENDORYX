# Update APK agent Android ke Cendoryx 0.5.0 (versionCode 29)

- **Apakah saya perlu dokumen ini?** Ya, jika Anda ingin memperbarui aplikasi agen Android (`id.cendoryx.agent`) pada perangkat yang sudah terdaftar dari versi `0.4.0`, `0.3.0`, atau `0.2.9` ke **`0.5.0`** (`versionCode 29`). Perbarui server MDM lebih dulu, lalu aplikasi HP, baru terbitkan kiosk satu aplikasi. Dibanding 0.3.0, agen ini membuat kiosk satu aplikasi benar-benar mengunci, mempercepat perintah, serta memperbaiki status perintah perbarui aplikasi dan restart yang bisa tertahan, serta menolak menurunkan versinya sendiri.
- **Cadangan wajib:** Cadangkan server MDM (mencakup katalog APK dan sertifikat CA) sebelum mengunggah APK baru. Data konfigurasi pada perangkat (server dan kredensial) tetap utuh selama tanda tangan sertifikat APK sama.
- **Berapa layanan yang berhenti:** **0 layanan server** yang berhenti. Pada tiap perangkat Android, hanya proses aplikasi agen yang berhenti beberapa detik saat Android memasang versi baru.
- **Titik di mana masih bisa mundur:** Sebelum rollout dinaikkan (atau saat persentase rollout masih kecil), Anda dapat menurunkan rollout ke `0%`. Perangkat yang **sudah** terpasang versi `29` tidak dapat diturunkan *in-place* karena Android menolak penurunan `versionCode`; pengembalian membutuhkan reset perangkat atau build baru dengan `versionCode` lebih tinggi.

Catatan status uji 0.5.0: **APK rilis bertanda tangan (0.5.0, `versionCode 29`) diuji pada emulator Android 15** (bukan HP fisik) dengan server paket Docker 0.5.0: naik dari APK rilis 0.4.0 (`28`) lewat rollout 30% lalu 100%, perintah kunci saat unduhan 80 MB, lanjut unduhan 60 MB sesudah jaringan putus sebentar, filter web dan CPU menganggur (diukur lewat `/proc`, bukan baterai), jam lokasi, hapus data ditolak, restart + PIN, serta lepas dan daftar ulang lulus. **HP fisik, pendaftaran QR, HTTPS publik, dan pembaruan banyak HP sekaligus belum diuji.** Perbaikan utama di aplikasi HP: perintah kunci, hapus data, dan ganti sandi tidak lagi menunggu unduhan; unduhan bertahan saat jaringan putus sebentar (sampai sekitar 2 menit) dan dilanjutkan bila dikirim ulang (di jaringan sangat lambat dengan layar mati bisa berhenti sesudah 30 menit, kirim ulang untuk melanjutkan); filter web tidak lagi menguras baterai (masalah ini ada di 0.4.0, jadi disarankan memperbarui aplikasi HP); situs yang baru diblokir bisa masih terbuka beberapa menit bila baru saja diakses; lokasi menampilkan jam titik sebenarnya. Sesudah restart, HP yang memakai PIN atau sandi baru menerima perintah kunci atau hapus data setelah PIN diketik.

## 1. Prasyarat

- Berkas `01-INSTALLER/Agent/Android/cendoryx-agent-0.5.0.apk` (`versionCode = 29`, `versionName = "0.5.0"`).
- Ditandatangani dengan sertifikat rilis yang **sama persis** dengan 0.2.9 dan 0.3.0 (`CN=Cendoryx Release, OU=Mobile Device Management, O=Cendoryx, C=ID`, sidik jari SHA-256 diawali `5a239e5e...`). Perbedaan sertifikat akan memicu `INSTALL_FAILED_UPDATE_INCOMPATIBLE`, sedangkan perangkat *Device Owner* tidak dapat di-uninstall biasa.
- `versionCode` baru harus lebih tinggi (`29` lebih tinggi dari `28` di 0.4.0, `21` di 0.3.0, dan `20` di 0.2.9).
- Perangkat sudah terdaftar, kredensial valid, dan terhubung ke server MDM.
- Anda masuk ke dashboard MDM sebagai **admin instansi**. Server hanya menerima APK bertanda tangan skema v2 atau v3 (ukuran maksimal 100 MiB).

## 2. Cek versi saat ini

Lihat di dashboard: **Pengaturan**, **Server**, lalu **Pengaturan instalasi** dan **APK Agent** menampilkan versi yang saat ini ditawarkan. Untuk memeriksa langsung lewat ADB pada satu perangkat uji:

```powershell
adb shell dumpsys package id.cendoryx.agent | Select-String 'versionCode|versionName'
```

## 3. Cocokkan SHA-256 berkas APK

Berkas `01-INSTALLER\SHA256SUMS.txt` menyimpan jalur relatif dari folder `01-INSTALLER\`. Dari folder `40-Update\`:

```powershell
Get-FileHash -Algorithm SHA256 ..\01-INSTALLER\Agent\Android\cendoryx-agent-0.5.0.apk
Select-String -Path ..\01-INSTALLER\SHA256SUMS.txt -Pattern 'cendoryx-agent-0.5.0.apk'
```

Pastikan nilai `Hash` cocok persis dengan baris pada `SHA256SUMS.txt`. Untuk verifikasi tanda tangan manifest `r1`, lihat `../80-Verifikasi/71-Memverifikasi-Paket.md`.

## 4. Langkah pembaruan

### 4a. Unggah APK ke server MDM

**Penting:** nilai bawaan **Persentase pembaruan bertahap agent (%)** adalah **100%** (pada kanal **Stabil**). Jika Anda mengunggah APK sebelum mengatur persentase atau kanal, HP yang menghubungi server sesudah unggah akan langsung diperbarui. Ikuti urutan aman di bawah ini:

1. Buka dashboard MDM, **Pengaturan**, **Server**, lalu tab **Pembaruan**, bagian **Distribusi bertahap agent APK**.
2. Atur **Kanal pembaruan agent APK** (**Stabil** atau **Pilot**) dan **Persentase pembaruan bertahap agent (%)** (misalnya `0` atau persentase kecil untuk uji), lalu klik **Simpan**.
3. Pindah ke tab **APK Agent** (di dashboard sebelum 0.4.0: menu **Pengaturan**, kartu **Pengaturan instalasi**, **APK Agent**).
4. Pada **File APK agent**, pilih `cendoryx-agent-0.5.0.apk`.
5. Pada opsi **Tawarkan juga ke perangkat terdaftar**, pilih salah satu: **Ya, di kanal Stabil (perangkat memperbarui diri)**, **Hanya kanal Pilot**, atau **Tidak, hanya untuk QR baru**.
6. Klik **Unggah**. Server akan memvalidasi nama paket, `versionCode`, `versionName`, dan tanda tangan v2/v3.
7. Setelah perangkat uji berjalan normal, kembali ke tab **Pembaruan**, naikkan **Persentase pembaruan bertahap agent (%)** (atau ubah **Kanal pembaruan agent APK** ke **Stabil**), lalu klik **Simpan**.

### 4b. Perangkat memperbarui diri otomatis

1. Saat *heartbeat* (setiap 15 menit atau saat menekan **Sinkron sekarang**), server membalas instruksi pembaruan jika `versionCode` katalog lebih tinggi dan perangkat masuk persentase rollout.
2. Agen mengunduh APK, memverifikasi SHA-256, lalu memasang lewat `PackageInstaller` sebagai *Device Owner*. Proses agen mati sejenak saat pemasangan; bukti sukses terlihat pada *heartbeat* berikutnya yang melaporkan versi `0.5.0`.
3. Pembatas keamanan: maksimal 3 percobaan per `versionCode` dengan jeda 30 menit.

### 4c. Perangkat baru (QR/USB)

Perangkat baru atau perangkat setelah reset pabrik yang dipindai dengan QR dari dashboard otomatis mengunduh APK terbaru yang sudah diunggah.

### 4d. Pemasangan manual lewat ADB (lab/uji coba)

```powershell
adb install -r ..\01-INSTALLER\Agent\Android\cendoryx-agent-0.5.0.apk
adb shell dumpsys package id.cendoryx.agent | Select-String 'versionCode'
```

## 5. Verifikasi keberhasilan

- Perangkat melaporkan `versionCode=29` dan `versionName=0.5.0`.
- Di dashboard **Perangkat**, versi agen berubah menjadi `0.5.0` dengan waktu *heartbeat* kurang dari 20 menit.
- Riwayat rilis APK menampilkan `0.5.0` pada kanal yang Anda pilih.

## 6. Rollback dan pemulihan

- **Hentikan distribusi:** turunkan persentase rollout ke `0%` atau pindahkan kanal di dashboard.
- **Perangkat yang sudah ter-update:** tidak bisa turun otomatis. Jika wajib kembali ke `0.4.0` (`versionCode 28`), `0.3.0` (`21`), atau `0.2.9` (`20`), lakukan reset pabrik lalu daftarkan ulang dengan APK versi asal tersebut, atau terbitkan APK perbaikan dengan `versionCode` lebih tinggi dari `29`.
- Jika perangkat macet di status `401/403`, kredensial sudah tidak berlaku dan perangkat perlu didaftarkan ulang.

## 7. Masalah umum

| Gejala | Penyebab | Tindakan |
|---|---|---|
| `INSTALL_FAILED_UPDATE_INCOMPATIBLE` | Sertifikat APK berbeda | Gunakan APK dari kunci rilis resmi; jangan mencoba uninstall *Device Owner* |
| `INSTALL_FAILED_VERSION_DOWNGRADE` | `versionCode` lebih kecil atau sama | Gunakan APK dengan `versionCode` lebih tinggi |
| `not signed with APK Signature Scheme v2 or v3` | APK tanpa tanda tangan v2/v3 | Gunakan berkas APK rilis resmi |
| `not the Cendoryx agent` | Nama paket bukan `id.cendoryx.agent` | Pastikan memilih berkas APK agen yang benar |
| `apk must be at most 100 MiB` | Ukuran berkas melebihi 100 MiB | Periksa kembali berkas yang diunggah (ukuran normal sekitar 4 MB) |
| Perangkat belum mendapat pembaruan | Rollout `0%`, kanal tidak cocok, atau `versionCode` sama | Naikkan persentase dan periksa kanal perangkat |
| Pembaruan gagal berulang | Batas 3 percobaan / 30 menit habis | Perbaiki penyebab gagal, lalu terbitkan `versionCode` baru |
| Galat `401/403` | Kredensial perangkat tidak valid | Daftarkan ulang perangkat |
