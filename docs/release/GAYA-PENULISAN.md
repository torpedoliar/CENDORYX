# Gaya penulisan dokumentasi rilis Cendoryx

Aturan ini berlaku mulai rilis 0.3.0 untuk semua berkas di `docs/release/<versi>/`, kecuali `40-Update/Temuan-Update-<versi>.md` yang menyimpan catatan teknis pengujian.

## 1. Pembaca sasaran (orang awam)
Tulis untuk pembaca yang terbiasa memakai Windows sehari-hari, tetapi belum tentu pernah membuka PowerShell atau terminal, mengatur jaringan, atau menggunakan Docker, dan tidak membaca kode sumber kami. Gunakan bahasa Indonesia baku yang wajar, sapaan **Anda**, serta kalimat lengkap dan aktif. Nadanya profesional dan lugas, bukan bahasa iklan maupun obrolan.

## 2. Struktur wajib setiap dokumen
- **Pembuka dokumen:** jelaskan untuk siapa dokumen ini, hasil akhirnya, dan apa yang harus disiapkan. Cantumkan perkiraan waktu hanya jika ada dasar pengujian.
- **Cara membuka alat:** saat alat dipakai pertama kali di tiap dokumen, tulis cara membukanya (misalnya menekan tombol Start Windows, mengetik `PowerShell`, klik kanan, lalu pilih **Run as administrator**, atau masuk ke server Linux lewat SSH), folder tempat perintah dijalankan, serta bagian yang harus diganti dengan data milik pembaca.
- **Satu langkah satu tindakan:** jelaskan apa yang dilakukan, alasan bila belum jelas, perintah atau nama tombol persis seperti di antarmuka, arti hasil perintah (ciri keluaran yang benar dan yang salah; contoh literal hanya bila terverifikasi dari kode atau skrip), dan tindakan bila hasilnya berbeda.
- **Istilah teknis:** jelaskan dengan bahasa sehari-hari saat pertama kali muncul di tiap dokumen, karena pembaca dapat langsung membuka satu dokumen saja. Gunakan satu istilah yang sama untuk satu hal di seluruh paket.
- **Keterlibatan tim lain:** bila suatu langkah memerlukan keahlian khusus (DNS, sertifikat TLS, router, atau *reverse proxy*), sebutkan secara terbuka dan tuliskan data apa yang harus diminta dari tim jaringan.
- **Peringatan:** tempatkan tepat sebelum langkah berisiko beserta akibatnya. Jangan menumpuk kotak peringatan di awal.
- **Langkah panjang di tabel:** pecah sel tabel yang memuat banyak langkah menjadi langkah bernomor di luar tabel.
- **Detail bukan pengulangan:** tambah kejelasan yang membantu tindakan, jangan memanjangkan kalimat tanpa informasi baru.

## 3. Rujukan penyuntingan akhir (`humanizer` v5.0.2)
Setelah semua detail teknis dipastikan dari skrip, kode, atau antarmuka, lakukan penyuntingan akhir merujuk prinsip [humanizer v5.0.2](https://github.com/blader/humanizer) (lisensi MIT). Penyuntingan tidak boleh menghapus langkah, syarat, peringatan, atau status uji.

Pola tulisan otomatis yang paling sering muncul di dokumen kita:
- **Menjelaskan dokumen, bukan isinya:** "Tabel berikut digunakan untuk...", "Nilai ini ditulis otomatis oleh skrip perakit." Hapus bila sudah jelas.
- **Penekanan tebal berlebihan:** pakai huruf tebal hanya untuk nama tombol, label antarmuka, atau peringatan penting.
- **Panah dan tanda hubung panjang:** ganti `→` atau `—` berantai dengan kata biasa ("buka menu **Pengaturan**, lalu pilih **Lisensi**").
- **Kontras buatan dan pembuka panggung:** "bukan sekadar X, melainkan Y", "penting untuk dicatat", atau tiga kata sifat berderet. Langsung tulis fakta atau tindakannya.
- **Pengulangan judul dan penutup klise:** jangan mengulang judul di kalimat pertama atau menambah simpulan kosong.

## 4. Batas isi dan integritas
- Jangan menulis hash commit, nama fungsi, path sumber repo, atau label internal seperti `[Dari skrip]` dan `[Terverifikasi]` di panduan pelanggan. Simpan catatan itu di `40-Update/Temuan-Update-<versi>.md`.
- Status "belum diuji di mesin nyata" disampaikan jujur satu kali dengan kalimat biasa.
- Pertahankan blok kode, kode inline, perintah, path, port, nama berkas, versi, hash, tautan, dan penanda `<!-- CHECKSUM-TABLE -->`. Bila menemukan perintah yang keliru, laporkan beserta buktinya dan jangan menggantinya diam-diam.

## 5. Contoh sebelum dan sesudah

### Contoh 1: membuka alat dan menjelaskan hasil (`10-Instalasi-MDM-Windows-MSI.md`)
- **Sebelum:** "Jalankan `Get-FileHash -Algorithm SHA256 .\cendoryx-server-0.3.0-x64.msi`. Hash harus sama."
- **Sesudah:** "Tekan tombol Start, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator**. Pindah ke folder berkas installer, lalu jalankan perintah tersebut. Bandingkan teks huruf dan angka pada kolom `Hash` dengan baris `cendoryx-server-0.3.0-x64.msi` di `SHA256SUMS.txt`. Keduanya harus persis sama; jika berbeda, salin ulang berkas dari media rilis."

### Contoh 2: navigasi antarmuka (`00-MULAI-DI-SINI.md`)
- **Sebelum:** "**Pengaturan → Lisensi**: status lisensi (aktif / belum berlisensi)."
- **Sesudah:** "Buka menu **Pengaturan**, lalu pilih **Lisensi** untuk melihat apakah statusnya aktif atau menunggu lisensi."

### Contoh 3: peringatan sebelum risiko (`10-Instalasi-MDM-Windows-MSI.md`)
- **Sebelum:** "EDR/AV: izinkan `C:\Program Files\Cendoryx\` sebelum instalasi (kalau tidak: error 1603)."
- **Sesudah:** "Sebelum menjalankan installer, tambahkan pengecualian untuk folder `C:\Program Files\Cendoryx\` pada antivirus atau EDR server. Jika folder itu diblokir saat pemasangan, Windows Installer akan berhenti dengan kode kesalahan 1603 dan layanan tidak terpasang."
