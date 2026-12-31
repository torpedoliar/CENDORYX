# Memperbarui server lewat dashboard (Cendoryx 0.6.0)

Panduan ini dibuat untuk staf kantor dan admin dashboard yang bukan tim IT. Mulai versi **0.6.0**, seluruh pembaruan server dilakukan langsung dari layar dashboard tanpa membuka terminal.

Hasil akhirnya: server memakai versi terbaru, atau jika terjadi kendala, layar menjelaskan apakah server sudah kembali ke versi lama atau memerlukan bantuan penyedia layanan. Sebelum mulai, siapkan akun **admin server** dan pastikan komputer server tetap menyala sampai selesai.

> **Penting sebelum naik dari 0.5.0 atau 0.4.0 ke 0.6.0:** lompatan ini masih memakai mesin pembaru lama. Buat **cadangan penuh** terlebih dahulu, pastikan ruang kosong disk server minimal **5 GB**, dan jangan mematikan komputer server selama pembaruan berjalan. Jika listrik padam di tengah pembaruan ini, jangan mencoba memasang ulang sendiri; segera hubungi penyedia layanan Anda.

> **Urutan wajib:** penyedia layanan harus memperbarui **License Server ke 0.6.0 terlebih dahulu**, baru server MDM.

> **Catatan pengguna Docker:** jika server Anda berjalan di Docker, layar dashboard hanya menampilkan informasi versi baru dan kontak penyedia layanan (**Pembaruan server ini**). Tidak ada tombol **Periksa**, **Pilih waktu**, unggah berkas, maupun **Rollback**. Hubungi penyedia layanan Anda untuk jadwal pembaruan. *(Pada server non-Docker, kontak penyedia dan nomor pemasangan kini juga tampil di layar bantuan, pemeriksaan, halaman menunggu, laporan gagal, riwayat, dan spanduk **Beranda** — tetap tersedia meski License Server sedang tidak terjangkau.)*

**Status pengujian:**
- **Linux offline (peramban Chrome & API):** jalur berkas sukses, gagal migrasi, cek cadangan, unduh laporan, lanjut memperbarui dari hasil lama, dan pengiriman laporan gagal ke License Server 0.6.0 uji **lulus**. Kontak penyedia serta tombol **Periksa lagi** sesudah hasil tidak jadi mulai lulus uji otomatis layar (`1280` dan `390` px, ID dan EN) serta pemeriksaan server, tetapi belum diulang manual di peramban Linux nyata.
- **VM Windows 11 (jalur API & pemulih boot):** jalur berhasil `0.4.0`/`0.5.0`/`0.6.0`, gagal migrasi, rollback dashboard, jadwal, berkas palsu, dan pembaruan daring dari License Server uji **lulus**. Kasus layanan tidak sehat sesudah mulai (`503`) dan listrik padam saat `verify`, `backup`, `install`, `migrate`, `check`, dan `RunSetup` **sudah diperbaiki** dan lulus uji ulang di VM dengan pemulih boot otomatis. *(Batas jujur: bila paket salah identitas atau berkas rusak tanpa salinan sah, layar menampilkan bantuan untuk menghubungi penyedia; perlindungan ini hanya berlaku setelah pembaru 0.6.0 terpasang, bukan saat memasang 0.6.0 dari 0.5.0.)*
- **Belum diuji:** disk penuh tepat saat `pg_dump` Windows, layar K9 langsung di Windows nyata (baru diuji di Chrome Linux + jalur API Windows), laporan ke License Server dari Windows nyata, jadwal/batal dan klik **Rollback** lewat layar Chrome Linux nyata, **Windows Server**, **HP fisik**, **pendaftaran QR**, **lisensi resmi**, `arm64`/Linux `online`, dan **paket akhir 0.6.0** (pasang baru, pembaruan, rollback). Rincian ada di [Temuan-Update-0.6.0.md](Temuan-Update-0.6.0.md).

## Yang berubah di 0.6.0

- Pembaruan dipandu **empat langkah**: **Periksa**, **Pilih waktu**, **Berjalan**, dan **Selesai**.
- Fitur **pasang otomatis tiap malam dihapus**. Mulai 0.6.0, tidak ada versi baru yang terpasang sendiri tanpa persetujuan Anda.
- Pengaturan **Jam pembaruan** (bawaan 01.00 sampai 04.00 zona waktu lokal, misalnya WIB) menjadi satu-satunya jadwal untuk pilihan **Malam ini**.
- Jika pembaruan gagal, layar menjelaskan penyebabnya dengan bahasa biasa dan menyediakan tombol **Unduh laporan** yang tidak memuat data HP maupun karyawan.
- Jika server memakai Windows 0.2.6 sampai 0.5.0 dan cadangan dari dashboard pernah gagal karena sandi berisi garis miring (`/`), masalah itu otomatis diperbaiki saat naik ke 0.6.0.

