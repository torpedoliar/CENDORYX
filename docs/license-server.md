# Cendoryx License Server

Server Lisensi adalah produk terpisah bagi vendor untuk mengelola pelanggan, instalasi Cendoryx MDM, penerbitan dan pencabutan lisensi v2, kode aktivasi sekali pakai, penandatanganan permintaan offline, serta jejak audit.

## Binary & Build

- **Paket sumber:** `server/cmd/central`
- **Nama binary:** `cendoryx-license-server` (Linux) / `cendoryx-license-server.exe` (Windows)
- **Build manual:**
  ```bash
  go build -buildvcs=false -ldflags "-X github.com/cendoryx/cendoryx/server/internal/buildinfo.Version=0.2.0" -o cendoryx-license-server ./cmd/central
  ```

## Instalasi Native

### Linux (Ubuntu 22.04/24.04, Debian 12, RHEL best-effort)

```powershell
# Bangun paket rilis (online / offline):
pwsh -File deploy/build-license-server-release.ps1 -Version 0.2.0 [-Offline]
```

```bash
tar xzf cendoryx-license-server-0.2.0-linux-amd64-online.tar.gz && cd cendoryx-license-server-0.2.0-linux-amd64-online
sudo bash install-license-server.sh
sudo bash install-license-server.sh --unattended --proxy-ip 10.0.0.2 --port 18800
sudo bash install-license-server.sh upgrade [--unattended]
sudo bash install-license-server.sh backup [--passphrase-file /root/bk.pass | --passphrase-fd 3 | --passphrase-stdin]
sudo bash install-license-server.sh restore <backup.tar.gz|backup.zip> [--passphrase-file /root/bk.pass | --passphrase-fd 3 | --passphrase-stdin] [--recovery-pack /root/recovery.json [--recovery-passphrase-file /root/rec.pass | --recovery-passphrase-fd 3 | --recovery-passphrase-stdin]] [--use-local-conf] [--reject-legacy-plaintext]
sudo bash install-license-server.sh uninstall [--purge]
```

### Windows Server (MSI All-in-One)

```powershell
pwsh -File deploy/build-license-server-windows.ps1 -Version 0.2.0 -PgZip E:\gotmp-k2\pg16-win.zip
msiexec /i release\cendoryx-license-server-0.2.0-x64.msi PROXYIP=10.0.0.2 PORT=18800 /qn /l*v install-ls.log
```

