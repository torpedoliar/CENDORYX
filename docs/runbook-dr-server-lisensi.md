# Runbook DR Server Lisensi

## Sebelum insiden

- Pasang Server Lisensi sesuai [panduan instalasi](license-server.md). Gunakan HTTPS, batasi akses konsol operator, aktifkan 2FA, dan simpan daftar `key_id` serta kunci publik yang tertanam pada biner MDM. Jangan arahkan MDM ke otoritas baru dengan kunci yang tidak dipercaya biner.
- Di Pengaturan, jadwalkan backup, isi passphrase untuk mengenkripsi bootstrap, lalu pilih **Backup sekarang**. Pastikan status sukses, ukuran tidak nol, dan SHA-256 salinan cocok dengan riwayat. Arsip dapat memuat data sensitif walau bootstrap terenkripsi; simpan pada media terenkripsi, terpisah dari A, dengan hak akses minimum dan retensi yang disepakati.
- Unduh paket pemulihan terenkripsi dan unduh lagi setiap rotasi kunci. Simpan paket, arsip DB, dan passphrase di lokasi terpisah. Salin juga artefak rilis yang ditandatangani dari direktori penyimpanan rilis; backup aplikasi ZIP tidak mencakup direktori rilis. Uji bahwa operator cadangan dapat mengambil backup dan passphrase.

## Kebijakan Identitas Standby (`MDM L5`)

- Memulihkan backup Server Lisensi atau server MDM ke host standby **wajib** menjaga host standby tetap **terisolasi dari jaringan dan nonaktif (stopped)** hingga cutover resmi.
- Menjalankan dua instance aktif bersamaan dengan identitas Ed25519 (`instance.id`) atau `CENDORYX_CENTRAL_MASTER_KEY` yang identik adalah skenario **clone** yang tidak dapat dicegah secara kriptografis pada mode offline (pada mode online akan memicu peringatan `duplicate_identity`).
- Sebelum menyalakan B (atau standby mana pun), pastikan A sudah dipisahkan dari jaringan atau dimatikan terlebih dahulu.

## Pulihkan layanan ke B

1. Catat waktu awal insiden dan waktu backup terakhir. Jangan reset atau enroll ulang perangkat. MDM terus memakai lisensi lokal sampai kedaluwarsa, lalu masa tenggang 14 hari. Pantau peringatan dan jangan mengandalkan tenggang sebagai pengganti DR.
2. Pisahkan A dari jaringan jika masih hidup. Siapkan B **kosong dan terisolasi**, versi sama dengan A, disk cukup, PostgreSQL kompatibel, serta akses ke backup dan master key asal melalui bootstrap backup (atau paket pemulihan untuk jalur Tipe E). Jangan jalankan restore pada DB produksi yang sedang dipakai: mode restore mengganti DB tujuan.
3. Jalankan mode `restore` dari paket installer: Linux `sudo bash install-license-server.sh restore <backup.tar.gz|backup.zip> [--passphrase-file <path> | --passphrase-fd <n> | --passphrase-stdin]`; Windows dari PowerShell Administrator `& '<folder-instalasi>\setup-license-server.ps1' -Mode restore -Backup '<backup.zip>' [-PassphraseFile '<path>' | -PassphraseStdin]`. Berikan passphrase lewat jalur rahasia (`--passphrase-file`/`-PassphraseFile`, `--passphrase-stdin`/`-PassphraseStdin`, `CENDORYX_BACKUP_PASSPHRASE`, atau prompt tersembunyi); flag `--passphrase`/`-Passphrase` di `argv` ditolak fail-closed. Catatan:
   - Arsip off-host terenkripsi A2 (`license-server.conf.enc`) adalah jalur standar untuk pemulihan ke B kosong.
   - Snapshot lokal pre-upgrade (`snapshots/cendoryx-license-pre-upgrade-*.local.{tar.gz,zip}`) **tidak** memuat `license-server.conf(.enc)`, ditolak fail-closed pada host kosong, dan hanya boleh dipakai untuk rollback host asal dengan `--use-local-conf` / `-UseLocalConf` (atau dengan `--recovery-pack` / `-RecoveryPack` pada pemulihan Tipe E).
   - Arsip legacy plaintext (`license-server.conf` polos) tetap diterima untuk kompatibilitas dengan peringatan rotasi master key/kredensial DB (gunakan `--reject-legacy-plaintext` / `-RejectLegacyPlaintext` untuk menolak); arsip ambigu yang memuat `.conf` dan `.enc` sekaligus selalu ditolak sebelum mutasi.
   - **Jalur Tipe E (Master Key Baru + Paket Pemulihan):** tambahkan `--recovery-pack <file>` (Linux) atau `-RecoveryPack <file>` (Windows) dengan passphrase melalui `--recovery-passphrase-file`/`--recovery-passphrase-fd`/`--recovery-passphrase-stdin` atau `-RecoveryPassphraseFile`/`-RecoveryPassphraseStdin` atau `CENDORYX_RECOVERY_PASSPHRASE` (flag `--recovery-passphrase`/`-RecoveryPassphrase` di `argv` ditolak fail-closed). Installer memvalidasi integritas arsip, `pg_restore -l`, port, serta paket pemulihan + passphrase sebelum menyentuh DB, lalu menjalankan `restore-recovery-pack --reset-unreadable-secrets` sebelum layanan dinyalakan.
   Ikuti [panduan instalasi](license-server.md) untuk opsi per platform. Jangan menayangkan B bila restore melaporkan error walaupun `/readyz` sukses.