## Cara membuka halaman pembaruan

1. Masuk ke dashboard MDM memakai akun **admin server**.
   - **Hasil:** menu utama tampil di layar.
2. Buka menu **Pengaturan**, pilih **Server**, lalu buka tab **Pembaruan** di kartu **Pengaturan instalasi**. (Pada versi lama sebelum 0.5.0, buka **Pengaturan**, cari kartu **Pengaturan instalasi**, lalu pilih **Pembaruan**. Sesudah naik dari **0.5.0** ke **0.6.0**, muat ulang halaman peramban agar tampilan 0.6.0 muncul.)
   - **Hasil:** bila ada versi baru, layar menampilkan **Versi \<versi\>**, label **Siap dipasang**, dan daftar perubahan. Bila sudah terbaru, layar menulis **Server Anda sudah versi terbaru.**
3. Jika yang tampil adalah **Pembaruan keamanan penting**, sebaiknya pasang hari ini.
4. Untuk menunda, tekan **Nanti saja**. Tidak ada yang berubah di server.

Jika server tidak punya sambungan internet, tekan **Server tidak punya internet?** di layar awal, lalu ikuti bagian **Memasang dari berkas tanpa internet** di bawah.

## Empat langkah memperbarui server (mulai 0.6.0)

### Langkah 1: Periksa

1. Tekan tombol **Perbarui**.
   - **Hasil:** layar berpindah ke **Periksa sebelum mulai**. Menekan tombol ini belum mengubah apa pun di server.
2. Tunggu pemeriksaan lima hal berikut selesai:
   - **Ruang penyimpanan:** apakah ruang kosong server cukup. Jika belum cukup, pesan menyebutkan disk mana yang kurang (**Disk tempat data**, **Disk tempat program**, **Disk tempat berkas sementara**, atau **Disk database**).
   - **Cadangan:** apakah ada cadangan yang berhasil dibuat dalam 24 jam terakhir. Bila lebih dari sehari, cadangan baru akan dibuat otomatis tepat sebelum pembaruan dimulai.
   - **Lisensi:** apakah lisensi aktif dan mencakup versi baru ini.
   - **Koneksi ke pusat pembaruan:** apakah server bisa menjangkau License Server dan jam server sudah benar. (Muncul **Tidak perlu** bila memasang dari berkas.)
   - **Layanan pembaru:** apakah program pembantu pembaruan siap bekerja.
3. Periksa warna status tiap baris:
   - **Siap:** tidak perlu tindakan.
   - **Belum siap:** tekan **Lihat langkah** di baris itu untuk membereskannya, lalu tekan **Periksa lagi**.
4. Bila tombol lanjut masih tersembunyi, bereskan baris yang **Belum siap**:
   - **Ruang penyimpanan penuh:** tekan **Hapus cadangan lama**, baca ringkasannya, lalu tekan **Ya, hapus N cadangan lama** (3 terbaru selalu disimpan).
   - **Cadangan gagal atau belum ada:** tekan **Buat cadangan sekarang** dan tunggu sampai berhasil. Jika tetap gagal (**Cadangan tetap belum berhasil. Hubungi penyedia layanan Anda.**), layar menampilkan kontak penyedia layanan (bila diisi di License Server) dan **Nomor pemasangan** Anda.
   - **Lisensi habis atau tidak mencakup versi baru:** layar menampilkan **Hubungi penyedia layanan Anda dan minta perpanjangan.**, **Setelah mereka mengabari, tekan Periksa lagi.**, kontak penyedia layanan (bila tersedia), **Nomor pemasangan: `CDX-XXXX-XXXX`**, dan tombol **Salin nomor pemasangan**.
   - **Koneksi putus:** periksa kabel jaringan atau Wi-Fi komputer server, lalu tekan **Coba sambungkan lagi**. Jika memang tanpa internet, tekan **Pakai cara tanpa internet**.
   - **Jam server salah:** minta pengelola komputer server membetulkan tanggal dan jam, lalu tekan **Periksa lagi**.
   - **Layanan pembaru tidak menjawab:** mulai ulang (*Restart*) komputer server dari menu daya, tunggu beberapa menit, lalu buka halaman ini dan tekan **Periksa lagi**. Jika tetap sama, layar menampilkan kontak penyedia layanan dan **Nomor pemasangan** Anda.
