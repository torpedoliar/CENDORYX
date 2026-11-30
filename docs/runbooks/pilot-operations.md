# Runbook Operasi Pilot Cendoryx (Bahasa Indonesia)

Dokumen operasional utama tim IT / administrator lapangan untuk menjalankan **Cendoryx MDM** secara on-premise dari instalasi awal, enrollment massal, dukungan jarak jauh, backup/restore, pembaruan, lisensi, hingga verifikasi gerbang antar-fase (*Lab → Site 1 ±50 unit → Site 1 penuh → 4 Site ≤4.000 unit*).

Rujukan spesifik komponen lain:
- Bootstrap Partner & Tenant pertama: [`bootstrap.md`](./bootstrap.md)
- Sertifikat CA, rotasi & backup TLS: [`ca-backup-and-rotation.md`](./ca-backup-and-rotation.md)
- Upgrade skema & rollback on-prem: [`on-prem-upgrade.md`](./on-prem-upgrade.md)
- Build APK rilis & baseline Play Protect: [`release-android.md`](./release-android.md)
- Enrollment Zebra massal (StageNow): [`zebra-stagenow-oemconfig.md`](./zebra-stagenow-oemconfig.md)
- Matriks kompatibilitas merek Android: [`../reports/task25-compatibility-matrix.md`](../reports/task25-compatibility-matrix.md)

---

## 1. Prasyarat & Arsitektur Jaringan

- **Port server Cendoryx:**
  - Dashboard & API Admin + WebSocket Remote: `:8080` (diterima lewat **HTTPS Proxy `:443`**).
  - Jalur Agent (mTLS ketat + Doorbell SSE): `:8443` (diterima lewat **Stream Proxy TCP `:8443`** *passthrough* tanpa memutus TLS, karena agent memverifikasi *SPKI pin* sertifikat Cendoryx langsung).
- **Kebijakan Pengaturan:** Operator **tidak perlu mengedit `.env` secara manual**. Installer menghasilkan berkas `bootstrap.conf` sekali saat instalasi; seluruh pengaturan operasional (domain/IP jaringan, SMTP/Telegram, retensi custody, APK rilis agent, backup, jadwal update, lisensi) diatur dari dashboard **Pengaturan Instansi**.
- **Tips Penting Agar Migrasi IP Zero-Touch:**
  - Selalu pakai nama domain tetap (mis. `mdm-agent.perusahaan.com`) pada konfigurasi domain & token enrollment, **jangan** IP statis bila suatu saat server berpotensi pindah host/VLAN.
  - Dengan FQDN tetap, pindah IP server cukup dengan memperbarui A-record DNS (atau rotasi pin SPKI lewat jalur kebijakan/sertifikat) tanpa reset perangkat di lapangan. Pindah total ke server baru berdomain lain baru memerlukan factory reset / enrollment ulang.

---

## 2. Instalasi Server On-Premise

### 2.1 Varian Linux (Ubuntu 22.04/24.04 atau Debian 12 — Rekomendasi Produksi)
```bash
sudo bash deploy/linux/install.sh
```
- Installer menyiapkan PostgreSQL 16 (bundel `.deb` offline jika sesuai distro atau repositori distro), user sistem `cendoryx`, direktori data (`data_dir`), master key, dan service `systemd` (`cendoryx` + `cendoryx-updater`).
- Varian Docker Compose opsional tersedia di `deploy/compose.prod.yml` (`deploy/migrate.sh` untuk migrasi).

### 2.2 Varian Windows Server (MSI All-in-One)
- Jalankan paket MSI hasil build `deploy/windows/cendoryx-server.wxs` / `deploy/windows/setup.ps1` sebagai **Administrator**.
- MSI sudah menyertakan biner `cendoryx`, dashboard ter-embed, PostgreSQL 16 bawaan, dan layanan Windows (*Windows Service*).
- Pastikan Firewall mengizinkan trafik masuk lokal dari reverse proxy ke port `:8080` dan `:8443` (batasi port `:8443` Cendoryx hanya dari IP proxy).

### 2.3 Setup Reverse Proxy (Zoraxy & Nginx Proxy Manager)

#### Opsi Utama: Zoraxy
1. **HTTP Proxy (`mdm.<domain>` → `http://<IP-Cendoryx>:8080`):**
   - Aktifkan **HTTPS / SSL** (sertifikat publik atau internal).
   - Aktifkan **WebSocket Support**.
   - **Wajib centang *Refresh timeout on activity*** agar sesi *Remote View/Control* dan log streaming tidak putus saat idle singkat.