4. Cek `/readyz`, login operator dengan 2FA, cocokkan `key_id` dan kunci publik dengan A. Periksa pelanggan, instalasi, lisensi/pencabutan dan audit sampai waktu backup. Sesuaikan port, URL publik, daftar proxy, tujuan backup dan direktori rilis sesuai B. Pulihkan artefak rilis bila perlu; verifikasi hash dan manifest sebelum menyajikannya.
   - **Khusus pasca-pemulihan Tipe E (Master Key Baru):** karena `CENDORYX_CENTRAL_MASTER_KEY` baru tidak dapat mendekripsi rahasia lama di DB, `restore-recovery-pack --reset-unreadable-secrets` menyegel ulang seluruh `license_authority_key` in-place (menjaga `license_issued` FK dan histori lisensi tetap utuh), mengosongkan `totp_secret_sealed` operator yang tak terbaca (operator login dengan kata sandi lalu wajib mendaftarkan ulang TOTP melalui state `totp_enrollment_required`), serta membersihkan pengaturan terenkripsi (`notify.smtp_password`, `notify.telegram_bot_token`, `backup.passphrase`) dengan jejak audit tanpa nilai rahasia. Masukkan kembali `backup_passphrase` (>= 12 karakter) serta kredensial SMTP/Telegram bila digunakan, lalu uji backup baru.
5. Alihkan DNS/proxy ke B bila hostname dan sertifikat tetap sah; jika alamat berubah, pada MDM buka **Pengaturan → Lisensi → Ganti Server Lisensi**. Periksa check-in terverifikasi di dua instalasi uji dan terima perpanjangan dari B. Catat waktu B siap dan waktu kedua instalasi berhasil. Jangan menyalakan kembali A sebagai otoritas aktif sebelum rekonsiliasi agar data penerbitan tidak bercabang.

## Kompatibilitas & Rollback (`PR-A4`)

- **Kompatibilitas skema:** `PR-A4` tidak menambahkan migrasi SQL baru; DB hasil pemulihan tetap terbaca oleh binary `N-1`.
- **Rollback binary / instalasi:** bila upgrade atau perubahan harus dibatalkan, hentikan layanan (`CendoryxLicenseServer` / `cendoryx-license-server`), kembalikan binary `N-1` (pada host yang sama dapat memakai snapshot pra-upgrade dengan `--use-local-conf` / `-UseLocalConf`), lalu nyalakan ulang layanan. Setelan `failureflag 1` pada Windows SCM tetap aman bagi `N-1`. Bila pemulihan Tipe E sudah mereset TOTP operator dan pengaturan terenkripsi, pendaftaran ulang 2FA dan pengisian ulang pengaturan rahasia tetap harus diselesaikan.

## Darurat: hanya paket pemulihan tersedia

- Pulihkan paket pada Server Lisensi B yang terisolasi lewat wizard atau CLI `restore-recovery-pack` sesuai [panduan](license-server.md). Paket hanya mengembalikan kunci, bukan pelanggan, histori, pencabutan, atau registrasi. Verifikasi status kontrak/pencabutan dengan sumber terpisah sebelum menerbitkan ulang.
- Dari MDM yang tetap berjalan, unduh permintaan offline bertanda tangan. Operator membuka penerbitan offline, memilih pelanggan, seat, edisi dan jangka, lalu menandatangani permintaan. Kembalikan berkas lewat saluran tepercaya. Instance admin mengunggah lisensi di MDM yang mengeluarkan permintaan dan memeriksa perubahan status. Jangan unggah berkas yang sama ke instalasi lain. Impor offline memutus check-in online; sambungkan lagi setelah registrasi tersedia dan B siap.

## MDM tanpa internet setelah database hilang atau dipulihkan

Berlaku untuk MDM 0.3.0 ke atas (lisensi format v3). **Bila pelanggan tidak butuh perubahan apa pun, jangan tanda tangani apa pun:** lisensi yang sudah terpasang di MDM tetap berlaku.

### Langkah awal (sama untuk semua keadaan)