Lokasi Windows:
- Program: `C:\Program Files\Cendoryx License Server\`
- Bootstrap: `%ProgramData%\CendoryxLicenseServer\license-server.conf`
- Data & setup code: `%ProgramData%\CendoryxLicenseServer\data\`
- Backup off-host terenkripsi: `%ProgramData%\CendoryxLicenseServer\backups\`
- Snapshot lokal pre-upgrade: `%ProgramData%\CendoryxLicenseServer\snapshots\` (ACL `SYSTEM:F`, `Administrators:F` saja)
- Database cluster: `%ProgramData%\CendoryxLicenseServer\pgdata\` (port 54330+, `127.0.0.1`)
- Log & kode setup: `%ProgramData%\CendoryxLicenseServer\logs\setup.log`, `license-server.log`
- Services: `CendoryxLicenseServerPG`, `CendoryxLicenseServer`

## Backup Terenkripsi, Snapshot Pre-Upgrade & Transisi MSI `N-1 -> N`

- **Backup off-host (`backup`):** wajib passphrase minimal 12 karakter via `--passphrase-file`/`-PassphraseFile` (izin ketat, non-symlink), `--passphrase-stdin`/`-PassphraseStdin`, `CENDORYX_BACKUP_PASSPHRASE`, atau prompt interaktif tersembunyi. Flag `--passphrase` / `-Passphrase` di `argv` ditolak fail-closed. Arsip hanya memuat `db.dump`, `license-server.conf.enc` (Argon2id + AES-256-GCM format A2), serta `data.{tar.gz,zip}` tanpa `backups/`, `snapshots/`, `releases/`, maupun `setup-code.txt`.
- **Snapshot lokal pre-upgrade (`upgrade` / `-Mode preupgrade`):** ditulis otomatis tanpa passphrase ke `snapshots/cendoryx-license-pre-upgrade-<ts>.local.{tar.gz,zip}` berisi `db.dump`, `snapshot-manifest.json` (`has_bootstrap: false`), dan `data.{tar.gz,zip}` (tanpa `license-server.conf` maupun `.enc`). Snapshot ini hanya untuk rollback pada host asal dengan `--use-local-conf` / `-UseLocalConf`, dan ditolak fail-closed pada host kosong.
- **Kompatibilitas restore legacy:** arsip lama yang masih memuat `license-server.conf` polos tetap dipulihkan dengan peringatan agar operator merotasi `CENDORYX_CENTRAL_MASTER_KEY` dan kredensial DB (dapat ditolak dengan `--reject-legacy-plaintext` / `-RejectLegacyPlaintext`). Arsip ambigu yang memuat `.conf` dan `.enc` sekaligus selalu ditolak sebelum mutasi.
- **Transisi MSI Windows `N-1 -> N`:** saat `MajorUpgrade` pertama dari instalasi `N-1` ke `N`, Windows Installer mengeksekusi skrip `preupgrade` milik `N-1` sebelum `InstallFiles` menimpa file terpasang. Jika instalasi `N-1` meninggalkan `backups\cendoryx-license-pre-upgrade-*.zip` yang memuat `license-server.conf` polos, langkah `DoInstall` milik `N` akan mendeteksinya secara non-destruktif dan menulis peringatan ke `logs\setup.log`. Setelah memverifikasi upgrade sukses, hapus atau enkripsi ulang arsip lama tersebut dengan `-Mode backup`. Sejak `N -> N+1` dan seterusnya, `RunPreUpgrade` memakai `Return="check"` dan hanya menulis snapshot lokal bebas plaintext.
- **Pemulihan Tipe E (Master Key Baru + Paket Pemulihan):** mode `restore` menerima `--recovery-pack <file>` (Linux) / `-RecoveryPack <file>` (Windows) beserta jalur rahasia `--recovery-passphrase-file`/`--recovery-passphrase-fd`/`--recovery-passphrase-stdin` atau `-RecoveryPassphraseFile`/`-RecoveryPassphraseStdin` atau `CENDORYX_RECOVERY_PASSPHRASE` (flag `--recovery-passphrase`/`-RecoveryPassphrase` di `argv` ditolak fail-closed). Installer memvalidasi integritas paket pemulihan dan passphrase sebelum menyentuh layanan atau DB, lalu sesudah `pg_restore` dan migrasi menjalankan `restore-recovery-pack --reset-unreadable-secrets` untuk menyegel ulang kunci otoritas in-place (menjaga FK `license_issued`) dan mereset TOTP/pengaturan terenkripsi yang tidak dapat dibuka dengan master key baru.
- **Docker Compose:** backup dari dashboard (**Backup Sekarang** atau jadwal) tersimpan di volume `central_data` (`backups/cendoryx-license-*.zip`) dan hanya memuat database. Salin keluar (`docker compose cp central:/var/lib/cendoryx-license-server/backups/<file> .`), lalu pulihkan di host yang sama dengan `deploy/restore-license-server.sh <file>.zip --use-local-env`. Untuk pindah host pakai `deploy/backup-license-server.sh`, yang juga memuat env terenkripsi dan data.
- **Kebijakan Identitas Standby (`MDM L5`):** memulihkan backup Server Lisensi atau MDM ke host standby **wajib** menjaga standby terisolasi dan nonaktif sampai cutover resmi; dua instance aktif dengan identitas atau `CENDORYX_CENTRAL_MASTER_KEY` identik merupakan clone yang tidak dapat dicegah secara kriptografis pada mode offline.
- **Kesiapan Windows SCM & `failureflag`:** `CendoryxLicenseServer` menunggu listener HTTP siap sebelum melapor `RUNNING` ke SCM dan keluar dengan `Win32ExitCode = 1` jika gagal saat startup atau runtime. `setup-license-server.ps1` menyetel `sc.exe failureflag <service> 1` pada `CendoryxLicenseServer` dan `CendoryxLicenseUpdater` agar SCM menjalankan aksi restart otomatis pada non-zero exit code.

## Kompatibilitas & Rollback (`PR-A4`)

- `PR-A4` tidak menambah atau mengubah kolom/migrasi database, sehingga binary `N-1` tetap kompatibel penuh terhadap skema DB.
- Untuk rollback ke `N-1`: hentikan layanan, pulihkan binary `N-1` (gunakan snapshot lokal dengan `--use-local-conf` / `-UseLocalConf` bila melakukan rollback di host yang sama), dan nyalakan kembali layanan. Setelan `failureflag 1` pada Windows SCM tetap aman untuk `N-1`. Bila pemulihan Tipe E telah membersihkan TOTP operator atau rahasia pengaturan, operator tetap harus mendaftarkan ulang 2FA dan mengisi kembali rahasia tersebut.

## Rotasi Authority Key Dua Tahap (`PR-A5`)

1. **Prepare (`POST /v1/authority-keys/prepare`, Owner + step-up):** membuat kunci baru `k{N+1}` berstatus `staged` (`active = false`) tanpa menandatangani lisensi baru, lalu mengembalikan nilai `CENDORYX_EMBEDDED_LICENSE_KEYS` berisi semua kunci non-revoked (`active` + `staged` + `retired`).
2. **Distribute:** bangun dan distribusikan rilis MDM dengan seluruh kunci non-revoked tertanam. Saat check-in (`POST /v1/installations/checkin`) dan kueri rilis (`POST /v1/installations/releases`), MDM mengirim kapabilitas trust melalui header terautentikasi `X-Cendoryx-Trust-Caps` dan `X-Cendoryx-Trust-Caps-Sig` (tanpa mengubah JSON body agar tetap kompatibel dengan Central `N-1`).
3. **Readiness & Activate (`GET /v1/authority-keys/{id}/readiness` -> `POST /v1/authority-keys/{id}/activate`, Owner + step-up):** mengevaluasi bucket `ready`, `not_trusted`, `n_minus_1_or_stale`, dan `offline_unverified` (jendela stale default 72 jam). Secara default (`force: false`), aktivasi ditolak `409 fleet_not_ready` bila ada bucket penghambat; opsi darurat/out-of-band memerlukan `force: true` dan `force_reason` (`1–500` karakter).
4. **Retire / Rollback & Revoke (`POST /v1/authority-keys/{id}/retire` & `/revoke`, Owner + step-up):**
   - Kunci `retired` (non-kompromi) dapat diaktifkan kembali (`POST /v1/authority-keys/{kN}/activate`, `retired -> active`).
   - Kunci `revoked` bersifat **permanen/irreversible**, tidak dapat diaktifkan kembali maupun masuk ke `KeyRing()`, serta private key-nya dikosongkan dari memori. Kunci `active` tidak dapat langsung di-revoke sebelum ada kunci pengganti aktif (`409`).
5. **Kompatibilitas N-1 & Prosedur Rollback (`PR-A5`):**
   - Migrasi `0010_authority_rotation_states.sql` bersifat expand-only dengan kolom `active` dan unique partial index `license_authority_key_one_active_idx` tetap disinkronkan secara atomik (`active = (state = 'active')`), sehingga tidak memerlukan down-migration SQL.
   - MDM baru tetap dapat check-in ke Central `N-1` (header `X-Cendoryx-Trust-Caps*` diabaikan Central `N-1`).
   - **Syarat wajib sebelum rollback binary:** jika `k{N+1}` sudah diaktifkan sementara masih ada armada MDM `N-1`/offline yang hanya mempercayai `k{N}`, aktifkan kembali kunci lama terlebih dahulu lewat `POST /v1/authority-keys/{kN}/activate` **sebelum** menurunkan binary Central atau MDM. Jangan rollback ke binary `N-1` apabila terdapat kunci `revoked` yang harus tetap dibedakan dari `retired`.

## Wizard Setup Pertama & Paket Pemulihan Terenkripsi

Pada instalasi baru tanpa operator:
1. Semua endpoint `/v1/*` selain `/v1/setup*`, `/v1/version`, `/healthz`, dan `/readyz` menjawab `503 setup_required`.
2. Binary mencetak kode setup sekali pakai di log dan di `<data_dir>/setup-code.txt` (`0600`).
3. Di UI browser, operator memverifikasi kode setup, membuat akun **owner** pertama dengan **2FA TOTP wajib** (rekomendasi tetap diaktifkan), menyetel URL publik & proxy tepercaya, serta **wajib mengunduh paket pemulihan terenkripsi** (Argon2id + AES-256-GCM) atau memulihkan kunci dari paket pemulihan DR lama (`POST /v1/setup/restore-recovery`). Sejak MDM #225, wizard juga menawarkan **"Lewati untuk sekarang"** (`skip_totp_enrollment: true`) hanya pada setup owner pertama di instalasi baru — kode setup dan paket pemulihan tetap wajib pada kedua jalur. Statusnya disimpan di server (`license_operator.totp_deferred`, hanya owner pertama), owner tersebut dapat masuk tanpa kode sampai 2FA diaktifkan dari **Pengaturan → Keamanan 2FA saya** (atau tab Operator). Selama belum enroll, owner deferred hanya boleh membuka konsol **read-only** dan self-enrollment 2FA miliknya sendiri; semua mutasi administratif ditolak `403 totp_required` di gate sesi: pembuatan/perubahan operator lain, pengelolaan faktor akun lain, `PUT /v1/settings`, release token, unggah rilis via sesi owner, self-update apply/upload, backup manual, operasi kunci otoritas, rekey, dan ekspor paket pemulihan. Pengecualian dicabut atomik saat TOTP pertama diaktifkan atau di-reset; akun lama, akun kedua, dan akun pasca-reset tidak pernah mendapatkannya.
4. Wizard menolak selesai (`409 recovery_pack_required`) sebelum paket pemulihan diunduh atau dipulihkan.
5. Setelah rotasi kunci (`k2`, dst.), UI menampilkan pengingat untuk mengunduh ulang paket pemulihan terbaru (`POST /v1/recovery-pack`).

## Konfigurasi

`cendoryx-license-server` membaca file bootstrap lewat `-config <path>`, `CENDORYX_CENTRAL_CONFIG`, atau path default (`/etc/cendoryx/license-server.conf` / `%ProgramData%\Cendoryx\license-server.conf`), ditimpa variabel lingkungan:

| Kunci | Wajib | Default | Keterangan |
|---|---|---|---|
| `CENDORYX_CENTRAL_DATABASE_URL` | Ya | — | URL PostgreSQL Server Lisensi |
| `CENDORYX_CENTRAL_MASTER_KEY` | Ya | — | Kunci AES-256 base64 (32 byte) untuk kunci otoritas, seed 2FA & rahasia pengaturan |
| `CENDORYX_CENTRAL_LISTEN_ADDR` | Tidak | `127.0.0.1:18800` | Alamat dan port HTTP listener |
| `CENDORYX_CENTRAL_DATA_DIR` | Tidak | `""` | Direktori `setup-code.txt`, backup default, dan penyimpanan rilis |
| `CENDORYX_CENTRAL_BACKUP_DATABASE_URL` | Tidak | `CENDORYX_CENTRAL_DATABASE_URL` | URL PostgreSQL untuk `pg_dump` saat backup |
| `CENDORYX_CENTRAL_PG_DUMP` | Tidak | auto | Path eksplisit binary `pg_dump` |
| `CENDORYX_CENTRAL_ALLOWED_ORIGINS` | Tidak | `""` | Origin CORS/CSRF tambahan (pisah koma) |
| `CENDORYX_CENTRAL_TRUST_PROXY` | Tidak | `0` | Jumlah proxy tepercaya untuk `X-Forwarded-For` (`0–5`) |
| `CENDORYX_CENTRAL_COOKIE_SECURE` | Tidak | `0` | Paksa `Secure` pada cookie sesi |
| `CENDORYX_CENTRAL_SESSION_HOURS` | Tidak | `8` | Lama sesi operator dalam jam (`1–72`) |

## CLI Darurat & Pemulihan

- `bootstrap-operator --email ... --password ... [--name ...] [--role owner]` — membuat operator + mencetak `TOTP_SECRET` dan `OTPAUTH_URI`.
- `restore-recovery-pack --file cendoryx-license-recovery-pack.json [--passphrase-file <path> | --passphrase-fd <n>] [--reset-unreadable-secrets] [--verify-only]` — memulihkan seluruh pasangan kunci otoritas ke DB dan menyegel ulang di bawah master key instalasi aktif tanpa memutus FK `license_issued` (membaca `CENDORYX_RECOVERY_PASSPHRASE`, `--passphrase-file`, atau `--passphrase-fd`; menolak `--passphrase` di `argv`). Tanpa `--reset-unreadable-secrets`, perintah gagal bersih sebelum mutasi DB jika ada TOTP operator atau pengaturan terenkripsi yang tidak dapat dibuka dengan master key baru; dengan `--reset-unreadable-secrets`, secret yang tak terbaca direset/dibersihkan secara teraudit (tanpa mencatat nilai rahasia). `--verify-only` memvalidasi paket dan passphrase tanpa menyentuh DB.
- `encrypt-bootstrap [--passphrase-file <path> | --passphrase-fd <n>] <in.conf> <out.conf.enc>` — mengenkripsi file bootstrap ke format A2 (`CENDORYX_BACKUP_PASSPHRASE` / file / fd, minimal 12 karakter, menolak `--passphrase` di `argv`).
- `decrypt-bootstrap [--passphrase-file <path> | --passphrase-fd <n>] <in.conf.enc> <out.conf>` — mendekripsi bootstrap terenkripsi dari arsip backup (`CENDORYX_BACKUP_PASSPHRASE` / file / fd, menolak `--passphrase` di `argv`).

## Peran RBAC & Permukaan API

- **RBAC:** `viewer` (baca konsol & audit), `operator` (+ pelanggan, kode aktivasi, terbit/ubah/cabut lisensi, signing offline), `owner` (+ operator, rotasi kunci, pengaturan, paket pemulihan, backup).
- **Setup & Pengaturan:** `GET /v1/setup`, `POST /v1/setup/{verify,totp,recovery-pack,restore-recovery,complete}`, `GET/PUT /v1/settings`, `POST /v1/recovery-pack`, `GET /v1/backups`, `POST /v1/backups/run`.
- **Auth & Konsol:** `POST /v1/auth/{login,logout}`, `GET /v1/auth/me`, `GET/POST/PATCH /v1/operators*`, `POST /v1/operators/{id}/2fa/{setup,enable,disable}`, `GET/POST/PATCH /v1/customers*`, `GET /v1/installations*`, `POST /v1/installations/{id}/licenses`, `POST /v1/licenses/{id}/revoke`, `GET/POST /v1/activation-codes*`, `POST /v1/offline/sign`, `GET /v1/authority-keys`, `POST /v1/authority-keys/prepare`, `GET /v1/authority-keys/{id}/readiness`, `POST /v1/authority-keys/{id}/{activate,retire,revoke}`, `POST /v1/authority-keys/rotate`, `GET /v1/audit`.
- **Rilis Bertanda Tangan:** `GET/POST /v1/releases`, `GET /v1/releases/{id}/manifest`, `GET /v1/releases/{id}/artifacts/{filename}`, `GET/POST /v1/release-tokens`, `POST /v1/release-tokens/{id}/revoke` (`CENDORYX_RELEASE_PUBLIC_KEYS` / `release.EmbeddedReleaseKeys`).
- **Instalasi Cendoryx (Ed25519):** `POST /v1/installations/activate` dan `POST /v1/installations/checkin`.
