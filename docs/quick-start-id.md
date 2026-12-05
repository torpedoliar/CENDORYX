# Panduan Cepat Deployment Produksi Cendoryx MDM

Panduan ini menjelaskan pemasangan **Cendoryx MDM** secara end-to-end untuk **pelanggan produksi** menggunakan installer native (Linux atau Windows Server), mulai dari instalasi hingga pendaftaran perangkat pertama dan pencadangan off-host.

> **Penting:** Untuk deployment pelanggan produksi, **selalu gunakan installer native** di bawah ini. File [`deploy/compose.prod.yml`](../deploy/compose.prod.yml) hanya untuk **developer / lab lokal** (wizard `/setup` tidak aktif tanpa `CENDORYX_DATA_DIR`, Backup UI tidak memiliki `pg_dump` di dalam container API, dan pembaruan satu-klik membutuhkan registry publik / manifest bertanda tangan).

---

## 1. Prasyarat

- **Server host:**
  - **Linux:** Ubuntu 22.04 / 24.04 atau Debian 12 (RHEL-family `dnf` *best effort*), dengan `systemd` aktif dan akses `root`/`sudo`.
  - **Windows Server:** Windows Server 2019/2022 (x64) dengan hak Administrator.
- **Jaringan & DNS:**
  - FQDN/IP untuk **Dashboard Admin** (mis. `mdm.example.com`) di belakang reverse proxy HTTPS (`:443` -> `:8080`).
  - FQDN/IP untuk **Jalur Agen Perangkat** (mis. `mdm-agent.example.com:8443` atau `mdm.example.com:8443`) yang dapat dijangkau perangkat Android/Windows.
- **Paket rilis Cendoryx:**
  - Linux: `cendoryx-<versi>-linux-<amd64|arm64>-online.tar.gz` atau `-offline.tar.gz` (membawa `.deb` PostgreSQL 16).
  - Windows: `cendoryx-server-<versi>-x64.msi` (membawa PostgreSQL 16 privat).
- **APK agen Android (`id.cendoryx.agent`):** file APK rilis yang sudah ditandatangani dengan APK Signature Scheme v2/v3 (bila mendaftarkan perangkat Android).

---

## 2. Instalasi Native

### Opsi A — Linux (`deploy/linux/install.sh`)

Ekstrak paket rilis lalu jalankan `install.sh` sebagai `root`. Untuk rincian lengkap lihat [`deploy/linux/README.md`](../deploy/linux/README.md).

```bash
tar xzf cendoryx-<versi>-linux-amd64-offline.tar.gz
cd cendoryx-<versi>-linux-amd64-offline

# Mode interaktif (menanyakan port dashboard, port perangkat, dan IP reverse proxy):
sudo bash install.sh --dashboard-https

# Atau mode unattended:
sudo bash install.sh --unattended \
  --proxy-ip <IP_REVERSE_PROXY> \
  --dashboard-port 8080 \
  --agent-port 8443 \
  --dashboard-https
```

Penjelasan opsi utama (`install.sh`):
- `--dashboard-https`: menambahkan `CENDORYX_COOKIE_SECURE=1` ke `/etc/cendoryx/cendoryx.conf` (wajib bila dashboard diakses lewat reverse proxy HTTPS).
- `--proxy-ip <IPv4>`: membatasi rule firewall `ufw`/`firewalld` untuk kedua port agar hanya menerima koneksi dari IP proxy tersebut.
- `--dashboard-port <port>` (default `8080`) dan `--agent-port <port>` (default `8443`).

Setelah selesai, baca kode setup sekali pakai:

```bash
sudo cat /var/lib/cendoryx/setup-code.txt
```

### Opsi B — Windows Server (`cendoryx-server-<versi>-x64.msi`)

Jalankan installer MSI sebagai **Administrator** (lewat GUI atau silent install). Untuk rincian lengkap lihat [`deploy/windows/README.md`](../deploy/windows/README.md).

```powershell
# Silent install dari Command Prompt / PowerShell Administrator:
msiexec /i cendoryx-server-<versi>-x64.msi PROXYIP=<IP_REVERSE_PROXY> DASHBOARDPORT=8080 AGENTPORT=8443 /qn /l*v install.log
```