5. Setelah semua baris bertuliskan **Siap** (atau **Tidak perlu**), tekan **Lanjut pilih waktu**.
   - **Hasil:** layar berpindah ke pilihan waktu pemasangan.

### Langkah 2: Pilih waktu

1. Baca kotak **Yang mati selama pembaruan**:
   - Dashboard tidak bisa dibuka sementara.
   - Anda tidak bisa mengirim perintah ke HP atau menambah HP baru selama pemasangan.
   - **HP karyawan tetap bisa dipakai** dan tetap memakai aturan terakhir. HP menyambung lagi sendiri setelah server menyala.
2. Pilih salah satu waktu:
   - **Malam ini, 01.00–04.00** (**Disarankan**): server memasang sendiri saat jam kantor sepi. Anda tidak perlu menunggu. Biarkan komputer server tetap menyala.
   - **Sekarang**: pemasangan dimulai begitu Anda menyetujui.
   - *(Jam **Malam ini** mengikuti pengaturan **Jam pembaruan**. Bila jam server selisih lebih dari 5 menit saat memasang tanpa internet, pilihan malam ini dikunci sampai jam dibetulkan.)*
3. Centang **Saya setuju memasang versi \<versi\>.**
4. Tekan **Setuju dan jadwalkan** (untuk malam ini) atau **Setuju dan mulai** (untuk sekarang).
   - **Hasil untuk malam ini:** layar menampilkan **Dijadwalkan malam ini**. Anda boleh menutup halaman atau menekan **Ke Beranda**. Selama belum mulai, Anda masih bisa menekan **Ubah waktu** atau **Batalkan jadwal**. Jika server mati melewati akhir jadwal, pemasangan dibatalkan dan Anda diberi pengingat besok pagi (tidak digeser otomatis).
   - **Hasil untuk sekarang:** layar langsung masuk ke langkah **Berjalan**.

### Langkah 3: Berjalan

1. Layar menampilkan kemajuan lima tahap (**Langkah 1 dari 5** sampai **5 dari 5**):
   1. **Memeriksa berkas resmi:** memastikan berkas asli dan utuh.
   2. **Menyimpan cadangan:** menyalin data sebelum apa pun diubah. **Di Linux (mulai mesin pembaru 0.6.0), dashboard mulai berhenti sejak tahap ini** (meski teks di layar menyebut tahap 3) agar data yang masuk selama pencadangan tidak hilang bila pemulihan diperlukan.
   3. **Memasang versi baru:** mengganti berkas program. Pada lompatan dari 0.5.0/0.4.0 dan di Windows, dashboard mulai tidak bisa dibuka pada tahap ini.
   4. **Menyesuaikan data:** menyiapkan data untuk versi baru.
   5. **Menyalakan dan memeriksa:** memastikan server sehat; bila tidak, server berusaha mengembalikan versi lama.
2. **Halaman ini boleh ditutup**, tetapi **jangan mematikan komputer server**.
3. Saat dashboard mati sementara, layar menampilkan **Server sedang dipasang ulang** dan mencoba menyambung sendiri. **Anda tidak perlu memuat ulang halaman.** Lamanya dashboard mati bergantung pada besar database dan kecepatan disk server.
   - *(Pada server Windows, layanan pembaru ikut berhenti saat pemasangan berlangsung, jadi tahap akhir baru ditandai selesai sesudah server kembali menyala.)*
4. Jika layar menunggu lebih dari 30 menit dan berubah menjadi **Belum tersambung lagi**:
   - Biarkan komputer server tetap menyala.
   - Jangan memasang ulang apa pun sendiri.
   - **Hubungi penyedia layanan Anda, sebutkan nomor pemasangan yang tertera di bawah.** Di bawah petunjuk itu tampil blok **Kontak** (bila diisi di License Server, tetap muncul meski License Server mati), **Nomor pemasangan: `CDX-XXXX-XXXX`**, dan tombol **Salin nomor pemasangan**.

### Langkah 4: Selesai

Layar memuat ulang sendiri dan menampilkan salah satu dari lima hasil berikut:

