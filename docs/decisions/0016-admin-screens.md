# ADR 0016: Alur admin akhir pada mockup frontend

**Status:** Usulan UX (2026-10-31). Backend dan otorisasi nyata belum ada.

- **Login admin + 2FA:** dua langkah yang jelas. Demo dibuka dari tombol keluar pada sidebar; kredensial tidak diverifikasi, kode contoh 123456. Ini hanya demonstrasi dan tidak membentuk batas keamanan. Implementasi produksi memerlukan password hash, sesi server, TOTP/WebAuthn, rate limit, audit, dan pemulihan aman.
- **Alerts:** turunan status perangkat, bisa difilter; acknowledgement/snooze lokal hanya preview. Produksi memerlukan deduplikasi event, klasifikasi severity, notifikasi Email/Telegram, audit dan penjadwalan.
- **Settings:** profil perusahaan, lima role admin, notifikasi, retensi data 5–7 tahun, status lisensi Cloud/On-Prem; perubahan lokal tidak tersimpan di server. Produksi mengikat role ke tenant/site dengan kontrol akses di backend dan retensi minimum sesuai kontrak dan hukum.

Layar mengikuti patokan Clean Industrial. Data, endpoint, dan nilai pengaturan adalah contoh; jangan dipakai sebagai konfigurasi produksi.