Jika dashboard diakses melalui reverse proxy HTTPS, aktifkan flag cookie Secure dengan menjalankan `setup.ps1` (atau menambahkan `CENDORYX_COOKIE_SECURE=1` ke `%ProgramData%\Cendoryx\cendoryx.conf` lalu restart service `Cendoryx`):

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode install -ProxyIp <IP_REVERSE_PROXY> -DashboardPort 8080 -AgentPort 8443 -DashboardHttps
```

Setelah selesai, periksa baris `SETUP REQUIRED` di `%ProgramData%\Cendoryx\logs\setup.log`, lalu baca kode setup dari `%ProgramData%\Cendoryx\data\setup-code.txt` sebagai Administrator.

---

## 3. Firewall & Reverse Proxy (`:8080` vs `:8443`)

Cendoryx memisahkan dua listener jaringan dengan fungsi keamanan yang berbeda:

| Port default | Listener & peran | Cara publikasi yang benar |
|---|---|---|
| `:8080` (`CENDORYX_LISTEN_ADDR`) | **Dashboard Web & Admin API** (HTTP polos di host) | Diterminasi HTTPS oleh reverse proxy (mis. Caddy, Zoraxy, Nginx Proxy Manager) di `:443`. **Jangan** ekspos `:8080` langsung ke internet. |
| `:8443` (`CENDORYX_AGENT_LISTEN_ADDR`) | **Jalur Agen Perangkat** (TLS + mTLS + SPKI pin di proses Go) | **JANGAN** diterminasi TLS-nya oleh reverse proxy. Perangkat harus langsung terhubung ke host `:8443` atau melalui **L4 TCP/TLS passthrough** tanpa pemutusan TLS. |

### Contoh Reverse Proxy dengan Caddy

Lihat contoh konfigurasi siap pakai di [`deploy/caddy/Caddyfile.example`](../deploy/caddy/Caddyfile.example). Caddy hanya memproksi dashboard `:8080` ke HTTPS (`:443`) dengan dukungan WebSocket dan `X-Forwarded-Proto` otomatis, **tanpa** menyentuh jalur agen `:8443`.

### Catatan Aturan Firewall

- Saat Anda mengisi `--proxy-ip` (Linux) atau `PROXYIP` / `-ProxyIp` (Windows), installer membuat aturan firewall untuk port `:8080` **dan** `:8443` agar hanya menerima trafik dari IP proxy tersebut (cocok bila proxy melakukan L4 TCP stream passthrough untuk `:8443`).
- Jika perangkat Android/Windows di jaringan pabrik atau VPN terhubung **langsung** ke server Cendoryx pada port `:8443` (tanpa melalui proxy L4), buka aturan firewall TCP port `:8443` dari subnet perangkat Anda.
- Pastikan port `:8080` tetap hanya dapat diakses dari reverse proxy (atau `127.0.0.1` bila proxy berada di host yang sama).

---

## 4. Wizard Setup Pertama

Wizard setup otomatis muncul di halaman utama dashboard (`https://<domain-dashboard>/`) selama instalasi belum memiliki administrator (`CENDORYX_DATA_DIR` aktif dan server menjawab `503 setup_required` pada probe sesi awal):

1. Buka URL dashboard di browser; halaman **Setup pertama** akan langsung tampil.
2. **Langkah 1 — Kode setup:** Masukkan kode 20 karakter (`XXXXX-XXXXX-XXXXX-XXXXX`) dari `setup-code.txt` (`/var/lib/cendoryx/setup-code.txt` di Linux atau `%ProgramData%\Cendoryx\data\setup-code.txt` di Windows).
3. **Langkah 2 — Organisasi:** Isi nama organisasi, nama lokasi (site) pertama, zona waktu IANA (mis. `Asia/Jakarta`), dan nama grup perangkat pertama.
4. **Langkah 3 — Admin pertama:** Isi nama, email login, dan kata sandi (minimal 12 karakter). Anda dapat langsung mengaktifkan 2FA (TOTP) pada langkah ini.
5. **Langkah 4 — Alamat:**
   - **URL dashboard:** alamat HTTPS yang dibuka admin (mis. `https://mdm.example.com`).
   - **Alamat perangkat (`host:port`):** alamat dan port `:8443` yang dihubungi perangkat (tidak boleh `localhost`, `127.0.0.1`, atau `0.0.0.0`).
   - **Server SMTP & Alamat pengirim (opsional):** untuk pengiriman email peringatan/undangan.
6. **Langkah 5 — Periksa & Selesaikan setup:** Klik **Selesaikan setup**. Server menutup wizard secara permanen dan menghapus `setup-code.txt`. Login menggunakan akun owner yang baru dibuat.

### Lengkapi Proxy Tepercaya di Pengaturan Jaringan

Setelah login, buka **Pengaturan → Pengaturan instalasi → Jaringan** (`#/settings`):
- Pastikan **URL dashboard (lewat proxy)** dan **Alamat perangkat (host atau host:port)** sudah sesuai.
- Isi **Proxy tepercaya (IP atau CIDR)** (`network.trusted_proxies`) dengan IP/CIDR reverse proxy Anda (mis. `127.0.0.1/32` bila Caddy berada di host yang sama, atau `<IP_REVERSE_PROXY>/32`). Ini wajib agar header `X-Forwarded-Proto` dan `X-Forwarded-For` dari proxy dipercaya oleh server untuk deteksi skema dan rate-limiter login per klien.
- Klik **Simpan**.