| Judul di layar | Artinya | Data aman? | Yang harus Anda lakukan |
|---|---|---|---|
| **Berhasil. Versi \<versi\> sudah terpasang** | Versi baru menyala dan diperiksa sehat. | Tidak ada pemulihan yang dibutuhkan | Tekan **Ke Beranda**. Anda bisa kembali bekerja seperti biasa. |
| **Pembaruan tidak jadi dimulai. Tidak ada yang berubah.** | Pemasangan berhenti sebelum apa pun diganti (misalnya ruang penuh, cadangan gagal, berkas ditolak, atau listrik padam saat awal). | Tidak disentuh (**Data tidak disentuh.**) | Bereskan sebab yang tertulis, lalu tekan **Periksa lagi**. Jika ada penawaran daring (dan percobaan sebelumnya bukan dari unggahan berkas), tombol ini membuka **Periksa sebelum mulai**; jika berasal dari unggahan berkas atau tanpa penawaran, tombol membuka **Pasang dari satu berkas** agar Anda memilih berkas lagi. Tidak ada yang disetujui otomatis; tekan **Kembali** untuk kembali ke layar hasil. |
| **Pembaruan gagal, sudah kembali otomatis** | Versi baru bermasalah atau terputus di tengah; server mengembalikan program versi lama dan sistem membuktikan data kembali atau belum sempat berubah. | Terbukti oleh pemeriksaan sistem pada kasus itu | Tidak perlu tindakan. Dashboard bisa dipakai. Versi yang gagal tidak akan dicoba ulang otomatis. |
| **Pembaruan gagal, sudah kembali. Ada 1 hal yang perlu dicek** | Versi lama sudah hidup lagi, tetapi sistem belum bisa memastikan seluruh data kembali persis seperti sebelum pembaruan. | **Belum terbukti kembali penuh**; layar menulis waktu cadangan sebelum pembaruan yang tersimpan | Tekan **Buat cadangan sekarang** di kotak **Cek cadangan** dan tunggu sampai muncul **Cadangan berhasil dibuat**. Perhatikan: status ini **hanya membuktikan cadangan baru berhasil dibuat**, bukan bukti bahwa seluruh data sudah kembali persis. Di bawah rincian sebab tampil blok kontak penyedia dan **Nomor pemasangan**. Jika ada data yang terlihat tidak sesuai (atau cadangan tetap gagal), hubungi penyedia layanan Anda. |
| **Pembaruan gagal dan belum pulih sendiri** | Versi lama belum terbukti hidup atau pemulihan gagal. | Belum bisa dipastikan | **Jangan memasang ulang atau memulihkan apa pun sendiri.** Biarkan server menyala, lalu **sebutkan nomor pemasangan yang tertera di bawah** kepada penyedia layanan Anda (blok kontak, **Nomor pemasangan**, dan tombol **Salin nomor pemasangan** tampil tepat di bawah langkah; spanduk **Beranda** dan baris **Riwayat pembaruan** juga menampilkan kontak bila tersedia). |

**Jika muncul kotak Laporan kegagalan:**
- Teks status yang tampil mengikuti keadaan laporan di server:
  - **Sudah terkirim (`sent`):** **Laporan sudah dikirim ke penyedia layanan Anda, tanpa data HP atau karyawan.**
  - **Belum terkirim (`pending`, termasuk server tanpa internet):** **Laporan belum terkirim. Dicoba lagi tiap jam sampai 7 hari.**
  - **Berhenti dikirim (`stopped`):** **Laporan tidak bisa dikirim. Unduh berkasnya, lalu kirim ke penyedia layanan Anda.** *(Baris **Kontak** penyedia layanan ditampilkan di bawah kalimat ini bila diisi di License Server.)*
- Tombol **Unduh laporan** aktif bila data laporan sudah tersedia; bila berkas belum ada di server, layar menampilkan **Laporan belum tersedia.** Jika berhasil diunduh, berkas tersimpan sebagai `laporan-pembaruan-<versi>.txt` dan dapat dikirim ke penyedia layanan Anda.
- *(Pada uji Linux lama sebelum koreksi pengiriman, percobaan kirim pertama tertunda 1 jam; perilaku sesudah koreksi kode belum diukur ulang menyeluruh.)*

**Catatan kontak penyedia layanan:** bila nama atau telepon diisi di License Server, layar menulis **`Kontak: <nama>, <telepon>`** (atau satu bagian saja bila hanya salah satu yang diisi) dan tetap menyimpannya di server sehingga tetap tampil walau License Server mati. Jika kosong, layar tetap menulis **penyedia layanan Anda** tanpa baris kontak.