2. **Stream Proxy TCP (`8443` → `<IP-Cendoryx>:8443`):**
   - Gunakan **TCP Stream Proxy** murni (*TLS passthrough*, jangan terminated SSL di proxy).
   - Catatan port: perangkat Android wajib bisa menjangkau `mdm-agent.<domain>:8443` (Stream Proxy tidak dapat berbagi port `:443` di Zoraxy).

#### Opsi Alternatif: Nginx Proxy Manager (NPM)
1. **Proxy Host (`mdm.<domain>`):** arahkan ke `:8080`, nyalakan **Websockets Support**, tambah `proxy_read_timeout 3600s;` pada tab *Custom Locations/Advanced*.
2. **Stream (`8443`):** `Incoming Port 8443` → `Forward Host <IP-Cendoryx>`, `Forward Port 8443`, protokol **TCP**.

### 2.4 Wizard Awal Dashboard
Buka `https://mdm.<domain>`:
1. Buat akun **Owner / Instance Admin** pertama dan aktifkan **2FA TOTP** wajib.
2. Atur nama **Site** + zona waktu (mis. `Asia/Jakarta`) dan **Grup Perangkat** (`shared_login` untuk shift operator).
3. Masuk **Pengaturan → Jaringan**, pastikan domain publik `mdm.<domain>` & alamat agent `https://mdm-agent.<domain>:8443` tersimpan benar agar QR Code & skrip USB otomatis mengikuti domain terbaru.
4. Unggah APK Rilis Agent pada menu **Rilis APK / Pengaturan Instansi**.

---

## 3. Enrollment Massal & SOP Deployment Paling Praktis

Pilih jalur terbaik sesuai kondisi perangkat di gudang/pabrik:

### Jalur A — Meja IT USB 1-Klik (Paling Praktis & Bebas Hambatan Play Protect)
Direkomendasikan bila perangkat **tidak memakai Google Play Store** (sebagian besar Zebra/Honeywell industri di jaringan intranet) atau selama baseline APK masih menunggu persetujuan Google Play Protect Appeal:
1. Reset pabrik perangkat atau gunakan perangkat baru dengan **0 akun Google/Mi**.
2. Pada Setup Wizard Android pertama kali, lewati Wi-Fi secara **offline** (Skip / Set up offline) hingga masuk ke Home Screen.
3. Nyalakan **USB Debugging** (*Settings → About device → tap Build number 7× → Developer options → USB debugging*).
   - **Khusus Xiaomi (MIUI/HyperOS):** nyalakan juga **Install via USB** (butuh layar terbuka/unlocked dan ketuk *Install* saat pop-up muncul; pastikan 0 akun Mi & Google tersisa agar `Device Owner` diizinkan).
4. Sambungkan kabel USB ke laptop IT, buat token enrollment di Web (`/enrollment`) untuk grup tujuan, lalu jalankan satu baris perintah:
   - Windows:
     ```powershell
     powershell -ExecutionPolicy Bypass -File deploy\provision-usb.ps1 `
       -ApkPath release\baseline\cendoryx-agent-0.2.1-vc5.apk `
       -ServerUrl https://mdm-agent.<domain>:8443 `
       -Token <TOKEN_ENROLLMENT> `
       -SpkiPins "<SPKI_PIN_BASE64>"
     ```
   - Linux/macOS:
     ```bash
     ./deploy/provision-usb.sh release/baseline/cendoryx-agent-0.2.1-vc5.apk \
       https://mdm-agent.<domain>:8443 <TOKEN_ENROLLMENT> "<SPKI_PIN_BASE64>"
     ```
5. Sambungkan perangkat ke Wi-Fi pabrik → aplikasi Cendoryx langsung terpasang sebagai **Device Owner**, mengambil sertifikat mTLS otomatis, dan berubah status menjadi **Online (`SYNCED`)** di dashboard.

