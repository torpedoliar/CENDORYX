# ADR 0058: Setup pertama dari dashboard dan file bootstrap
**Status:** Diterima (2026-11-22). Bagian dari [rencana pilot](../plans/2026-11-pilot-plan.md) Task 5.

## Konteks
Instalasi baru dulu butuh `cendoryx-admin` dengan koneksi database yang berhak penuh untuk
membuat partner, tenant, site, grup, dan admin pertama. Rencana pilot mewajibkan instalasi
sampai login pertama tanpa CLI dan tanpa mengedit `.env`. Role runtime (`cendoryx_app`)
sengaja tidak bisa membuat baris-baris itu (ADR 0023, `dev/app-role.sql`).

## Keputusan
1. **File bootstrap.** Binary membaca `-config <path>`, lalu `CENDORYX_CONFIG`, lalu lokasi
   default (`/etc/cendoryx/cendoryx.conf` atau `%ProgramData%\Cendoryx\cendoryx.conf`) bila ada.
   Isinya baris `CENDORYX_NAMA=nilai` dengan nama variabel lingkungan yang sudah ada, sehingga
   dev dan CI tetap memakai environment. Nilai environment yang tidak kosong menang atas file.
   Kunci selain `CENDORYX_*` ditolak. Di Unix file yang bisa dibaca pengguna lain ditolak.
2. **Gerbang "setup required".** Selama belum ada admin, semua rute `/v1/*` dan `/agent/*`
   kecuali `/v1/setup*` menjawab 503 `setup_required`. Health probe dan aset statis lolos.
3. **Kode setup sekali pakai.** Setiap start tanpa admin membuat kode 100 bit baru
   (`XXXXX-XXXXX-XXXXX-XXXXX`), mencetaknya di log dan di `<data dir>/setup-code.txt` (0600),
   dan hanya menyimpan SHA-256-nya di `setup_state`. Kode lama dari start sebelumnya tidak
   berlaku lagi. Setiap percobaan dihitung oleh limiter sign-in per klien.
4. **Satu pintu sempit untuk role runtime.** Wizard memanggil fungsi `SECURITY DEFINER`
   `cendoryx_complete_setup()` (migrasi 0043, dimiliki role migrasi). Fungsi itu mengunci
   `setup_state`, menolak bila sudah ada admin atau kode salah, lalu dalam satu transaksi
   membuat partner, tenant, site, grup beserta policy kosong, dan owner dengan
   `instance_admin`, ditambah empat baris audit dan placeholder `instance.id`. Setelah itu
   setup tertutup permanen. Role runtime tetap tidak punya grant INSERT ke tabel-tabel itu.
5. Validasi (zona IANA, email, kata sandi ≥ 12, kode TOTP bila 2FA dinyalakan, URL dashboard,
   alamat perangkat, SMTP) dijalankan sebelum kode dipakai, jadi isian salah tidak membuang
   kode.

## Ditolak
- URL database kedua dengan role berhak penuh di file bootstrap: menaruh kredensial pemilik
  skema di proses yang melayani internet.
- Menambah grant INSERT untuk role runtime: pintu itu akan tetap terbuka setelah setup.
- Kode setup permanen dari installer saja: kode yang bocor dari log lama akan tetap berlaku.