## Memperbarui lagi sesudah ada hasil pembaruan

Sesudah pembaruan berakhir dengan hasil **Berhasil**, **Tidak jadi dimulai**, **sudah kembali otomatis**, atau **perlu dicek**, layar hasil menampilkan kartu langkah berikutnya agar Anda bisa memulai pembaruan lain tanpa mengubah apa pun di server (untuk hasil **Tidak jadi dimulai**, tersedia pula tombol utama **Periksa lagi** yang langsung membuka layar pemeriksaan atau pemilihan berkas):

- **Jika tersedia versi lebih baru dari License Server:** muncul kartu **Ada versi lebih baru**. Tekan **Lihat versi \<versi\>** untuk membuka penawaran itu, atau **Server tidak punya internet?** bila ingin memasang dari berkas.
- **Jika tidak ada penawaran daring (misalnya server tanpa internet):** muncul kartu **Pasang dari berkas lain**. Tekan **Server tidak punya internet?** untuk memilih berkas pembaruan baru.
- Tidak ada yang dipasang, disetujui, atau diulang otomatis. Anda tetap diminta melewati pemeriksaan dan persetujuan.
- Kartu ini **tidak tampil** bila hasil terakhir adalah **Pembaruan gagal dan belum pulih sendiri**, atau saat ada pembaruan lain yang sedang berjalan atau terjadwal.
- *(Pada **Beranda**, spanduk tetap mendahulukan hasil pembaruan terakhir; buka menu **Pengaturan**, **Server**, tab **Pembaruan** untuk melihat kartu langkah berikutnya.)*

## Memasang dari berkas tanpa internet

1. Minta berkas pembaruan resmi dari penyedia layanan Anda. Simpan di komputer yang Anda pakai membuka dashboard (boleh lewat flashdisk).
2. Di halaman **Pembaruan**, tekan **Server tidak punya internet?**.
3. Tekan **Pilih berkas pembaruan** (atau tarik berkas ke kotak yang tersedia) dan pilih berkas tadi.
   - **Hasil:** layar menulis **Memeriksa apakah berkas ini asli dan utuh…** Belum ada yang diubah.
4. Jika tampil **Berkas asli dan utuh** (**Asli**), tekan **Perbarui** untuk masuk ke **Langkah 1: Periksa** seperti biasa.
5. Jika tampil **Berkas ini tidak bisa dipakai**, artinya berkas rusak, bukan resmi, salah produk, salah tipe server, atau versinya tidak lebih baru. Tidak ada yang diubah. Salin ulang berkas asli dari penyedia layanan (jangan dibuka atau diubah isinya), lalu tekan **Pilih berkas lain**.

## Kembali ke versi sebelumnya (tombol di dashboard)

Tombol **Rollback ke v\<versi\>** muncul di bagian **Riwayat pembaruan** jika pembaruan terakhir berhasil dan versi lama masih tersimpan di server.

- Mulai 0.6.0 di Windows, saat naik versi dari 0.4.0 atau 0.5.0, installer mencoba menyimpan paket MSI versi lama agar tombol ini tetap tersedia (selama cache Windows Installer masih ada dan folder aman). Bila tidak tersedia, tombol tidak muncul.
- Tombol ini mengembalikan **program** versi lama, bukan perubahan database.
- Bila Anda perlu mengembalikan data juga, hubungi penyedia layanan Anda.

## Pengingat pembaruan

Admin server menerima pengingat di ikon lonceng **Notifikasi** (serta email dan Telegram bila diaktifkan) saat:
- Ada versi baru tersedia.
- Pembaruan tertunda 30 hari atau 60 hari.
- Ada **Pembaruan keamanan penting**.
- Versi yang terpasang sudah tidak didukung lagi.
- Jadwal **Malam ini** terlewat karena server mati atau ada syarat yang belum siap.

Pengingat tertutup sendiri setelah server diperbarui.

## Yang perlu Anda ketahui sebelum naik dari 0.5.0 atau 0.4.0

1. Pada lompatan dari 0.5.0 atau 0.4.0 ke 0.6.0, yang menjalankan pemasangan masih **pembaru versi lama**. Layar empat langkah baru muncul **sesudah** 0.6.0 terpasang.
2. Sebelum memulai:
   - Pastikan penyedia layanan sudah memperbarui **License Server ke 0.6.0**.
   - Buat **cadangan penuh** terlebih dahulu di dashboard dan simpan salinannya di luar server.
   - Pastikan ruang kosong disk server minimal **5 GB**.
   - Pastikan tidak ada jadwal mati listrik.