### Jalur B — QR Setup Wizard Android Murni (Zero-Touch Tanpa Laptop)
Gunakan jalur ini **setelah APK baseline (v5, SHA-256 `CDA5CD71...`) lolos verifikasi Google Play Protect Appeal**:
1. Di halaman **Enrollment** dashboard, pilih grup target → sistem menghasilkan QR Code **Android Enterprise Provisioning** (URL APK & domain agent otomatis mengikuti Pengaturan Jaringan aktif).
2. Pada perangkat baru atau pasca-reset pabrik: di layar awal *"Welcome / Hi there"*, **ketuk 6 kali area kosong layar** hingga kamera pemindai QR muncul.
3. Hubungkan Wi-Fi pabrik dan pindai QR dari dashboard. Android otomatis mengunduh APK, memasang sebagai Device Owner, dan mendaftarkan mTLS.
4. **Update ke Versi Berikutnya (Self-Update Web):** setelah baseline terpasang dan terpercaya, rilis APK versi baru tidak perlu melewati Setup Wizard lagi—cukup unggah ke menu **Rilis APK** (ditandatangani key rilis yang sama), lalu tekan **Perbarui Sekarang / Rollout** sehingga agent melakukan *silent install* otomatis.

### Jalur C — Zebra Massal (StageNow)
Untuk ratusan unit Zebra TC22/TC52 sekaligus, lihat [`zebra-stagenow-oemconfig.md`](./zebra-stagenow-oemconfig.md) untuk membuat barcode PDF StageNow.

---

## 4. Operasi Harian, Shift Custody & Remote Support

1. **Shift Check In:** operator cukup mengetuk **Check In** di layar utama agen atau menempel/memindai kartu ID lewat scanner (*ScanInput* mendukung Zebra DataWedge, Honeywell, dan scanner generik `barcode`). Target latensi tercatat di server `< 3 detik`.
2. **Layout & Branding Kiosk (`Kiosk Builder` → `/kiosk`):**
   - Pilih **Grup target** di pojok kanan atas (`/kiosk`); profil kiosk langsung membaca & menulis ke `policy_version` grup tersebut (aturan lain seperti `camera` atau `apps` tetap aman).
   - Atur **Aplikasi** (dari katalog atau ketik package ID), **Mode** (`Multi-app launcher` — otomatis menyertakan `id.cendoryx.agent` — atau `Single app`), **Kolom** (`2`/`3`/`4`), **Ukuran tile** (`m`/`l`, batas aman min. 96dp), **Latar** (`paper`/`graphite`/`blueprint`), **Judul header** (`<= 28` karakter) + **Logo**, serta **Strip status** (operator, akhiri shift, baterai, Wi-Fi, jam). Gestur keluar 5× ketuk header tetap aktif walaupun semua elemen strip disembunyikan.
   - Klik **Simpan draft** → **Tinjau & terbitkan** (cek jumlah perangkat terdampak) → **Konfirmasi terbitkan**.
   - **Cara Rollback Layout Kiosk:** versi kebijakan yang sudah terbit bersifat *immutable*. Bila layout baru keliru di perangkat: buka menu **Kebijakan (`/policies`)** pada grup terkait, salin `rules.kiosk` dari `version_number` sebelumnya ke draft baru (atau kembalikan kolom/wallpaper/judul di **Kiosk Builder** lalu **Simpan draft → Konfirmasi terbitkan**); agent otomatis mengunduh & menerapkan versi terbit terbaru pada heartbeat berikutnya.
3. **Keluar Sementara dari Mode Kiosk:** ketuk judul header (**Judul header** / nama aplikasi) **5 kali berturut-turut dalam 3 detik**, lalu masukkan **PIN keluar admin** (terverifikasi PBKDF2; salah 5 kali terkunci 5 menit).
3. **Remote View & Remote Control:**
   - Pada detail perangkat di Web, klik **Remote View**.
   - **Perangkat non-Zebra (Samsung/Xiaomi/Honeywell):** operator di lapangan wajib menekan *"Start now"* pada dialog rekam layar tiap memulai sesi; untuk kontrol ketuk/geser/ketik (*Remote Control*), pastikan **Aksesibilitas Cendoryx** sudah dinyalakan sekali melalui tombol **Buka Pengaturan Aksesibilitas** di aplikasi agen.
   - Force Stop dari Settings Android dikunci otomatis pada Android 11+ (`SDK >= 30`) saat Device Owner aktif.