---

## 5. Unggah APK Agen & Cek Kesehatan Server

### Unggah APK Agen Android

1. Buka **Pengaturan → Pengaturan instalasi → APK Agent** (`#/settings`).
2. Pilih file APK rilis agen Cendoryx (`id.cendoryx.agent`) yang sudah ditandatangani dengan APK Signature Scheme v2 atau v3.
3. Pilih opsi **Tawarkan juga ke perangkat terdaftar** (`Ya, di kanal stable` untuk pembaruan mandiri agen, atau `Tidak, hanya untuk QR baru`).
4. Klik **Unggah**. Server membaca metadata versi dan checksum sertifikat tanda tangan secara otomatis untuk disematkan ke QR provisioning.

### Verifikasi Kesehatan & Kesiapan Server

1. **Endpoint HTTP liveness & readiness:**
   - `GET /healthz` harus menjawab HTTP `200` (`{"status":"ok"}`).
   - `GET /readyz` harus menjawab HTTP `200` (`{"status":"ready",...}`) — menandakan koneksi PostgreSQL sehat.
2. **Halaman Kesehatan sistem di UI (`#/health`):**
   - Buka menu **Kesehatan sistem** (`#/health`).
   - Periksa kartu **Kesiapan penyiapan perangkat**: pastikan lencana **Skrip ADB USB: Siap** dan **QR perangkat kosong: Siap** berwarna hijau. Jika masih ada item peringatan, ikuti tautan ke **Pengaturan** untuk melengkapinya.
   - Pastikan kartu **PostgreSQL**, **Kapasitas disk**, dan **Sertifikat** berstatus normal.

---

## 6. Buat Grup & Terbitkan Kebijakan

1. **Organisasi & Grup (`#/organization` dan `#/groups`):**
   - Jika perlu lokasi baru, buka **Organisasi** (`#/organization`) lalu tambahkan lokasi beserta zona waktu IANA (dan geofence opsional).
   - Untuk membuat grup perangkat baru, buka **Grup** (`#/groups`) atau **Organisasi** (`#/organization`), pilih lokasi dan mode kerja perangkat:
     - `Khusus` (`dedicated`): satu perangkat untuk penggunaan tetap.
     - `Bersama, scan untuk login` (`shared_login`): perangkat bergantian antar shift dengan Check In operator.
     - `Bersama, anonim` (`shared_anonymous`): perangkat bergantian tanpa pencatatan operator.
   - Setiap grup baru otomatis memiliki satu kebijakan kosong.
2. **Terbitkan Kebijakan (`#/policies`):**
   - Buka menu **Kebijakan** (`#/policies`) dan pilih kebijakan milik grup target.
   - Atur pembatasan perangkat (kamera, USB, opsi developer, reset pabrik, PIN kunci layar), daftar aplikasi / kiosk, filter web, atau lokasi.
   - Klik tombol **Terbitkan** agar versi pertama (`v1`) aktif dan siap diterapkan perangkat saat mendaftar.

---

## 7. Daftarkan (Enroll) Perangkat Pertama

Buka menu **Pendaftaran** (`#/enrollment`).

### A. Android — Via QR Code (Perangkat Reset Pabrik)

1. Pastikan berada di tab **Android (QR & Skrip ADB)**.
2. Pada panel **Terbitkan token**, pilih **Grup tujuan**, masa berlaku, dan jumlah maksimum perangkat.
3. *(Opsional)* Buka bagian **Wi-Fi untuk perangkat yang di-reset pabrik** lalu isi SSID dan kata sandi Wi-Fi agar setup wizard Android terhubung ke Wi-Fi secara otomatis sebelum mengunduh APK agen.
4. Klik **Terbitkan token** untuk menampilkan QR penyiapan perangkat.
5. Di perangkat Android yang baru di-reset pabrik (0 akun Google/Mi/Samsung):
   - Pada layar sambutan Android, ketuk area kosong **6 kali** hingga pemindai QR terbuka.
   - Pindai QR dari dashboard; perangkat akan tersambung ke Wi-Fi, mengunduh agen, memverifikasi sertifikat tanda tangan, dan mendaftar via mTLS.

### B. Android — Via Skrip ADB USB

Cocok untuk penyiapan perangkat lewat kabel USB tanpa memindai QR:

1. Di tab **Android (QR & Skrip ADB)**, buka bagian **Skrip penyiapan perangkat ADB USB**.
2. Pilih **Grup tujuan**, **OS komputer operator** (`Windows (.ps1)` atau `macOS / Linux (.sh)`), dan **Jumlah perangkat** (`1–50`; setiap perangkat mendapat 1 token sekali pakai yang berlaku 30 menit).
3. Klik **Unduh skrip penyiapan ADB**.
4. Di perangkat Android yang baru di-reset pabrik: lewati setup wizard secara offline (0 akun Google/Samsung/Mi) dan aktifkan **Opsi Pengembang → USB Debugging**.
5. Hubungkan perangkat ke komputer operator melalui USB lalu jalankan perintah yang ditampilkan di UI:
   - Windows PowerShell: `powershell -ExecutionPolicy Bypass -File .\<nama-file>.ps1`
   - macOS / Linux: `chmod 600 ./<nama-file>.sh && bash ./<nama-file>.sh`
6. Jika proses terhenti sebelum selesai, klik **Cabut sisa token batch** di dashboard dan hapus file skrip dari komputer operator.

### C. Windows — Tab Windows (P8)

1. Pastikan prasyarat Windows terpenuhi (`URL publik agent` HTTPS bukan `localhost` dan `SPKI pin` server tersedia; APK Android tidak wajib untuk Windows).
2. Pada halaman **Pendaftaran**, pilih tab platform **Windows**.
3. Pilih **Grup tujuan** dan masa berlaku token (`1 jam`, `24 jam`, atau `7 hari` — token Windows selalu **sekali pakai / maks. 1 perangkat**).
4. Klik **Terbitkan token Windows**.
5. Letakkan file installer `cendoryx-agent.msi` di direktori kerja PowerShell pada PC Windows target *(catatan: MSI build internal saat ini belum ditandatangani Authenticode sehingga SmartScreen/AppLocker dapat memunculkan peringatan "Unknown publisher")*.
6. Buka **PowerShell sebagai Administrator** pada PC target, lalu jalankan perintah yang ditampilkan di UI (atau unduh via tombol **Unduh skrip .ps1** dan jalankan):
   - Langkah 1: `msiexec /i cendoryx-agent.msi /qn`
   - Langkah 2: `& "C:\Program Files\Cendoryx Agent\cendoryx-agent-windows.exe" enroll -server '<https://...>' -token '<TOKEN>' -pin '<SPKI_PIN>'`
7. **Segera hapus file `.ps1`** sementara dari PC target setelah pendaftaran berhasil karena file tersebut memuat token pendaftaran.

Setelah selesai, buka menu **Perangkat** (`#/devices`) dan pastikan perangkat tampil berstatus **Online**.

---

## 8. Backup Berkala & Kewajiban Salinan Off-Host

> **PERINGATAN KRITIS — KUNCI MASTER ADA DI DALAM BACKUP:**
> Arsip backup Cendoryx (`cendoryx-<trigger>-<timestamp>.tar.gz` di Linux atau `.zip` di Windows) berisi:
> 1. `db.dump` — dump PostgreSQL format custom (`-Fc`),
> 2. `data.tar.gz` / `data.zip` — seluruh isi `CENDORYX_DATA_DIR` (kunci & sertifikat CA PKI terkelola, APK agen, katalog aplikasi), dan
> 3. `cendoryx.conf` (atau `cendoryx.conf.enc`) — file bootstrap yang memuat **`CENDORYX_MASTER_KEY`** (kunci master untuk mendekripsi rahasia `instance_settings` dan kunci CA PKI terkelola) serta kata sandi database.

Lakukan hal berikut sebelum membawa server ke operasi harian:
1. Buka **Pengaturan → Pengaturan instalasi → Backup** (`#/settings`).
2. Aktifkan **Aktifkan backup terjadwal harian**, atur **Jam jadwal** (mis. `02:00`), dan isi **Frasa sandi enkripsi bootstrap** agar `cendoryx.conf` di dalam arsip terenkripsi menjadi `cendoryx.conf.enc` (Argon2id + AES-256-GCM). Simpan frasa sandi tersebut di pengelola sandi terpisah (tidak di server yang sama).
3. Klik **Backup sekarang** untuk menguji pembuatan arsip pertama, lalu periksa hasilnya di tabel riwayat dan kartu **Backup terakhir** pada **Kesehatan sistem** (`#/health`).
4. **Salin file arsip backup secara berkala ke penyimpanan di luar host (off-host)** seperti NAS terpisah, server backup terenkripsi, atau media offline. Tanpa salinan off-host (khususnya `cendoryx.conf` / `CENDORYX_MASTER_KEY` dan `data`), kerusakan disk host akan membuat sertifikat perangkat yang sudah terdaftar tidak dapat dipulihkan.
5. Lakukan uji pemulihan (*restore drill*) secara berkala di mesin bersih sesuai panduan [`deploy/linux/README.md`](../deploy/linux/README.md) atau [`deploy/windows/README.md`](../deploy/windows/README.md).
