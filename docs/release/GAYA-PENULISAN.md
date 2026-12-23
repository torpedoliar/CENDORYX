# Gaya penulisan dokumentasi rilis Cendoryx

Aturan ini berlaku mulai rilis 0.3.0 untuk semua berkas di `docs/release/<versi>/`, kecuali `40-Update/Temuan-Update-<versi>.md` yang menyimpan catatan teknis pengujian.

## 1. Pembaca dan nada
Tulis untuk admin IT pelanggan yang menguasai dasar Windows atau Linux, belum mengenal Cendoryx, dan tidak membaca kode sumber. Gunakan bahasa Indonesia baku yang wajar, sapaan **Anda**, serta kalimat lengkap dan aktif. Nada penulisan adalah dokumentasi teknis yang lugas, bukan bahasa iklan maupun obrolan.

## 2. Struktur wajib
- **Pembuka dokumen:** sebutkan untuk siapa dokumen ini, hasil akhirnya, dan apa yang perlu disiapkan. Cantumkan perkiraan waktu hanya jika ada dasar pengujian.
- **Setiap langkah:** satu langkah untuk satu tindakan. Jelaskan apa yang dilakukan, alasan bila belum jelas, perintah atau nama tombol persis seperti di antarmuka, hasil yang seharusnya terlihat, dan tindakan jika hasilnya berbeda.
- **Istilah teknis:** jelaskan singkat saat pertama muncul (*reverse proxy*, *fingerprint*, *step-up*, paket pemulihan) dan gunakan satu istilah yang konsisten di semua dokumen.
- **Peringatan:** taruh tepat sebelum langkah yang berisiko beserta akibatnya, bukan ditumpuk di awal dokumen.

## 3. Rujukan penyuntingan akhir (`humanizer` v5.0.2)
Setelah semua detail teknis dipastikan dari skrip, kode, atau antarmuka, lakukan penyuntingan akhir merujuk prinsip [humanizer v5.0.2](https://github.com/blader/humanizer) (lisensi MIT). Penyuntingan tidak boleh menghapus langkah, syarat, peringatan, atau status uji.

Pola khas tulisan otomatis yang paling sering muncul di dokumen kita:
- **Menjelaskan dokumen, bukan isinya:** "Tabel berikut digunakan untuk...", "Nilai ini ditulis otomatis oleh skrip perakit." Hapus bila tabel atau konteksnya sudah jelas.
- **Penekanan tebal berlebihan:** menebalkan awal setiap butir daftar padahal kalimatnya sudah pendek. Pakai tebal hanya untuk nama tombol, label antarmuka, atau peringatan penting.
- **Tanda hubung panjang dan panah sebagai pengganti kata:** mengganti alur navigasi dengan `→` atau menyambung tiga klausa dengan `—`. Tulis dengan kata biasa ("buka menu **Pengaturan**, lalu pilih **Lisensi**").
- **Kontras buatan dan pembuka panggung:** "bukan sekadar X, melainkan Y", "penting untuk dicatat", atau tiga kata sifat berderet. Langsung sebutkan fakta atau tindakan yang dibutuhkan pembaca.
- **Pengulangan judul dan penutup klise:** mengulang judul di kalimat pertama bagian, atau menambahkan kalimat simpulan yang hanya mengulang paragraf sebelumnya.

## 4. Batas isi dan integritas
- Jangan mencantumkan hash commit, nama fungsi, path sumber repo, atau label internal seperti `[Dari skrip]` dan `[Terverifikasi]` di panduan pelanggan. Pindahkan informasi itu ke `40-Update/Temuan-Update-<versi>.md`.
- Status "belum diuji di mesin nyata" cukup ditulis jujur satu kali dengan kalimat biasa.
- Pertahankan blok kode, kode inline, perintah, path, port, nama berkas, versi, hash, tautan, dan penanda `<!-- CHECKSUM-TABLE -->`. Jika menemukan perintah yang keliru, laporkan beserta buktinya dan jangan menggantinya diam-diam.

## 5. Contoh sebelum dan sesudah

### Contoh 1: langkah verifikasi (`10-Instalasi-MDM-Windows-MSI.md`)
- **Sebelum:** "Hash harus sama. MSI belum ditandatangani Authenticode (`NotSigned`) di rilis ini; hash adalah pemeriksaan utama."
- **Sesudah:** "Bandingkan keluaran perintah pertama dengan baris `cendoryx-server-0.3.0-x64.msi` pada `SHA256SUMS.txt`. Keduanya harus sama. Karena installer Windows pada rilis ini belum memakai tanda tangan Authenticode (`NotSigned`), pemeriksaan SHA-256 menjadi cara utama untuk memastikan berkas utuh."

### Contoh 2: navigasi antarmuka (`00-MULAI-DI-SINI.md`)
- **Sebelum:** "**Pengaturan → Lisensi**: status lisensi (aktif / belum berlisensi)."
- **Sesudah:** "Buka menu **Pengaturan**, lalu pilih bagian **Lisensi** untuk memeriksa apakah status terbaca aktif atau menunggu lisensi."

### Contoh 3: peringatan sebelum risiko (`10-Instalasi-MDM-Windows-MSI.md`)
- **Sebelum:** "EDR/AV: izinkan `C:\Program Files\Cendoryx\` sebelum instalasi (kalau tidak: error 1603)."
- **Sesudah:** "Sebelum menjalankan installer, tambahkan pengecualian untuk folder `C:\Program Files\Cendoryx\` di antivirus atau EDR server Anda. Jika folder ini diblokir saat pemasangan berjalan, Windows Installer akan berhenti dengan kode kesalahan 1603."