4. **Penanganan Baterai Khusus Xiaomi / Samsung:**
   - Di layar `StatusActivity` Cendoryx, ketuk **Nonaktifkan Optimasi Baterai** (Doze exemption).
   - Khusus Xiaomi (MIUI/HyperOS), ketuk tombol **Buka Autostart Xiaomi** (membuka langsung menu MIUI Autostart) lalu nyalakan Autostart dan ubah Battery Saver ke **No restrictions**.

---

## 5. Backup & Latihan Restore (Wajib Sebelum Naik Fase)

Backup harian mencakup **database PostgreSQL**, **kunci CA mTLS & kunci lisensi**, dan **master key**:
- **Menjalankan Backup Manual:**
  - Dashboard: **Kesehatan Sistem / Backup → Jalankan Backup Sekarang**.
  - CLI Linux/Windows: `sudo bash deploy/backup.sh` atau `powershell -File deploy\backup.ps1`.
- **Menjaga Kerahasiaan:** berkas backup `data_dir` + `bootstrap.conf` wajib disalin ke penyimpanan terpisah yang aman (*off-host*).
- **Latihan Restore Wajib (Phase Gate):**
  1. Siapkan host uji / VM cadangan bersih.
  2. Pulihkan DB dari arsip backup terbaru (`pg_restore` / `psql`) dan salin direktori CA + `master_key`.
  3. Nyalakan server cadangan → verifikasi perangkat lab dapat melakukan heartbeat mTLS dan dashboard membaca seluruh riwayat perangkat/policy tanpa error.
  4. Centang konfirmasi **"Latihan restore terverifikasi"** di halaman `/reports`.

---

## 6. Update Server & Server Lisensi (`cmd/central`)

### 6.1 Update Server On-Premise
- Dari dashboard **Pengaturan / Pembaruan**, unggah atau tarik *release manifest* bertanda tangan (atau jalankan `cendoryx-updater`), lalu klik **Perbarui Sekarang** / jadwalkan pada *maintenance window*.
- Migrasi skema mengikuti pola **expand/contract** (`deploy/migrate.sh`); jika layanan baru gagal lolos health check `/readyz`, `cendoryx-updater` melakukan **rollback otomatis** ke biner sebelumnya.
- Rincian lanjutan: [`on-prem-upgrade.md`](./on-prem-upgrade.md).

### 6.2 Pengoperasian Server Lisensi (`cmd/central`)
- **Aktivasi Online:** masukkan kode aktivasi sekali pakai di dashboard Cendoryx → instalasi menukar `instance_id` + fingerprint Ed25519 menjadi sertifikat/berkas lisensi v2 tertandatangani. Server melakukan check-in harian otomatis.
- **Aktivasi Offline (Air-Gapped):** ekspor *License Request File* dari dashboard → unggah di UI **Server Lisensi (`central`)** → impor *Signed License File* kembali ke dashboard Cendoryx.
- **Tenggang Putus Koneksi:** bila Server Lisensi tidak terjangkau sementara, instalasi tetap berjalan penuh hingga `expires_at + 14 hari` dengan peringatan sejak H-30. Tombol **Ganti server lisensi** tersedia bila URL Server Lisensi berpindah.

---

## 7. Playbook Insiden Lapangan

| Gejala | Penyebab Umum | Tindakan Pemulihan Cepat |
|---|---|---|
| Banyak perangkat mendadak **Offline** padahal Wi-Fi menyala | Stream Proxy `8443` Zoraxy terputus / sertifikat kadaluarsa / Doze MIUI | Cek `docker/systemd` Cendoryx `:8443` & Stream Proxy `8443`. Uji `curl` ke `/healthz` di `:8443` (liveness) dan `/readyz` di port dashboard `:8080` (database). Pastikan **Autostart** & **No restrictions** aktif pada perangkat Xiaomi. |
| **Remote View** terputus tiap 30–60 detik | Zoraxy HTTP Proxy belum mencentang *Refresh timeout on activity* atau WebSocket mati | Centang opsi **WebSocket** + **Refresh timeout on activity** di Zoraxy (atau tambah `proxy_read_timeout 3600s` di NPM). |
| QR Setup Wizard muncul peringatan **Play Protect (`Got it`)** | APK belum lolos Play Protect Appeal / koneksi Google Play Protect aktif | Pakai **Jalur A (`deploy/provision-usb.ps1`/`.sh`)** dengan Setup Wizard offline 0 akun hingga status appeal disetujui. |
| Agen tidak bisa disetel **Device Owner** (`Not allowed to set device owner`) | Masih ada akun Google/Mi/Samsung atau user sekunder tertinggal | Hapus semua akun di *Settings → Accounts*, cek `adb shell pm list users` (hanya user `0`), lalu ulangi provisioning. |
| Ruang disk server menipis / DB lambat | Arsip backup menumpuk atau log audit/lokasi belum kena retensi | Atur hari retensi custody & lokasi di **Pengaturan Instansi**, arsipkan backup lama ke off-host, jalankan `VACUUM ANALYZE`. |

