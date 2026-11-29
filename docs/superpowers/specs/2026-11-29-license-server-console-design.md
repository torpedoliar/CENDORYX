# Rework konsol Cendoryx License Server

## Tujuan

Owner dan operator bisa menerbitkan lisensi pertama tanpa menebak urutan menu atau mengedit JSON manual. Seluruh konsol setelah login terasa satu produk dengan dashboard MDM. API, database, aturan penerbitan, batas hak akses, dan kunci yang sudah terpasang tetap sama. Wizard setup dan login tidak dirombak pada tahap ini.

## Pendekatan

- Ganti tema saja: perubahan kecil, tetapi tidak menyelesaikan kebingungan saat daftar kosong atau saat harus memilih metode lisensi.
- **Pilihan yang disepakati: rapikan navigasi dan alur kerja sekaligus.** Pertahankan konsol HTML/CSS/JS yang ditanam di binary Go dan pakai pola visual Cendoryx yang sudah disetujui. Tidak perlu frontend kedua atau dependensi dari internet.

## Navigasi dan halaman awal

- Ikuti `DESIGN.md`: permukaan hangat, aksi utama graphite, safety yellow hanya untuk penanda bermakna, status dengan teks. Sidebar ringkas di layar sempit; seluruh navigasi dan formulir bisa dipakai dengan keyboard. Pakai aset font lokal, bukan CDN.
- **Operasional:** Ringkasan, Pelanggan, Instalasi, Lisensi. **Administrasi:** Operator, Kunci Otoritas, Rilis, Pengaturan, Log Audit. Terapkan visibilitas sesuai izin yang sudah ada; jangan anggap menyembunyikan tombol sebagai pengganti otorisasi server.
- Ringkasan menonjolkan **Terbitkan Lisensi** bagi role yang boleh menerbitkan. Kalau belum ada pelanggan, langkah pertama adalah **Tambah pelanggan**. Kalau belum ada instalasi, jelaskan bahwa instalasi online muncul setelah aktivasi, bukan saat pelanggan ditambahkan. Bedakan data kosong dari gagal dimuat. Jangan tampilkan angka contoh sebagai data nyata.

## Alur penerbitan

1. Dari **Terbitkan Lisensi**, pilih **Kode aktivasi** jika MDM dapat menjangkau License Server, atau **File offline** jika MDM terisolasi.
2. Pilih pelanggan dan isi edisi, batas perangkat, serta masa berlaku sesuai pilihan yang sudah didukung. Untuk kode, bedakan waktu penggunaan kode sekali pakai dari masa berlaku lisensi. Untuk offline, unggah file permintaan yang diunduh dari **Pengaturan > Lisensi** di MDM; tempel JSON tersedia sebagai opsi lanjutan. File salah atau permintaan yang ditolak harus memberi pesan yang bisa ditindaklanjuti.
3. Tampilkan hasil: **Salin kode** atau **Unduh lisensi**, plus langkah singkat bagi pelanggan. Kode utuh tidak disimpan di riwayat tampilan. Riwayat dan tindakan yang sudah tersedia tetap dapat diakses dari halaman Lisensi. Jangan tampilkan sukses sebelum API mengonfirmasi.

## Halaman pendukung

Pelanggan dan Instalasi menampilkan langkah berikutnya ketika kosong. Daftar Operator, Kunci Otoritas, Rilis, Pengaturan, dan Log Audit memakai pola tabel, status, formulir dan umpan balik yang sama. Pengaturan dipisah secara visual menurut topik. Rotasi, pencabutan, dan aksi berisiko tidak dipromosikan sebagai aksi rutin; pertahankan konfirmasi dan izin yang berlaku. Tidak ada migrasi, perubahan pola kepercayaan kunci, atau perubahan pada instalasi lokal pengguna.

## Bukti penerimaan

Uji desktop dan layar sempit, navigasi keyboard, keadaan awal kosong, gagal muat, formulir salah, serta respons sukses online dan offline di lingkungan uji. Pastikan viewer tidak mendapat aksi penerbitan, operator tetap mendapat aksi yang diizinkan, dan tindakan khusus owner tetap khusus owner. Jalankan tes Go relevan dan cek bahwa UI tetap bisa dilayani dari binary tanpa jaringan eksternal. Uji tidak boleh menerbitkan lisensi atau merotasi kunci pada instalasi pengguna.
