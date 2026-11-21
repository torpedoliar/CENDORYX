# ADR 0056: Pengerasan go-live (re-enroll, web filter, doorbell, notifikasi, readiness, backup)

**Status:** Diterima (2026-11-21). Menindaklanjuti temuan High di
[audit go-live](../audits/2026-11-20-audit.md).

## Keputusan

1. **Re-enroll dengan token yang sama hanya untuk respons yang hilang.** `device_key` adalah
   SHA-256 dari nomor seri (ADR 0033), jadi siapa pun yang memegang foto QR dan membaca label
   seri bisa menghitungnya. Rotasi kredensial lewat token yang sama sekarang hanya diizinkan
   selama perangkat belum pernah memakai kredensialnya (`last_seen_at` belum melewati
   `enrolled_at`). Setelah heartbeat pertama, replay ditolak (`ErrDeviceCredentialInUse`,
   403 yang sama dengan penolakan lain). Agent membuang token setelah enroll sukses, jadi agent
   yang sah tidak pernah memakai jalur ini. Kredensial yang mati dipulihkan dengan
   **pensiunkan + token baru** (migrasi 0038). Ditolak: mewajibkan bukti kredensial lama, karena
   kasus pemulihan yang sebenarnya justru tidak punya kredensial yang hidup.
2. **Web filter sebagai foreground service `systemExempted`.** Android 14 menolak `startService`
   dari latar belakang dan membekukan proses yang di-cache, sehingga filter hanya hidup selama
   agent di depan. Layanan VPN sekarang dimulai dengan `startForegroundService` (Device Owner
   dikecualikan dari batasan FGS latar belakang dan boleh memakai tipe `systemExempted`) dan
   menampilkan notifikasi "Filter web aktif" selama berjalan.
   - `ACTION_START` dari setiap sync memuat ulang aturan, sehingga perubahan daftar domain
     berlaku tanpa restart.
   - Start dari sistem (intent null, `android.net.VpnService`) diperlakukan sama.
   - Bila proses mati saat filter aktif, `CendoryxApp.onCreate` memulai filter lagi saat proses
     hidup kembali (framework VPN hanya melakukan rebind, tanpa `onStartCommand`).
   - `onRevoke` menurunkan filter dan melaporkannya apa adanya.
   - Lockdown tetap mati (keputusan sebelumnya): filter yang mati tidak boleh memutus jaringan
     pabrik.
3. **Pekerjaan lokal memotong hold doorbell.** Setelah long-poll tidak lagi diputus di 10 detik
   (tahap 1), satu pass sync bisa tertahan sampai 270 detik, sehingga event Check In menunggu
   selama itu. `AgentScheduler.syncNow` sekarang memanggil `DoorbellWake.wake()`, yang menutup
   koneksi hold; loop doorbell mengakhiri pass tanpa menganggapnya proxy yang memutus koneksi
   (yang akan mengecilkan dan mengunci hold selama 6 jam).
4. **Worker notifikasi mengikuti transport, bukan penerima default.** Worker berjalan bila SMTP
   (`CENDORYX_SMTP_ADDR`) atau bot Telegram (`CENDORYX_TELEGRAM_BOT_TOKEN`) dikonfigurasi,
   sehingga penerima per tenant dari Settings ikut terkirim. Notifikasi hanya diantrekan untuk
   kanal yang punya transport. Pengiriman gagal di-retry dengan backoff eksponensial
   (1, 2, 4, … menit, maks 1 jam, 8 percobaan, total sekitar 2 jam) agar gangguan server mail
   singkat tidak menghabiskan semua percobaan dalam beberapa menit.
5. **`/readyz` memeriksa database** dengan `SELECT 1` (batas 2 detik) dan menjawab 503 bila
   database tidak menjawab. `/healthz` tetap liveness murni untuk healthcheck container.
6. **Backup mencakup file, bukan hanya database.** `deploy/backup.{sh,ps1}` menulis arsip kedua
   `cendoryx-*-files.tar.gz` berisi `deploy/tls` (kunci CA perangkat dan kunci server yang
   di-pin agent), `.env`, dan volume APK. Arsip ini memuat rahasia dan disimpan seketat kunci CA.

7. **File push mendarat di `Download/Cendoryx/`** (keputusan pemilik produk, 2026-11-21).
   Folder khusus agent (`Android/data/id.cendoryx.agent/files/pushed`) tidak terbaca aplikasi
   lain sejak Android 11, padahal file push umumnya config atau daftar untuk aplikasi WMS.
   Android 10+ menulis lewat MediaStore (tanpa izin); Android 8–9 menulis folder publik dengan
   `WRITE_EXTERNAL_STORAGE` yang diberikan Device Owner ke dirinya sendiri. Push ulang dengan
   nama sama menggantikan file lama. Unduhan di-stage di `filesDir`, bukan cache yang bisa
   dibersihkan sistem di tengah transfer. Aplikasi pembaca tetap butuh akses storage-nya
   sendiri. Terbukti di TC22 (`server/dev/e2e-push-file.ps1`, 5/5).

## Konsekuensi

- Perangkat yang offline lebih lama dari masa berlaku sertifikat (30 hari, pemulihan 180 hari
  lewat renew) perlu dipensiunkan lalu didaftarkan ulang dengan QR baru oleh admin.
- Selama filter web aktif, ada notifikasi tetap di perangkat. Itu disengaja (transparan bagi
  operator) dan juga syarat foreground service.
- Antara kematian proses dan restart filter ada jeda beberapa detik tanpa filter (lockdown mati).
- Notifikasi untuk kanal tanpa transport tidak diantrekan sama sekali; dashboard belum
  menampilkan kanal mana yang aktif di deployment.