1. Perbarui dulu License Server ke versi yang memuat perbaikan ini. MDM tidak perlu diperbarui.
2. Pastikan jam License Server benar (NTP). Nomor urut file offline diambil dari jam itu, dan MDM menolak file yang tanggal terbitnya lebih dari 5 menit di depan jamnya.
3. Minta pelanggan mengunduh **file permintaan baru** dari MDM.
4. Di License Server, buka pelanggan, **Kode aktivasi & pakai file**, lalu **Pakai file**; pilih pelanggan, unggah file, isi formulir, lalu klik **Periksa isian**. Belum ada yang ditandatangani. Baca kalimat pertama di layar dan ikuti keadaan A atau B di bawah.

### Keadaan A: layar menyebut "Server ini BELUM tercatat" (biasanya database kosong)

- Isi **TOTAL** jatah semua paket dan **edisi tertinggi** yang berhak dimiliki pelanggan menurut kontrak. Masa berlaku dihitung dari hari ini, jadi isi bulan sampai akhir kontrak.
- Cocokkan sidik jari kunci MDM lewat saluran terpisah: permintaan pertama yang ditandatangani mengikat kunci tersebut.
- File ini menggantikan seluruh paket di MDM.

### Keadaan B: layar menyebut "Server ini sudah tercatat" (biasanya cadangan lama)

**Jangan isi total.** Isian hanya mengubah paket utama; paket tambahan yang tercatat tetap dihitung.

- **Jatah perangkat:** jatah paket utama saja, yaitu total menurut kontrak dikurangi tambahan jatah yang tercantum di layar. Contoh: tercatat utama 40 + tambahan 10 dan kontraknya 50, isi **40** (hasil 50). Mengisi 50 menghasilkan 60, mengisi 60 menghasilkan 70.
- **Edisi:** edisi paket utama. Paket tambahan edisi tetap berlaku.
- **Durasi (bulan):** ditambahkan ke sisa masa paket utama, bukan dihitung dari hari ini. Isian bawaannya 12; minimal 1, jadi menandatangani selalu memperpanjang paket utama.
- Cocokkan bagian **Setelah file dibuat** dengan kontrak dan dengan halaman Lisensi di MDM pelanggan. Bila MDM punya paket yang tidak ada di **Tercatat sekarang** (terbit setelah cadangan dibuat), **jangan tanda tangani dulu**: terbitkan ulang paket itu lewat **Beri lisensi** pada server tersebut, lalu klik **Periksa isian** lagi. Tanpa itu, file baru menghapus paket tersebut dari MDM.
- Bila layar menyebut paket utama **diganti** (misalnya pindah antara berjangka dan permanen), masa berlaku dihitung dari hari ini.

### Selesai

5. Bila hasilnya sudah sesuai, isi **Kata sandi Anda** dan **Kode 6 angka dari aplikasi pengaman** lalu klik **Beri lisensi (buat file)**.
6. Bila layar menyebut format lama (v2), file permintaan berasal dari MDM sebelum 0.3.0; unduh ulang dari MDM yang benar.
7. Jangan memakai kode aktivasi untuk MDM yang sudah berlisensi v3: hasilnya v2.

## Pembaruan Cendoryx setelah DR & Transisi MSI `N-1 -> N`

Pulihkan fungsi lisensi dulu; jangan gabungkan perubahan versi dan failover. Pastikan backup terbaru dapat dibaca dan kedua instalasi check-in. Buka **Pengaturan → Pembaruan**, pilih rilis bertanda tangan yang sesuai kanal dan hak maintenance, lalu jadwalkan atau jalankan pada satu instalasi uji. Cek `/readyz`, `/v1/version`, operasi dashboard dan check-in; perluas rollout setelah lulus. Jika updater rollback, baca alasan di riwayat, cek versi lama dan data tetap tersedia, lalu hentikan rollout sampai penyebab jelas. Mekanisme dan bukti upgrade/rollback tercatat di Task 16 pada [rencana pilot](plans/2026-11-pilot-plan.md).

