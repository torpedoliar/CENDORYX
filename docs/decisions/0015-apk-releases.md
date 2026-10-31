# ADR 0015: Rilis APK, unduhan manual, dan pembaruan otomatis

**Status:** Usulan dari mockup frontend (2026-10-31). Berlaku sebagai acuan UX; implementasi server/agent belum dibuat.

## Alur admin
- Menu **Rilis APK** memuat rilis per aplikasi (Cendoryx Agent, WMS Scanner, MES Operator), versi, versionCode, catatan rilis, kanal Pilot/Stabil, status wajib, ukuran, jumlah unduhan, dan SHA-256.
- Form upload menerima APK sampai 120 MB pada mockup; frontend menghitung SHA-256 file nyata. Validasi sementara hanya nama file, versi X.Y.Z, versionCode positif/unik dan urutan naik. **Backend wajib membaca manifest APK (packageName, versionName, versionCode, minSdk, targetSdk), sertifikat signing, dan memverifikasi APK sebelum menerbitkan.** Field yang diketik admin tidak cukup.
- Rilis Stabil terbaru bisa diunduh manual dari **Enrollment** dan **Aplikasi** jika biner benar-benar tersedia. Rilis contoh tidak memiliki biner sehingga tombol unduh dinonaktifkan.
- Pengaturan **pembaruan otomatis per aplikasi** ada di menu Aplikasi dan Rilis APK. Pilot tidak auto-rollout; Stabil dijadwalkan sesuai jendela perawatan. Rollout bertahap, bisa dijeda, dilacak per perangkat (antre → unduh → verifikasi → instal → berhasil/gagal), dan perangkat offline melanjutkan saat tersambung.
- Perangkat corporate-owned Device Owner dapat memakai PackageInstaller dengan hak yang tepat untuk pemasangan tanpa prompt, **tergantung versi Android, vendor, dan mode kepemilikan**; dukungan aktual wajib diuji di perangkat fisik Zebra/Honeywell sebelum dijanjikan universal.

## Keamanan & operasional backend
- Simpan APK di object storage Cloud atau disk/MinIO on-prem dengan URL autentikasi sementara; **bukan tautan publik permanen**. Isolasi tenant dan RBAC upload/rollout.
- Verifikasi SHA-256 saat unduh dan tanda tangan APK terhadap sertifikat yang dipin per paket; tolak key atau packageName yang berubah tanpa alur migrasi terotorisasi.
- Agent menjadwalkan update di luar jam produksi, memperhatikan baterai/jaringan, retry/backoff dan rollback/penanganan gagal; nomor versi tidak boleh mundur tanpa persetujuan eksplisit.
- Upload agent pengganti **tidak mengubah QR yang sudah tercetak secara otomatis**; endpoint pendaftaran dan checksum signing harus stabil atau QR lama ditandai kedaluwarsa.
- Lisensi, logging audit, retensi, dan akses Cloud/On-Prem mengikuti ADR sebelumnya.

## Batas mockup saat ini
Frontend **belum punya backend/agent**. File APK yang dipilih hanya ada di RAM tab browser dan bisa diunduh kembali selama tab terbuka; refresh atau tutup tab menghapusnya. Progres rollout adalah simulasi dan tidak menginstal apa pun. QR lama berisi nilai placeholder sehingga belum bisa mendaftarkan perangkat nyata.

Referensi visual yang diminta pemilik: tangkapan layar halaman rilis APK di esimko.com dan contoh unduhan publik /apk. Kami mengambil pola **upload + riwayat + unduh + catatan versi**, tetapi tidak menyalin desainnya dan tidak membuat endpoint publik tanpa autentikasi.