3. **Jika listrik padam di tengah lompatan 0.5.0 atau 0.4.0 ke 0.6.0:** jangan mengulang pemasangan atau memulihkan cadangan sendiri. Biarkan server menyala, catat nomor pemasangan (`CDX-XXXX-XXXX`), dan hubungi penyedia layanan Anda.

## Bagian khusus penyedia layanan: pemulihan bila lompatan 0.5.0/0.4.0 terputus

Bagian ini hanya untuk **penyedia layanan / admin IT** yang memegang akses terminal server pelanggan. Pelanggan non-IT tidak perlu menjalankan langkah ini.

Pada pengujian lompatan **pembaru 0.5.0 ke 0.6.0**, ada dua keadaan saat listrik padam yang perlu diperhatikan penyedia:

1. **Setelah 0.5.0 sempat gagal karena listrik padam saat cadangan, lalu berhasil naik ke 0.6.0, pembaruan berikutnya sempat ditolak (`409 update_running`) pada build sebelum koreksi (`127c1ec`):**
   - **Status terbaru:** pada biner koreksi (`038eeae`), pengujian ulang kasus 3b di lab Linux (`0.5.0` terputus → `0.6.0` → `0.6.1`) **berhasil** karena riwayat `running` lama yang tidak dikerjakan ditutup saat layanan menyala (`detail.superseded`).
   - **Bila masih ditemui pada build sebelum koreksi:** pastikan tidak ada proses `cendoryx-updater` yang sedang memasang apa pun. Cadangkan berkas `updater-history.json` terlebih dahulu, hentikan layanan pembaru sementara, periksa entri lama yang menggantung di `running` (bukan pembaruan aktif) lalu perbarui statusnya ke `failed` dengan alasan terputus, kemudian nyalakan kembali layanan pembaru dan cek tombol **Periksa lagi** di dashboard.
2. **Listrik padam tepat saat migrasi database pada lompatan 0.5.0 ke 0.6.0:**
   - **Gejala:** program 0.6.0 sudah terpasang dan HP masih terhubung, tetapi migrasi belum tercatat lengkap dan cadangan dashboard gagal `permission denied for table update_approval`.
   - **Tindakan penyedia:** jalankan ulang installer/skrip upgrade 0.6.0 agar migrasi dan hak akses peran database diterapkan ulang, bersihkan entri `running` yatim di `updater-history.json` seperti butir 1, lalu uji **Buat cadangan sekarang** dan `/readyz`. Bila data terlihat tidak utuh, pulihkan dari cadangan penuh pra-upgrade sesuai [91-Rollback-dan-Pemulihan.md](../00-Panduan/91-Rollback-dan-Pemulihan.md).

## Masalah yang sudah diketahui

- **Docker:** hanya menampilkan info versi baru dan kontak penyedia; tidak ada pembaruan lewat dashboard.
- **Batas pemulihan otomatis di Windows:** pembaruan yang dijalankan oleh pembaru 0.6.0 kini memiliki pemulih boot otomatis untuk gangguan listrik atau layanan tidak sehat. Namun, bila berkas installer rusak tanpa salinan sah atau identitasnya tidak cocok, server tidak bisa memperbaiki diri sendiri dan layar akan meminta Anda menghubungi penyedia layanan. Perlindungan ini juga belum aktif saat Anda baru naik dari 0.5.0 atau 0.4.0 ke 0.6.0 (karena masih memakai pembaru lama).
- **Folder cadangan pembaruan:** `updater-backups` masih berada di dalam folder data (hak akses dibatasi agar aman; pemindahan ke folder khusus root dijadwalkan sesudah 0.6.0).
- **Volume PostgreSQL terpisah:** bila database PostgreSQL ditaruh di partisi/volume yang berbeda dari folder data MDM, pemeriksaan ruang disk otomatis belum menghitung volume PostgreSQL tersebut.
- **Lama dashboard mati:** bergantung pada ukuran database dan kecepatan disk server. Jangan menganggap angka pengujian di PC pengembang sebagai waktu pasti.
- **Hasil uji Linux dan temuan kecil:** rincian hasil uji Linux (termasuk laporan gagal yang baru terkirim 1 jam kemudian dan syarat ruang `/tmp` Linux yang ketat) dicatat di [Temuan-Update-0.6.0.md](Temuan-Update-0.6.0.md).