---

## 8. Checklist Gerbang Fase (Halaman Laporan `/reports`)

Buka dashboard menu **Laporan (`/reports`)** untuk memantau panel **Laporan Pilot & Gerbang Fase** secara langsung dari data produksi:

| Kriteria Gerbang | Target Kelulusan | Sumber Data |
|---|---|---|
| **Persentase Online** | **> 99%** perangkat aktif | `device.last_seen_at` (jendela 5 menit) |
| **Latensi Perintah p95** | **< 10 detik** | `PERCENTILE_CONT(0.95)` `finished_at - created_at` (`command`) |
| **Durasi Check In** | **< 3 detik** | `created_at - started_at` (`shift_session`) |
| **Reset Manual (Bug Agent)** | **0 insiden pada periode yang sudah ditinjau** | Insiden reset terklasifikasi di `/reports` |
| **Keberhasilan Sesi Remote** | **Stabil / ≥ 90%** | `remote_session.connected_at IS NOT NULL` |
| **Latihan Restore Backup** | **Lulus uji restore** | Riwayat `backup_run` terbaru + verifikasi manual staging |

Catat **satu ID insiden per pemulihan**, walaupun tindakan `retire` dan `reenroll` sama-sama dilakukan. Masukkan ID perangkat, waktu kejadian, penyebab, dan referensi tiket jika ada. Setelah memastikan seluruh kejadian dalam periode sudah dicatat dan diklasifikasi, konfirmasikan review periode. Periode belum ditinjau atau masih punya insiden tanpa klasifikasi tetap `pending`; perubahan insiden membatalkan review periode yang terdampak.

### Mengelola aplikasi dari inventaris perangkat

Aplikasi yang sudah terpasang di perangkat (bawaan pabrik, Play Store, atau APK manual seperti Chrome) tidak perlu di-deploy dari Cendoryx untuk diatur.

1. Buka **Perangkat → perangkat Android → Aplikasi**, cari package ID atau namanya.
2. Label status berasal dari **policy grup yang terbit**, bukan bukti sudah diterapkan di perangkat.
3. Pilih **Tambah ke kiosk**, **Keluarkan dari kiosk**, **Blokir aplikasi**, atau **Hapus blokir**. Pilihan membuka policy grup perangkat tersebut sebagai draft; perangkat belum berubah.
4. Tinjau perubahan, klik **Simpan draft**, lalu **Terbitkan**. Konfirmasi menampilkan nama grup, jumlah perangkat aktif saat itu (termasuk yang offline), dan daftar perubahan aturan aplikasi.
5. Tunggu perangkat sinkron, lalu cek status penerapan di detail perangkat.

Aturan yang ditolak server: aplikasi yang sama di allowlist kiosk dan blocklist, kiosk multi-app tanpa `id.cendoryx.agent`, dan pemblokiran aplikasi agen Cendoryx itu sendiri. Untuk mengembalikan aturan aplikasi, pilih tindakan kebalikannya (mis. **Hapus blokir**), simpan draft, lalu terbitkan ulang. Uji dulu pada satu perangkat Device Owner di grup lab; jangan memblokir aplikasi pada grup produksi sebelum verifikasi.

### Tahapan Peluncuran Bertahap
1. **Fase 0 — Lab (1 minggu):** minimal 1 unit per merek (Zebra, Samsung, Xiaomi/Honeywell), seluruh tes matriks kompatibilitas lulus.
2. **Fase 1 — Pilot Site 1 (2 minggu, ~50 perangkat):** metrik gerbang di `/reports` hijau + 0 reset bug agent + latihan restore lulus.
3. **Fase 2 — Site 1 Penuh (~1.000 perangkat):** stabil 1 minggu tanpa insiden besar.
4. **Fase 3 — Peluncuran 4 Site (≤ 4.000 perangkat):** replikasi SOP enrollment & monitoring harian per site.