**Prosedur Transisi MSI Windows `N-1 -> N`:**
1. Sebelum menjalankan MSI `N` pada host `N-1`, ambil backup off-host terenkripsi jika belum ada dan verifikasi layanan `CendoryxLicenseServer` serta `CendoryxLicenseServerPG` sehat.
2. Pada `MajorUpgrade` pertama dari `N-1` ke `N`, Windows Installer menjalankan `RunPreUpgrade` memakai skrip `N-1` yang masih terpasang di host sebelum `InstallFiles`. Akibatnya, `N-1` dapat menulis satu arsip sementara `backups\cendoryx-license-pre-upgrade-*.zip` yang masih berisi `license-server.conf` polos.
3. Saat `DoInstall` milik `N` selesai, skrip `N` mendeteksi arsip legacy tersebut secara non-destruktif dan mencatat peringatan di `%ProgramData%\CendoryxLicenseServer\logs\setup.log`.
4. Setelah memverifikasi `/readyz` dan fungsi Server Lisensi `N` berjalan normal, hapus secara aman file `backups\cendoryx-license-pre-upgrade-*.zip` lama (atau buat backup baru via `-Mode backup`) agar tidak ada konfigurasi plaintext yang tertinggal di disk. Mulai upgrade `N -> N+1` dan seterusnya, `RunPreUpgrade` memakai `Return="check"` dan hanya menghasilkan snapshot lokal di `snapshots\`.

## Hasil latihan dan checklist — 2026-11-23

Lab lokal Windows 11, PostgreSQL 16 Docker, dua proses MDM dengan database dan identitas Ed25519 berbeda. A dan B memakai database terpisah; C memakai database dan master key baru untuk skenario hanya paket pemulihan.

- [x] Kedua MDM aktif secara independen di A dengan 50 seat.
- [x] Backup aplikasi sukses, SHA-256 cocok, bootstrap di arsip terenkripsi, paket pemulihan bisa dibuka dengan passphrase uji.
- [x] A dihentikan. Kedua MDM tetap memiliki lisensi `valid` dan menjawab `GET /v1/devices` dengan HTTP 200.
- [x] Restore DB ke B dengan `pg_restore --exit-on-error` dan dekripsi bootstrap. B siap, login 2FA berhasil, dan kunci publik otoritas cocok dalam **1,36 detik** sejak mulai menghentikan A.
- [x] Kedua MDM pindah ke B lewat API yang dipakai dashboard, check-in terverifikasi, dan lisensi naik ke 80 seat dalam **1,42 detik** sejak mulai menghentikan A.
- [x] C memulihkan kunci dari paket dengan master key berbeda. Berkas darurat diterima MDM tujuan (90 seat) dan ditolak MDM lainnya (HTTP 422).

Waktu ini hasil lab dengan backup tersedia lokal, bukan target RTO produksi; tidak termasuk instal bersih, pengambilan arsip dari lokasi terpisah, perubahan DNS, atau respons operator. Backup dibuat setelah dua aktivasi; keduanya ada di B. Latihan memverifikasi kontinuitas API dashboard, bukan koneksi perangkat fisik. Jalur restore lab memakai operasi inti dekripsi dan `pg_restore`, bukan installer elevated. Demo browser failover tercatat di Task 14; upgrade/rollback tercatat di Task 16.

### Verifikasi tambahan: restore Windows

`deploy/windows/test/check-license-server-unelevated.ps1` lulus **14/14** di Windows PowerShell 5.1: restore mengembalikan 5 migrasi, status setup, dan kunci otoritas yang sama. Pemanggilan dari shell campuran awalnya gagal karena PowerShell 5.1 mengambil modul `Microsoft.PowerShell.Archive` milik PowerShell 7 dari `PSModulePath`. Untuk mengulang tes dari shell campuran, set `$env:PSModulePath = [Environment]::GetEnvironmentVariable('PSModulePath', 'Machine')` **di proses Windows PowerShell 5.1 yang menjalankan tes**, lalu pastikan `(Get-Command Expand-Archive).Module.Path` menunjuk ke direktori Windows PowerShell. Uji ini tidak menjalankan layanan, firewall, atau ACL elevated sungguhan.

### Ulangi latihan lab

Gunakan DB PostgreSQL 16 **khusus tes** di loopback 5432. Buat lima DB kosong dengan prefix `t17` (atau set `T17_DB_PREFIX` ke prefix baru seperti `t17ulang`): `_a` dan `_c` diberi seluruh migrasi central, `_b` tetap kosong, `_one` dan `_two` diberi seluruh migrasi MDM, `server/dev/app-role.sql`, serta seed dev. Hanya di dua DB fixture itu, tandai owner seed sebagai `instance_admin` dan kosongkan `totp_secret` untuk login harness. Operator Server Lisensi tetap diuji dengan 2FA. Bangun `./cmd/central` dan `./cmd/cendoryx` dari `server/` dengan `go build -buildvcs=false` ke folder biner uji. MDM wajib diberi versi (`-ldflags "-X github.com/cendoryx/cendoryx/server/internal/buildinfo.Version=0.3.0"`): tanpa itu file permintaannya berversi `dev` dan ditandatangani sebagai v2. Pastikan port 17831–17835 bebas. Set `T17_PG` ke direktori `bin` PostgreSQL 16, `T17_CENTRAL` dan `T17_MDM` ke masing-masing biner uji, lalu dari root repo jalankan `node server/dev/dr-license-server.cjs`. Gunakan DB baru setiap pengulangan, jangan arahkan harness ke data operasional.
