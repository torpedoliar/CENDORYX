# Aplikasi grup dan tugas dari License Server

Panduan ini untuk admin MDM yang memasang atau menghapus aplikasi pada banyak perangkat sekaligus, dan yang menerima tugas dari operator License Server. Anda cukup memakai dashboard di peramban.

## 1. Menghapus aplikasi dari satu grup

1. Di dashboard MDM, buka **Grup & Aplikasi**, **Katalog aplikasi**.
2. Pada **Tujuan**, pilih **Grup perangkat**, lalu pilih grupnya.
3. Pada baris aplikasi, tekan **Hapus aplikasi**.
4. Muncul jendela yang menyebut nama aplikasi, grup, dan jumlah perangkat. Data aplikasi itu di perangkat akan hilang. Tekan **Hapus aplikasi** bila sudah benar, atau batalkan.

PC Windows di dalam grup dilewati, karena pasang dan hapus aplikasi hanya untuk perangkat Android.

## 2. Tugas dari License Server

Operator License Server dapat mengusulkan tugas untuk server Anda (di halaman server pelanggan, **Lanjutan**, **Tugas jarak jauh**, **Usulkan tugas**). Anda melihatnya di dashboard MDM: **Pengaturan**, **Server**, kartu **Tugas konsol pusat**. Kartu ini hanya tampil untuk admin instansi. Tekan **Muat ulang antrean** bila tugas belum muncul.

| Tugas | Yang perlu Anda lakukan |
|---|---|
| **Perbarui status** | Berjalan sendiri; hanya membaca keadaan server. |
| **Sinkronkan lisensi** | Tekan **Setujui & jalankan**, atau **Tolak** lalu isi alasannya. Server berlisensi paket tidak memerlukan tugas ini karena paket terkirim otomatis. |
| **Backup server ini** dan **Perbarui versi server** | Tertulis **Tidak bisa dijalankan di versi ini**; tugasnya kedaluwarsa sendiri. Buat backup lewat **Pengaturan**, **Server**, **Backup**, dan perbarui server mengikuti `../40-Update/00-README.md`. |

Bila status tugas **Gagal**, layar menampilkan sebabnya dalam satu kalimat beserta langkah berikutnya.

Bila License Server tidak terjangkau saat Anda menekan **Setujui & jalankan**, persetujuan disimpan dan dikirim ulang otomatis sesudah tersambung lagi. Bila sudah lewat tenggat, tugas menjadi **Kedaluwarsa** (bagian tenggat ini belum diuji). Saat License Server mati, layar MDM bisa menulis **Permintaan tugas gagal** dan tugas tetap tampil menunggu, padahal persetujuan sudah tercatat dan tugas akan jalan sendiri satu kali. Jangan membuat tugas baru; tunggu License Server hidup, lalu tekan **Muat ulang antrean**.

Operator License Server melihat status **Gagal** di daftar tugas. Untuk **Sinkronkan lisensi**, sebabnya tidak tampil di sana; lihat sebabnya di layar MDM. Tampilan **Sebab:** untuk tugas lain belum diuji.

Satu keadaan masih perlu tindakan: bila jawaban License Server hilang tepat saat MDM memulai tugas, tugas itu berhenti dan di License Server tertulis **Sedang dijalankan**. Tugas seperti ini perlu dibatalkan lalu dibuat ulang. Tombol **Batalkan** tidak tampil pada status tersebut, jadi tunggu sampai lewat tenggat (**Kedaluwarsa**), lalu usulkan tugas baru.
