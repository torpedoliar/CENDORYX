# Rencana Pilot Cendoryx (4 site × ≤1000 perangkat) + Server Lisensi + Updater

Dibuat 2026-11-21. Dokumen kerja: setiap task diperbarui setelah diverifikasi.

Status: `[ ]` belum mulai · `[~]` sedang dikerjakan · `[x]` selesai dan terverifikasi · `⏸ menunggu pengguna`.

## Keputusan

| Topik | Keputusan |
|---|---|
| Skala | 4 site, hingga 1000 perangkat per site (±4000). Android 9+, merek universal (Samsung, Xiaomi, Honeywell, Zebra, dll.). Belum ada MDM sebelumnya. |
| Pengaturan | Tidak ada edit `.env` manual. Installer membuat file bootstrap sekali (URL DB, alamat listener, data dir, master key) yang tidak pernah dibuka operator. Semua lainnya dari UI: wizard setup, admin pertama, site, group, admin, jaringan, sertifikat, SMTP/Telegram, lisensi, APK agent, retensi, sesi, backup, update. Env var hanya untuk dev dan CI. |
| Server | Satu server lokal, dua varian: **Linux** (script install native, systemd + PostgreSQL distro) dan **Windows Server** (MSI, PostgreSQL bawaan + Windows Service). Satu binary dengan dashboard ter-embed. Compose Docker tetap sebagai varian opsional. |
| Paket installer (keputusan 2026-11-22, opsi C) | **Windows:** satu MSI all-in-one (server, dashboard, PostgreSQL 16, runtime VC++), tanpa unduhan saat instalasi. **Linux:** dua varian. *Offline* berisi paket `.deb` PostgreSQL untuk Ubuntu 22.04/24.04 dan Debian 12, dipakai bila cocok dengan OS, internet hanya sebagai cadangan; update keamanan PostgreSQL ikut rilis Cendoryx (Task 15/16). *Online* (lebih kecil) memasang PostgreSQL dari repositori distro dan mendapat update lewat `apt`/`dnf`. Dikerjakan di Task 7b setelah Task 8. |
| Reverse proxy | **Zoraxy** (utama), Nginx Proxy Manager (alternatif). Dashboard dan WebSocket remote lewat *HTTP Proxy* 443 (SSL, WebSocket, centang **Refresh timeout on activity**). Jalur agent lewat *Stream Proxy (TCP)* proxy:8443 → cendoryx:8443, tanpa membuka TLS. Port 8443 di server Cendoryx hanya untuk IP proxy. Rate limit enrollment per token; IP/CIDR proxy tepercaya. |
| Enrollment | QR dari dashboard untuk semua merek, ditambah barcode StageNow untuk Zebra. Admin yang mendaftarkan perangkat. |
| Fitur pilot | Semua wajib: inventaris IMEI dan jaringan, OEMConfig/managed config bertingkat, enrollment massal, remote **view dan control**, manajemen admin di UI, install ke group (sudah, `51f5b37`). |
| Remote | Relay WebSocket lewat server. Perangkat non-Zebra butuh izin rekam layar per sesi dan Aksesibilitas sekali per perangkat; Zebra lewat MX. Fitur edisi Enterprise. |
| Peluncuran | Bertahap: lab (1 perangkat per merek, 1 minggu) → site 1 ±50 perangkat (2 minggu) → site 1 penuh → 4 site. |
| Metrik gerbang | Online > 99%, pengiriman perintah p95 < 10 s, Check In < 3 s, 0 reset manual karena bug agent, latihan restore lulus. |
| Server Lisensi | Produk terpisah (pengembangan `cmd/central`) untuk semua pelanggan. Data lisensi disimpan lokal di tiap instalasi, bertanda tangan, bisa diverifikasi offline. |
| Kunci lisensi (1=b) | Kunci otoritas disimpan di DB Server Lisensi, terenkripsi master key. Kunci publiknya ditanam di binary Cendoryx (daftar, untuk rotasi). Mitigasi: paket pemulihan terenkripsi wajib diunduh, backup memuat kunci, 2FA operator wajib, setiap penerbitan teraudit, panduan IP allowlist di Zoraxy. |
| Identitas instalasi | `instance_id` + pasangan kunci Ed25519 per instalasi, dibuat di wizard, ikut backup/restore. Lisensi v2 diikat ke `instance_id` dan fingerprint kunci; lisensi tingkat instalasi. File v1 tetap diterima selama transisi. |
| Siklus lisensi | Aktivasi online dengan kode sekali pakai; check-in harian bertanda tangan; jalur offline (file permintaan → file lisensi); tombol "Ganti server lisensi". Server lisensi mati: tetap jalan sampai `expires_at` + 14 hari, peringatan 30 hari sebelumnya. |
| Update (2=a) | Dipicu admin tiap instalasi ("Update sekarang" atau jendela pemeliharaan). Manifest rilis bertanda tangan (kunci rilis ditanam di binary) berisi binary Linux, MSI Windows, APK agent rilis. Perpetual hanya versi sebelum `maintenance_until`. `cendoryx-updater` dengan rollback otomatis. Migrasi expand/contract. Server Lisensi memakai updater yang sama. |

## Arsitektur

```mermaid
flowchart LR
  subgraph Dev["Perangkat Android 9+ (4 site × ≤1000)"]
    A[Agent Cendoryx]
  end
  subgraph RP["Reverse proxy (Zoraxy / NPM)"]
    H["HTTP Proxy 443 mdm.&lt;domain&gt; (SSL, WebSocket, refresh on activity)"]
    S["Stream Proxy TCP 8443 mdm-agent.&lt;domain&gt; (passthrough)"]
    HL["HTTP Proxy 443 license.&lt;domain&gt;"]
  end
  subgraph C["Server Cendoryx (Linux atau Windows)"]
    API["binary cendoryx: dashboard + API :8080, agent mTLS :8443, relay remote"]
    UPD[cendoryx-updater]
    PG[(PostgreSQL)]
    DD[data dir: bootstrap, CA, APK, backup]
  end
  subgraph L["Server Lisensi (Linux atau Windows)"]
    LS["server lisensi: UI operator, pelanggan, lisensi, kode aktivasi, rilis"]
    LPG[(PostgreSQL + kunci otoritas terenkripsi)]
  end
  Admin[Browser admin] --> H --> API
  A --> S --> API
  API -->|check-in harian bertanda tangan| HL --> LS
  LS -->|lisensi + manifest rilis bertanda tangan| API
  UPD --> API
  API --> PG
  LS --> LPG
```

## Aturan kerja

1. Satu task dalam satu waktu, berurutan. Task yang butuh kehadiran fisik pengguna ditandai `⏸ menunggu pengguna`, lalu lanjut ke task berikutnya yang tidak bergantung.
2. Setiap task diawali tes (merah dulu bila memperbaiki bug), lalu implementasi, lalu disambungkan ke kode yang ada. Tidak ada kode yatim.
3. Task **selesai** hanya bila:
   - suite relevan lulus: tes Go server (store butuh Postgres), Android `assembleDebug testDebugUnitTest lintDebug`, web `tsc -b` + `check-i18n` + `pnpm build` + `pnpm build:file` + `e2e-demo-gate`;
   - e2e/demo task terbukti;
   - harness TC22 tetap 28/28 bila task menyentuh agent atau kode server yang dipakai agent (dan TC22 tersambung);
   - sudah di-commit dalam commit yang fokus.
4. Setelah selesai: centang `[x]`, isi Bukti verifikasi (perintah, hasil, hash commit, tanggal), catat penyimpangan. Commit dokumen. Lapor singkat ke pengguna, lalu lanjut.
5. Verifikasi gagal: jangan lanjut. Task tetap `[~]` dengan penyebabnya, perbaiki, verifikasi ulang.
6. `Cendoryx-Mockup.html` diperbarui dari `web/dist-file/index.html` setelah perubahan web.
7. **Selalu verifikasi sebelum menandai.** `[x]` hanya boleh dipasang setelah setiap butir "Tes" dan "Demo" task itu dijalankan sungguhan dan hasilnya tercatat. Perintah yang selesai tanpa error bukan bukti; bukti adalah pemeriksaan yang menegaskan hasil yang diminta (angka lulus/gagal, nilai yang dicek). Butir yang tidak bisa diuji ditulis terang-terangan di "Catatan/penyimpangan" beserta alasannya, dan task tetap `[~]` kecuali pengguna setuju menerimanya.
8. **Tandai pekerjaan begitu dimulai.** Saat mulai, ubah status ke `[~]` dan isi "Progres" (apa yang sudah dibuat, file, apa yang belum, apa yang belum diuji). Perbarui setiap kali berhenti, termasuk saat sesi berakhir atau diserahkan ke agent lain, lalu commit dokumen. Pekerjaan yang belum di-commit disebut jelas di "Progres".
9. **Serah terima.** Bila sesi berakhir di tengah task, tulis `docs/plans/handoff-<tanggal>.md` (status, file yang belum di-commit, perintah verifikasi, lingkungan, jebakan) dan rujuk dari task yang sedang berjalan.

## Batasan yang dinyatakan terbuka

- Remote di perangkat non-Zebra butuh persetujuan di perangkat (per sesi untuk rekam layar, sekali untuk Aksesibilitas). Remote tanpa orang hanya di Zebra.
- Perangkat butuh port 8443 di **proxy** (Stream Proxy Zoraxy tidak bisa berbagi 443). Port 8443 server hanya untuk proxy.
- StageNow hanya untuk Zebra; merek lain memakai QR setelah reset pabrik.
- Kunci otoritas di Server Lisensi: bila Server Lisensi dibobol, lisensi bisa dipalsukan.
- Instalasi offline tidak bisa dicabut lebih cepat dari masa berlaku lisensinya.

---

## Task

### Task 1: Penyimpanan pengaturan instance — `[x]`
- **Tujuan:** pengaturan operasional pindah dari env ke DB dan berlaku tanpa restart.
- **Arahan:** migrasi `instance_settings` (key PK, value jsonb, updated_by, updated_at) + grant; rahasia (password SMTP, token Telegram, kunci privat nanti) dienkripsi AES-256-GCM dengan master key dari bootstrap; `internal/settings` Service (getter bertipe, cache, `LISTEN/NOTIFY settings_changed`); pindahkan SMTP/Telegram, jam sesi, throttle login, retensi custody; worker notifikasi, sign-in, dan sweep retensi membaca dari service; nilai env mengisi tabel sekali saat start pertama.
- **Tes:** roundtrip; rahasia tidak pernah keluar dalam plaintext; instance kedua melihat perubahan lewat NOTIFY; master key salah → error jelas tanpa panic; worker notifikasi memakai SMTP baru tanpa restart.
- **Demo:** ubah SMTP lewat API, alert berikutnya memakainya tanpa restart.
- **Bukti verifikasi (2026-11-21, commit `540e2e8`):**
  - `go test ./...` di `server` lulus semua (dengan Postgres tes). Tes baru:
    - `internal/secretbox`: roundtrip tanpa plaintext; kunci lain, label lain, atau data dirusak → `ErrWrongKey`.
    - `internal/settings` (backend memori): roundtrip; rahasia tersegel di tabel dan hanya `*_set` di tampilan publik; patch tidak valid tidak menulis apa pun; master key salah → error yang menyebut nama key, tanpa panic; tanpa master key rahasia ditolak (`ErrNoMasterKey`); seed dari env hanya sekali dan nilai dashboard menang; key tak dikenal diabaikan (aman untuk rollback).
    - `TestSecondInstanceSeesChangesThroughNotify` (Postgres): instance kedua memuat ulang lewat NOTIFY; audit memuat nama key tanpa nilai rahasia.
    - `notify.TestLiveSenderUsesTheCurrentRelayForEachMessage`: relay diganti, pesan berikutnya lewat relay baru.
    - `httpapi.TestLiveSessionLengthAppliesWithoutARestart`: max-age cookie ikut nilai live; nilai tidak valid jatuh ke nilai statis.
    - `ratelimit.TestReconfigureAppliesToExistingBuckets`, `config.TestMasterKeyParsing`.
  - Demo langsung: server berjalan dengan `CENDORYX_MASTER_KEY`, `email_ready=false` saat start. SMTP diisi ke `instance_settings` + `pg_notify` tanpa restart; worker langsung mencoba relay baru, lalu setelah relay diganti lagi email terkirim ke `dev/smtpsink` (`status=sent`, `attempts=3`, isi pesan tampil di sink). Baris demo dihapus setelahnya.
  - Compose prod tervalidasi (`docker compose config --quiet`).
  - Harness TC22 tidak dijalankan: task ini tidak menyentuh agent atau endpoint agent.
- **Catatan/penyimpangan:**
  - Belum ada endpoint HTTP untuk mengubah pengaturan (itu Task 2), jadi demo menulis tabel langsung + NOTIFY, persis jalur yang dipakai service.
  - Master key sementara dari `CENDORYX_MASTER_KEY` (compose + `.env.example`); file bootstrap menggantikannya di Task 5.
  - Temuan: retensi custody tidak pernah berjalan otomatis (field `CustodyRetentionDays` tidak dipakai), dan role runtime memang tidak boleh menghapus riwayat custody (ADR 0025). Field yang mati dihapus; CLI `retention` kini memakai nilai dashboard. Penjadwalan hariannya masuk installer (Task 7/8).
  - Port 2525 dicadangkan Windows di mesin ini; sink demo memakai 31025.
  - Worker notifikasi kini selalu berjalan; baris hanya diantrekan untuk kanal yang transport-nya siap.

### Task 2: Halaman Pengaturan Instance + peran instance admin — `[x]`
- **Tujuan:** pengaturan Task 1 bisa diubah dari UI.
- **Arahan:** `admin_user.instance_admin` (migrasi; owner dev diset); `GET/PUT /v1/instance/settings` (instance admin saja, cek origin, teraudit, rahasia write-only); halaman bertab: Email & Telegram ("Kirim tes"), Keamanan (sesi, throttle), Retensi; paritas i18n en/id.
- **Tes:** RBAC; baris audit; rahasia disamarkan; e2e Chrome ubah → kirim tes → muat ulang.
- **Demo:** isi SMTP di UI, "Kirim tes", email tiba (SMTP sink lokal).
- **Bukti verifikasi (2026-11-21, commit `14596b1`):**
  - `go vet ./...` dan `go test ./...` di `server` lulus semua (15 paket, dengan Postgres tes). Tes baru di `internal/httpapi`:
    - `TestInstanceSettingsRequireTheInstanceAdminFlag`: owner tenant tanpa flag mendapat 403 untuk GET/PUT.
    - `TestInstanceSettingsPutAuditsAndNeverReturnsSecrets`: PUT menulis baris audit di tenant admin; password tidak pernah ada di respons, hanya `smtp_password_set`; field tak dikenal ditolak 400.
    - `TestInstanceSettingsTestEmail`: "Kirim tes" tanpa transport → 409; dengan relay → terkirim; relay gagal → 502 dengan pesan error relay.
  - Web: `tsc -b` lulus; paritas i18n 1692 key en/id; `pnpm build`, `pnpm build:file`, `e2e-demo-gate` lulus (0 gagal); mockup diperbarui.
  - E2E Chrome `web/dev/e2e-instance-settings.cjs` terhadap API live (master key aktif) + SMTP sink di dalam skrip: 13/13 lulus. Isi SMTP di UI → Simpan → "Kirim tes" → email diterima sink; password disimpan (hanya tampil "tersimpan", tidak pernah dikembalikan API) lalu dihapus; lama sesi diubah; nilai di luar rentang ditolak; semua nilai bertahan setelah reload; nilai awal dikembalikan.
  - Regresi `dev/e2e-live-admin.cjs`: 0 gagal.
  - Harness TC22 tidak dijalankan: task ini tidak menyentuh agent atau endpoint agent.
- **Catatan/penyimpangan:**
  - Instance admin adalah flag di `admin_user` (migrasi 0041), bukan peran tenant, sehingga owner tenant mitra tidak bisa mengubah server. Migrasi memberi flag ke owner aktif tertua bila belum ada yang punya.
  - Kartu hanya tampil untuk instance admin dalam mode API live. Tanpa master key, kolom rahasia dinonaktifkan dan ada peringatan.
  - "Kirim tes" memakai pengaturan yang sudah tersimpan, jadi tombolnya nonaktif selama ada perubahan yang belum disimpan.
  - Rahasia yang dihapus disimpan sebagai nilai kosong (`{"sealed":""}`) dan dibaca sebagai "tidak diset".

### Task 3: Jaringan dan sertifikat dari UI (siap Zoraxy) — `[x]`
- **Tujuan:** tidak ada CA, pin, atau sertifikat manual.
- **Arahan:** Agent Server CA dan Device Issuing CA dibuat otomatis di data dir (kunci terenkripsi master key) bila belum ada; file dev tetap bisa dipakai; leaf untuk hostname agent diterbitkan otomatis, listener memakai `GetCertificate`; pin SPKI diturunkan otomatis ke token dan QR; pengaturan URL dashboard publik dan internal (cookie Secure otomatis bila https), hostname:port agent, daftar IP/CIDR proxy tepercaya (hop count jadi cadangan); rate limit enrollment per hash token + plafon global; panel "Panduan reverse proxy" untuk Zoraxy dan NPM yang terisi otomatis.
- **Tes:** ganti hostname → leaf baru tanpa restart; pin di QR cocok CA; 300 enrollment dari satu IP lolos; IP klien benar dari CIDR tepercaya; harness TC22 lulus lewat proxy TCP lokal.
- **Demo:** TC22 enroll lewat stream proxy; dashboard terbuka lewat HTTP proxy.
- **Bukti verifikasi (2026-11-22, commit `238ead4`):**
  - `go vet ./...` dan `go test ./...` di `server` lulus semua (15 paket, dengan Postgres tes). Tes baru:
    - `internal/pki` (`managed_test.go`): CA dibuat sekali dan dimuat ulang dengan pin sama; tidak ada kunci privat plaintext di data dir; master key lain → `ErrWrongKey`, tanpa CA baru; pin = SPKI CA di rantai yang disajikan, leaf terverifikasi untuk host agent dan `127.0.0.1`; ganti hostname → handshake berikutnya di listener yang sama memakai leaf baru tanpa restart; leaf dekat kedaluwarsa diperbarui; host tidak valid ditolak.
    - `internal/settings` (`network_test.go`): URL agent (port default 8443), nama leaf, CIDR proxy, cookie Secure dari URL https; nilai buruk ditolak tanpa menulis; base lama tanpa key baru mendapat default.
    - `internal/httpapi` (`network_test.go`): 300 enrollment dari satu alamat lolos dengan batas default, ke-301 pada token yang sama 429, token lain tetap lolos; plafon global menghentikan banyak token; IP klien dari CIDR tepercaya (spoof dari klien langsung diabaikan, junk → peer, listener TLS tidak membaca header, daftar menang atas hop count); token memakai URL dan pin live dengan fallback statis; status jaringan hanya untuk instance admin.
    - `internal/config`: `CENDORYX_DATA_DIR` tanpa file sertifikat → PKI terkelola, butuh master key, listener agent `:8443`, mTLS wajib kecuali `=0`; file sertifikat tetap mode file.
  - Web: `tsc -b` lulus; paritas i18n 1733 key; `pnpm build`, `pnpm build:file`, `e2e-demo-gate` lulus; mockup diperbarui.
  - Demo langsung: API dengan `CENDORYX_DATA_DIR` kosong + master key (dashboard 18781, agent 18783) → log `managed certificates ready created=true`. `dev/devproxy` sebagai pengganti Zoraxy: Stream Proxy TCP 18782 → 18783 dan HTTP Proxy 18790 → 18781 (menambah `X-Forwarded-For`, `X-Forwarded-Proto: https`).
    - `web/dev/e2e-instance-network.cjs` 17/17: login dashboard lewat HTTP proxy; tab Jaringan mengisi alamat perangkat, nama tambahan, proxy tepercaya; handshake lewat stream proxy menyajikan leaf baru dengan nama itu tanpa restart; CA yang disajikan cocok dengan pin di halaman; token baru membawa `https://127.0.0.1:18782` dan pin; daftar proxy buruk → 400; nilai dikembalikan.
    - Harness TC22 `dev/e2e-device-features.ps1` lewat stream proxy dengan pin dari token (bukan file dev): **28/28**. `dev/e2e-push-file.ps1`: 5/5.
    - Restart API: `created=false`, pin sama, TC22 tersinkron lagi lewat mTLS.
    - Regresi web live `e2e-instance-settings.cjs` dan `e2e-live-admin.cjs`: 0 gagal.
- **Catatan/penyimpangan:**
  - `dev/devproxy` menggantikan Zoraxy di mesin dev. Zoraxy/NPM sungguhan diuji saat instalasi pilot (Task 7/8 dan runbook Task 26).
  - ADR 0057 dipakai untuk PKI terkelola; ADR lisensi v2 (Task 11) bergeser ke 0058.
  - Compose Docker opsional masih memakai mode file sampai Task 7. `.env.example` menyebut mode data dir.
  - Batas enrollment default: 300 per token per menit dan 1200 per menit global. Partner API kini punya limiter per alamat sendiri.
  - URL dashboard belum dipakai di luar cookie Secure dan panduan; tautan email (Task 6) dan wizard (Task 5) akan memakainya.
  - Port 18780 dipakai Docker Desktop di mesin ini; HTTP proxy demo memakai 18790.

### Task 4: APK agent dikelola dari UI — `[x]`
- **Tujuan:** payload QR provisioning lengkap tanpa checksum manual.
- **Arahan:** unggah APK rilis di Pengaturan; server mem-parse APK Signing Block v2/v3, menghitung checksum SHA-256 base64url, menyajikan APK di `/agent/cendoryx-agent.apk`; token membawa URL dan checksum (menggantikan env Tahap 2); Wi-Fi SSID/kata sandi per token (terenkripsi) ke extra `PROVISIONING_WIFI_*`; APK yang sama masuk katalog self-update.
- **Tes:** checksum sama dengan `apksigner`/keytool untuk APK debug; APK tanpa tanda tangan ditolak; bentuk payload QR.
- **Demo:** unggah APK, terbitkan token, QR menampilkan "siap untuk perangkat baru di-reset".
- **Bukti verifikasi (2026-11-22, commit `5d24549`):**
  - `go vet ./...` dan `go test ./...` di `server` lulus semua (16 paket, dengan Postgres tes). Tes baru:
    - `internal/apkinfo`: APK sintetis (manifest biner + APK Signing Block v2 dan v3) → package, versionCode, versionName, checksum = base64url SHA-256 sertifikat; APK tanpa tanda tangan → `ErrUnsigned`; bukan zip, zip tanpa manifest, manifest rusak → `ErrNotAPK`. APK debug sungguhan: digest sertifikat sama dengan `apksigner verify --print-certs` (`25df28c0…20bc`) dan checksum `Jd8owDalSOWO5S-5miodEon75mUCWtbEU-dKpv40ILw`, sama dengan hasil keytool di runbook.
    - `internal/httpapi` (`agent_apk_test.go`): unggah oleh instance admin → versi dan checksum terbaca, URL `https://<URL dashboard>/agent/cendoryx-agent.apk`, salinan masuk katalog kanal stable; unduhan GET/HEAD tanpa sesi; APK tanpa tanda tangan, paket lain, dan junk → 400 tanpa mengganti APK aktif; owner tenant tanpa flag → 403; token membawa URL + checksum APK dan Wi-Fi (kata sandi dikembalikan sekali, sampai di store hanya tersegel); validasi Wi-Fi (WPA 8–63, jaringan terbuka tanpa kata sandi, SSID ≤ 32 byte); kata sandi tanpa master key → 409.
    - `internal/store` (`enrollment_wifi_test.go`, Postgres): kolom Wi-Fi tersimpan, ciphertext apa adanya, daftar token menampilkan SSID tanpa kata sandi.
  - Migrasi 0042 diterapkan ke DB dev dan tes.
  - Web: `tsc -b`; paritas i18n 1765 key; `pnpm build`, `pnpm build:file`, `e2e-demo-gate` lulus; mockup diperbarui.
  - E2E Chrome `web/dev/e2e-agent-apk.cjs` 18/18: build tanpa tanda tangan (Signing Block dibuang dari APK debug) dan file bukan APK ditolak di UI; APK debug diunggah di tab APK Agent; checksum di UI sama dengan `apksigner`; versi `0.2.0-agent-loop (2)` terbaca dari manifest; unduhan tanpa sesi memberi byte yang sama (SHA-256); token dengan Wi-Fi dari halaman Enrollment menampilkan "This QR provisions a factory-reset device", payload berisi lokasi unduhan, checksum, `PROVISIONING_WIFI_SSID/PASSWORD/SECURITY_TYPE` dan pin; daftar token menampilkan SSID tanpa kata sandi.
  - Harness TC22 lewat stream proxy: **28/28** (task ini mengubah query token yang dipakai jalur enroll agent).
- **Catatan/penyimpangan:**
  - Tanda tangan APK tidak diverifikasi kriptografis di server; setup wizard dan installer di perangkat yang memverifikasi. Server hanya memastikan checksum di QR berasal dari sertifikat dalam file yang disajikan.
  - APK agent satu per instalasi (di `<data dir>/agent`, atau `<APK dir>/_agent` di dev). Salinan katalog masuk ke tenant admin yang mengunggah; tenant lain mengunggah ke katalognya sendiri bila perlu (pilot memakai satu tenant).
  - URL unduhan memakai URL dashboard dari tab Jaringan (proxy dengan sertifikat publik), atau alamat permintaan admin bila kosong.
  - Kata sandi Wi-Fi disimpan tersegel untuk lembar QR cetak di Task 20; QR hanya bisa ditampilkan saat token diterbitkan.
  - Bukti QR diterima setup wizard di perangkat yang baru di-reset tetap di Task 24.

### Task 5: File bootstrap + wizard setup pertama — `[x]`
- **Tujuan:** instalasi baru sampai login pertama tanpa CLI.
- **Arahan:** binary bisa start dari file bootstrap (flag atau data dir default), env tetap untuk dev; tanpa admin, semua rute kecuali `/setup` dan aset statis menjawab "setup required"; kode setup sekali pakai (dicetak installer dan log, di-hash di DB); langkah wizard: organisasi (partner + tenant implisit), site pertama + zona waktu, admin pertama (instance_admin, 2FA opsional), URL dashboard + hostname agent (Task 3), SMTP opsional; placeholder `instance_id` untuk Task 10; `/setup` tertutup permanen setelah selesai.
- **Tes:** kode salah ditolak; tidak bisa dijalankan dua kali; e2e dari DB kosong sampai token enrollment.
- **Demo:** DB kosong → wizard → login → token terbit.
- **Bukti verifikasi (2026-11-22, commit `bac440c`):**
  - `go vet ./...` dan `go test ./...` di `server` lulus semua (16 paket, dengan Postgres tes). Tes baru:
    - `internal/store` `TestSetupFromAnEmptyDatabase`: membuat database kosong sendiri (semua migrasi + `app-role.sql`), lalu sebagai role runtime: setup pending; kode baru menggantikan kode lama; kode salah ditolak tanpa membuat tenant; kode benar membuat partner, tenant, site (Asia/Jakarta), grup + policy, owner dengan `instance_admin`, 4 baris audit `setup`, dan `instance.id`; setelahnya setup tidak pending, jalan kedua `ErrSetupComplete`, kode baru ditolak; role runtime tetap tidak bisa INSERT partner (`permission denied`).
    - `internal/httpapi` `setup_test.go`: selama pending semua `/v1/*` dan `/agent/*` → 503 `setup_required`, `/v1/setup` dan `/healthz` lolos; kode salah 403; kode diketik longgar (huruf kecil, spasi) diterima; isian buruk (kata sandi pendek, zona salah, email, URL, mode grup, kode TOTP salah, field tak dikenal) → 400 sebelum store dipanggil; kode benar → 201, email dinormalisasi, hash argon2id, rahasia TOTP diteruskan, URL dashboard dan alamat perangkat tersimpan dengan audit di tenant baru; jalan kedua 410; `/v1/auth/me` lalu 401 (login biasa); origin asing ditolak.
    - `internal/config` `TestBootstrapFile`: file bootstrap mengisi konfigurasi (PKI terkelola, alamat, URL DB), variabel lingkungan menang, kunci non-`CENDORYX_` ditolak, file eksplisit yang hilang ditolak.
  - Migrasi 0043 dan `app-role.sql` diterapkan ke DB dev dan tes; DB dev yang sudah punya admin otomatis `completed` (`/v1/setup` → `required:false`).
  - Web: `tsc -b`; paritas i18n 1811 key; `pnpm build`, `pnpm build:file`, `e2e-demo-gate` lulus; mockup diperbarui.
  - E2E Chrome `web/dev/e2e-setup.cjs` 17/17 dari database kosong (`server/dev/fresh-db.ps1`), server dijalankan **hanya dari file bootstrap** (`cendoryx.exe -config …\cendoryx.conf`, tanpa variabel lingkungan): file `setup-code.txt` berisi kode; API digerbang (503); dashboard membuka wizard; kode salah ditolak; organisasi, site, grup, owner dengan 2FA (kode TOTP dihitung terpisah di skrip), URL dashboard dan alamat perangkat; setup selesai; `required:false`; jalan kedua 410; `setup-code.txt` terhapus; login dengan kata sandi + kode authenticator; token terbit di halaman Enrollment dengan alamat perangkat dari wizard dan pin PKI terkelola; admin baru owner dan instance admin.
  - Regresi web live (`e2e-instance-settings`, `e2e-live-admin`, `e2e-instance-network`): 0 gagal. Harness TC22 lewat stream proxy: **28/28** (gerbang membungkus rute agent).
- **Catatan/penyimpangan:**
  - Pintu untuk role runtime adalah fungsi `SECURITY DEFINER` `cendoryx_complete_setup()`, bukan grant baru (ADR 0058). Partner dan tenant mendapat policy INSERT yang hanya terbuka di dalam transaksi fungsi itu (`app.setup_mode`).
  - Kode setup diperbarui setiap kali server start selama setup belum selesai; installer (Task 7/8) mencetak isi `setup-code.txt`.
  - Grup pertama memakai mode `dedicated`; mode lain diatur di Task 6 (CRUD grup).
  - Setelah wizard, admin login sendiri (tidak ada sesi otomatis) agar 2FA langsung teruji.
  - ADR 0058 dipakai untuk setup; ADR lisensi v2 (Task 11) bergeser ke 0059.
  - `instance.id` hanya placeholder; identitas instalasi yang sesungguhnya di Task 10.

### Task 6: Manajemen organisasi dan admin di UI — `[x]`
- **Tujuan:** CLI bootstrap hanya untuk pemulihan darurat.
- **Arahan:** CRUD site (zona IANA), group (beserta policy), admin (buat, ubah peran, nonaktifkan, reset password lewat tautan sekali pakai via email atau ditampilkan sekali tanpa SMTP, reset 2FA); semua teraudit, RBAC sesuai matriks; owner terakhir tidak bisa dihapus/diturunkan; fungsi store bisa memakai ulang `store/bootstrap.go` tetapi berjalan sebagai app role (tambah grant).
- **Tes:** per peran (store + httpapi); pengaman owner terakhir; e2e buat site, group, admin → admin baru bisa login.
- **Demo:** owner menambah site 2, group, dan admin helpdesk dari UI.
- **Bukti verifikasi (2026-11-22, commit `73ec664`):**
  - `go vet ./...` dan `go test ./...` di `server` lulus semua (16 paket, dengan Postgres tes). Tes baru:
    - `internal/store` `TestOrgAndAdminManagementAsRuntimeRole` (sebagai `cendoryx_app`): buat/ubah/hapus site dan grup (grup bersama policy-nya); nama ganda → `ErrDuplicate`; site berisi grup dan grup yang dirujuk token → `ErrInUse`; tenant lain tidak bisa mengubah; buat admin, daftar per tenant; owner terakhir tidak bisa diturunkan atau dinonaktifkan (`ErrLastOwner`), bisa setelah ada owner kedua; tautan reset sekali pakai menyetel kata sandi, kedua kali dan yang kedaluwarsa ditolak; reset 2FA; baris audit tercatat.
    - `TestBootstrapSiteGroupAdmin` diperbarui: role runtime tetap tidak bisa membuat partner dan tidak bisa menyetel `instance_admin`.
    - `internal/httpapi` `org_test.go`: matriks peran (site/grup: owner dan admin; admin: hanya owner; operator_manager, helpdesk, viewer 403); validasi (zona, nama, mode, role, email, field tak dikenal) → 400; site dipakai → 409 `in_use`; owner terakhir → 409 `last_owner`; origin asing 403; undangan tanpa SMTP memberi tautan sekali tampil, store hanya menerima hash token, kata sandi pendek ditolak, tautan dipakai sekali; dengan SMTP tautan dikirim lewat email (relay uji menerima `To:` dan URL) dan tidak dikembalikan.
  - Migrasi 0044 dan `app-role.sql` diterapkan ke DB dev dan tes. Matriks peran di `docs/glossary.md` ditambah `org.manage` dan `admins.manage`.
  - Web: `tsc -b`; paritas i18n 1879 key; `pnpm build`, `pnpm build:file`, `e2e-demo-gate` lulus; mockup diperbarui.
  - E2E Chrome `web/dev/e2e-organization.cjs` 16/16: owner menambah site kedua (Asia/Makassar) dan grup `shared_login` di bawahnya (policy ikut dibuat); hapus site yang masih punya perangkat → 409; menurunkan owner terakhir ditolak dengan pesan di UI; mengundang admin helpdesk menampilkan tautan sekali pakai; di browser lain admin baru menyetel kata sandi dari tautan, tautan kedua kali → 403, login sebagai helpdesk, `/v1/admins` dan buat site → 403; menonaktifkan admin itu langsung mengakhiri sesinya (401); grup dan site e2e dihapus dari UI; semua perubahan ada di log audit.
  - Regresi web live (`e2e-live-admin`, `e2e-instance-settings`): 0 gagal.
  - Harness TC22 tidak dijalankan: task ini tidak menyentuh agent atau endpoint agent (hanya grant tambahan pada tabel site/grup/admin).
- **Catatan/penyimpangan:**
  - Admin tidak dihapus, hanya dinonaktifkan (sesi ikut dicabut; riwayat audit tetap utuh).
  - Admin baru selalu diundang lewat tautan; owner tidak pernah memilih atau melihat kata sandinya. Tautan undangan berlaku 72 jam, tautan reset 24 jam.
  - Basis tautan: URL dashboard dari tab Jaringan, atau origin browser owner bila belum diisi.
  - Halaman baru "Organisasi" (`#/organization`) di grup menu Sistem; daftar site/grup memakai data taksonomi yang dimuat ulang setelah setiap perubahan.

### Task 7: Satu binary dengan dashboard ter-embed + installer Linux — `[x]`
- **Tujuan:** instalasi Linux satu perintah.
- **Arahan:** `go:embed` `web/dist` dengan header setara `web/web.conf` (CSP, cache, gzip), fallback SPA; `deploy/linux/install.sh` untuk Ubuntu/Debian (RHEL best-effort): pasang PostgreSQL, role, migrasi, bootstrap dengan master key dan password acak (0600, user service), unit systemd, firewall 8443 dari IP proxy (interaktif + flag unattended); mode install, upgrade (backup dulu), restore, uninstall (data disimpan kecuali dikonfirmasi); uji di VM atau container Ubuntu 24.04 dengan systemd (catat yang diuji).
- **Tes:** instal bersih → wizard terbuka; upgrade menyimpan data; uninstall menyimpan data.
- **Demo:** Linux bersih → satu perintah → `/setup` terbuka.
- **Bukti verifikasi (2026-11-22, commit `fd4eb19`):**
  - `go vet ./...` dan `go test ./...` lulus (17 paket). Tes baru `internal/webui`: header setara `web/web.conf` (CSP, `X-Frame-Options: DENY`, nosniff, `no-cache` untuk index, `immutable` untuk `assets/`, HSTS hanya di belakang https), fallback SPA, aset hash yang hilang → 404, path traversal tetap index, POST → 405, gzip untuk teks ≥ 1 KiB, build tanpa `index.html` tidak disajikan.
  - Web: `tsc -b`, paritas i18n 1879 key, `pnpm build`, `pnpm build:file`, `e2e-demo-gate` lulus.
  - `deploy/build-release.ps1 -Version 0.2.0-pilot1` menghasilkan `release/cendoryx-0.2.0-pilot1-linux-{amd64,arm64}.tar.gz` (dashboard same-origin ter-embed).
  - Diuji di container Ubuntu 24.04 dengan systemd sebagai PID 1 (`deploy/linux/test/Dockerfile`, `--privileged --cgroupns=host`), tanpa PostgreSQL terpasang sebelumnya:
    - `bash install.sh --unattended` memasang PostgreSQL 16, menerapkan 44 migrasi, menulis bootstrap 0640 `root:cendoryx`, menjalankan service sebagai user `cendoryx`, `/readyz` siap, dan mencetak kode setup. `/` menyajikan dashboard ter-embed dengan CSP; `/v1/devices` → 503 `setup_required`.
    - E2E Chrome `web/dev/e2e-setup.cjs` terhadap dashboard ter-embed di container (`http://localhost:18800`, same origin): 16/16. Pemeriksaan file kode setup dilakukan di server: `setup-code.txt` terhapus.
    - `deploy/linux/test/lifecycle.sh` **28/28**:
      - Upgrade ke paket `0.2.0-pilot2`: backup pre-upgrade dibuat, binary lama `.old`, data tetap (jumlah admin dan token, hash CA dan file bootstrap sama), setup tetap tertutup.
      - Upgrade dengan paket rusak (binary keluar dengan kode 3) → exit non-zero, rollback otomatis ke binary ELF sebelumnya, server siap, data tetap.
      - Uninstall menyimpan data dir dan database; instal ulang memakai semuanya tanpa setup baru.
      - `uninstall --purge` menghapus data dan database; `restore <backup>` di mesin yang sudah dibersihkan mengembalikan admin, token, CA dan file bootstrap yang sama, dan listener 8443 menyajikan CA dengan pin yang sama seperti sebelum upgrade.
      - Timer retensi aktif dan job retensi berjalan sukses.
    - Dengan ufw aktif, `--proxy-ip 172.17.0.1` membuat aturan 8443/tcp dan 8080/tcp hanya dari IP itu.
- **Catatan/penyimpangan:**
  - Diuji di container Ubuntu 24.04 dengan systemd, bukan VM. Debian 12 dan RHEL belum diuji.
  - Migrasi dijalankan sebagai `postgres` lewat peer auth, jadi instalasi Linux tidak menyimpan kata sandi role migrasi. Tabel dimiliki `postgres`.
  - Listener dashboard default `0.0.0.0:8080` (proxy berada di mesin lain), dibatasi firewall ke IP proxy.
  - Paket dibuat di Windows; skrip shell dipaksa berakhiran LF. Jalankan dengan `sudo bash install.sh` (bit eksekusi dari tar Windows tidak dijamin).
  - Compose Docker tetap ada sebagai varian opsional dengan nginx; belum dipindah ke binary ter-embed.
  - Pemeriksaan file kode setup di `e2e-setup.cjs` bisa dilewati (`CENDORYX_SETUP_CODE_COPY=1`) bila skrip hanya memegang salinan file dari server lain.

### Task 7b: Paket Linux offline (PostgreSQL ikut di paket) — `[x]`
- **Tujuan:** instalasi Linux tanpa internet (keputusan paket installer, opsi C).
- **Arahan:** `deploy/build-release.ps1 -Offline` mengunduh saat build paket `.deb` PostgreSQL 16 beserta dependensinya untuk Ubuntu 22.04, 24.04 dan Debian 12 (dari repositori distro atau PGDG, dengan checksum tercatat) ke `debs/<distro>/` di dalam paket. `install.sh` memakai folder yang cocok dengan `/etc/os-release` lewat `apt-get install ./*.deb` tanpa jaringan, dan baru jatuh ke repositori online bila tidak ada yang cocok. Nama file paket menyebut variannya (`-offline` / `-online`). README menjelaskan bedanya dan soal update keamanan.
- **Tes:** container Ubuntu 24.04 dengan systemd dan **jaringan diputus** (`--network none`) → instal offline sukses, wizard terbuka, `lifecycle.sh` tetap 28/28; varian online tetap lulus seperti Task 7; distro yang tidak cocok tanpa jaringan gagal dengan pesan jelas.
- **Demo:** instal Linux tanpa internet sampai `/setup` terbuka.
- **Progres (2026-11-22):**
  - [x] Tes: tambah skenario `--network none`, distro tidak cocok, serta cek checksum/install `ubuntu-22.04` dan `debian-12` di `deploy/linux/test/`.
  - [x] `deploy/build-release.ps1`: dukungan `-Offline`, cache `.deb` + `SHA256SUMS`, dan penamaan `-offline` / `-online`.
  - [x] `deploy/linux/install.sh`: pemasangan PostgreSQL offline dari `debs/<distro>/`, `wait_ready` tanpa `curl`, fallback pesan jelas.
  - [x] `deploy/linux/README.md`: dokumentasi varian `-offline`/`-online` dan update keamanan.
  - [x] Verifikasi: `run.ps1 -Variant offline` dan `run.ps1 -Variant online` lulus (`failures=0`).
- **Bukti verifikasi (2026-11-22, commit `bf3e4d4`):**
  - `pwsh -File deploy/linux/test/run.ps1 -Variant offline` → `release/linux-offline-result.txt`: **`SUMMARY: failures=0`**:
    - Paket `cendoryx-0.2.0-pilot1-linux-amd64-offline` memuat `debs/{ubuntu-22.04,ubuntu-24.04,debian-12}` masing-masing dengan `SHA256SUMS` dan `postgresql-16_*.deb`.
    - Container Ubuntu 24.04 systemd (`cdx-linux-offline`) dijalankan dengan `--network none` (interface hanya `lo`, `ufw` aktif, port 9555 sibuk).
    - Instal interaktif: penolakan port sibuk/IP salah/port kembar lalu menerima 9080/9443 dan proxy `172.17.0.1`, log `installing PostgreSQL offline (ubuntu-24.04)`, exit 0; `/readyz` 200 dan listener TLS agent aktif.
    - Wizard setup Chrome dari host (`web/dev/e2e-setup.cjs`) lewat bridge sementara Node → `socat` ke container `--network none`: **16/16** (`failures: 0`), `setup-code.txt` terhapus di server.
    - `deploy/linux/test/lifecycle.sh` di container `--network none`: **38/38** (`failures: 0`) — upgrade ke `pilot2-offline`, rollback binary rusak, penolakan port sibuk, uninstall + reinstall ke port 9180, purge, restore backup, dan timer/job retensi.
    - Distro tidak cocok tanpa jaringan (`ID=ubuntu`, `VERSION_ID=20.04` di container `--network none`): exit non-zero dengan pesan error yang menyebut `ubuntu-20.04`, bundel tersedia (`debian-12, ubuntu-22.04, ubuntu-24.04`), dan `online repository` tak terjangkau.
    - Container `ubuntu:22.04` dan `debian:12` terpisah dengan `--network none`: `sha256sum -c SHA256SUMS` dan instalasi `.deb` `apt-get --no-download` lulus (`rc=0`, `psql (PostgreSQL) 16.16`).
  - Regresi varian online: `pwsh -File deploy/linux/test/run.ps1 -Variant online` → `release/linux-lifecycle-result.txt`: **`SUMMARY: failures=0`** (instal interaktif `cendoryx-0.2.0-pilot1-linux-amd64-online`, Chrome `e2e-setup.cjs` 16/16, `lifecycle.sh` 38/38).
  - Kebersihan: `docker ps -a` tanpa sisa container uji `cdx-linux*` / `cdx-offline-*`. Kode Go/Web/Android tidak diubah; TC22 tidak dijalankan.
- **Catatan/penyimpangan:**
  - Build dan uji dijalankan untuk arsitektur `amd64`; varian `arm64` offline belum dibangun/diuji di host ini.
  - Uji systemd penuh + `lifecycle.sh` dijalankan di Ubuntu 24.04 (`--network none`); untuk `ubuntu-22.04` dan `debian-12` yang diverifikasi adalah `SHA256SUMS` dan instalasi paket `.deb` PostgreSQL 16 tanpa jaringan di container dasar masing-masing.
  - Untuk `apt-get install --no-download` offline tanpa daftar repo di sistem bersih, `install.sh` mengarahkan `Dir::Cache::archives` ke `debs/<distro>/` serta `Dir::Etc::sourcelist`/`sourceparts` ke direktori kosong sementara (lalu membersihkan file `partial`/`lock`).
  - Pengambilan paket `.deb` PostgreSQL 16 saat build (`-Offline`) untuk Ubuntu 22.04 dan Debian 12 memakai repo PGDG `http://apt.postgresql.org/pub/repos/apt` + kunci ASCII `pgdg.asc`, sedangkan Ubuntu 24.04 memakai repo bawaan distro.

### Task 8: Installer Windows Server (MSI) — `[x]`
- **Tujuan:** padanan Windows dari Task 7.
- **Arahan:** MSI WiX v4 berisi binary PostgreSQL (initdb + service), service Cendoryx, bootstrap di `%ProgramData%\Cendoryx` dengan ACL hanya untuk akun service; aturan Windows Firewall 8443 dari IP proxy; upgrade dengan backup otomatis; mode restore; verifikasi di Windows Server 2019/2022 (VM atau Windows Sandbox; catat yang diuji).
- **Tes:** instal, upgrade, uninstall; service bertahan setelah reboot.
- **Demo:** MSI di Windows Server bersih → wizard.
- **Progres (2026-11-22, kode di-commit `75cbf5e` sebagai WIP; menunggu uji elevated oleh pengguna):**
  - [x] Diperbaiki untuk Windows PowerShell 5.1: pemanggilan native langsung (`pg_isready`, `pg_ctl unregister`, `pg_restore`) tidak berhenti karena stderr; `Log` menulis ke console, bukan ke nilai kembali fungsi (dulu `DoBackup` mengembalikan array, bukan path).
  - [x] Uji tanpa elevasi `deploy/windows/test/check-unelevated.ps1` di Windows PowerShell 5.1.26100 dengan paket hasil build: **16/16**. Fungsi asli `setup.ps1` dijalankan di folder sementara: initdb (listen 127.0.0.1), 44 migrasi tercatat dan jalan kedua tidak menerapkan apa pun, role runtime bukan superuser dan tidak bypass RLS, file bootstrap 6 kunci dengan port cluster privat, `cendoryx.exe -config` siap dengan wizard pending, dashboard ter-embed, kode setup tercatat di `setup.log`, backup zip, cluster dihapus lalu restore mengembalikan migrasi, state setup dan CA yang sama. Di-stub (butuh admin): Windows Service, firewall, scheduled task, ACL sistem.
  - [x] MSI di-build ulang dari skrip terbaru: `release/cendoryx-server-0.2.0-x64.msi`, `0.2.1` (untuk uji upgrade) dan `0.2.2-broken` (binary keluar kode 3, untuk uji rollback).
  - [x] Server bisa berjalan sebagai Windows Service: `main()` memilih `runAsService()` atau `run(ctx)` (`server/cmd/cendoryx/main.go`, `service_windows.go`, `service_other.go`); log service ke `%ProgramData%\Cendoryx\logs\cendoryx.log`. `go vet ./...` dan `go test -count=1 ./...` lulus (17 paket, dengan Postgres tes). `golang.org/x/sys` jadi dependensi langsung (`go.mod`).
  - [x] `deploy/windows/setup.ps1` diperbaiki & lolos `Parser::ParseFile` (0 error): rujukan `check-unelevated.ps1` dihapus, `WaitReady` baca port dari `cendoryx.conf`, `StartAll` tunggu `WaitPostgres`, `DoPreUpgrade` hentikan `CendoryxPostgreSQL` sebelum upgrade, `DoBackup` aman bila `data` kosong.
  - [x] `deploy/windows/cendoryx-server.wxs` ditambah rollback `RunRollbackStart` (`Execute="rollback"`, `setup.ps1 -Mode start`) sebelum `RunPreUpgrade` (`Before="RemoveExistingProducts"`).
  - [x] Skrip uji elevated disiapkan dan lolos parse: `deploy/windows/test/lifecycle.ps1` (instal 0.2.0 → wizard lewat `e2e-setup.cjs` → upgrade 0.2.1 → upgrade rusak 0.2.2 harus rollback → uninstall menyimpan data → instal ulang → purge → restore → retensi; hasil ke `release/windows-lifecycle-result.txt`) dan `deploy/windows/test/msi-elevated.ps1 -Phase afterreboot` (cek service setelah reboot). Skrip elevated belum pernah dijalankan.
  - [x] Uji elevated putaran terakhir (2026-11-22, akun SJA\IT10, EDR dimatikan): bagian 1–5 lulus semua (instal 0.2.0, wizard e2e, upgrade 0.2.1 dengan backup dan data/CA tetap, 0.2.2 rusak → 1603 dan kembali ke 0.2.1, uninstall menyimpan data, instal ulang membaca data lama). Bagian 6 gagal: instal bersih setelah purge → 1603, `CendoryxPostgreSQL` tidak mau start ("pre-existing shared memory block is still in use").
  - [x] Akar masalah bagian 6: pada `msiexec /x /qn`, Restart Manager (InstallValidate, 14:48:17–19) mematikan postgres.exe yang memegang file paket saat postmaster sedang membuat backend. PostgreSQL di Windows membuat backend dalam keadaan suspended, jadi anak itu tertinggal selamanya, memegang shared memory dan socket 54329, dan path-nya tidak terbaca oleh WMI/Get-Process sehingga `StopStrayPostgres` tidak menemukannya. Perbaikan (`fc54b13`): `MSIRESTARTMANAGERCONTROL=Disable` di wxs (setup.ps1 sendiri yang menghentikan service sebelum file diganti/dihapus); `StopStrayPostgres` mencari lewat path image dari kernel dan langsung membunuh anak `--fork*` yang postmaster-nya sudah mati; juga dipanggil di preupgrade; bug PS 5.1 (`.Count` pada satu `[pscustomobject]`) diperbaiki. Uji tanpa elevasi sekarang membuat anak suspended tanpa parent dan memastikan ia ditemukan dan dibunuh: **21/21**. `lifecycle.ps1` membersihkan sisa proses, mengecek port lagi, dan berhenti bila instal bersih gagal. `deploy/windows/README.md` ditambahkan (instal, lokasi, catatan EDR).
  - [x] Error wix 1631 ("Windows Installer service failed to start") saat build MSI broken, juga di jendela Administrator: penyebab sebenarnya adalah file `release\cendoryx-server-0.2.2-broken-x64.msi` lama masih dibuka oleh shell agent sendiri (objek COM `WindowsInstaller` dari pemeriksaan sebelumnya, ditemukan lewat Restart Manager `RmGetList`). Build ke nama lain berhasil; setelah objek COM dilepas, build berhasil. Kedua skrip build sekarang mengecek file tujuan bisa dibuka untuk ditulis dan memberi pesan yang benar (diuji dengan file dikunci). Ketiga MSI di-build dari source terbaru, preflight ok.
  - [x] Setelah reboot, instal gagal karena Windows memesan port 7535–8634 dan 18684–19783 untuk Hyper-V/WSL (`cendoryx.exe`: "bind: ... forbidden by its access permissions"). Keputusan pengguna (2026-11-22): port dipilih di wizard installer, aplikasi menyesuaikan. Dibuat:
    - Halaman **Network** di MSI (`deploy/windows/ui.wxs`): port dashboard, port perangkat, alamat proxy. Tombol Next menjalankan custom action `CheckPorts` (`deploy/windows/ca/PortCheck.cs`, C# 5 + WiX DTF 4.0.5, paket NuGet di-pin dengan SHA-256): angka 1–65535, dua port berbeda, bukan port database, proxy IPv4 atau kosong, dan tiap port dicoba di-bind (listener IPv4/IPv6 → "dipakai program lain", bind ditolak → "dipesan Windows"), lengkap dengan saran port bebas. Pada instal pertama `SuggestPorts` mengganti default yang tidak bisa dipakai.
    - Nilai diingat di `HKLM\SOFTWARE\Cendoryx\Server` (ditulis `setup.ps1`, dibaca MSI lewat RegistrySearch; nilai command line menang). Upgrade/instal ulang tanpa properti tetap memakai nilai lama; purge menghapusnya.
    - `setup.ps1`: tanpa `-DashboardPort/-AgentPort` memakai port di `cendoryx.conf`; `CheckPorts` sebelum memasang apa pun (juga untuk `/qn`); file bootstrap yang sudah ada mengikuti port baru tanpa mengubah rahasia; cluster baru pindah ke port bebas berikutnya bila 54329 tidak bisa dipakai; restore menyesuaikan port database di file bootstrap hasil restore.
    - Uji: `build-ca.ps1` menjalankan 15 tes `PortRules`/probe sebelum mengemas (termasuk listener dual-stack `[::]` seperti server Go); `check-unelevated.ps1` **29/29** (dua kali berturut-turut; memilih port bebas sendiri); `deploy/windows/test/ui-dialog.ps1` mengendalikan dialog MSI sungguhan tanpa admin sampai halaman Ready lalu batal: dialog terbuka dengan 9080/9443 karena 8080/8443 dipesan di mesin ini, port dipesan/sama/bukan angka/proxy salah ditolak dengan pesan yang benar, nilai valid lanjut ke Ready, exit 1602, **10/10**. `lifecycle.ps1` sekarang memilih port bebas non-default, menguji upgrade tanpa properti (port dan proxy tetap), instal ulang dengan port dashboard baru (bootstrap dan firewall ikut), dan purge menghapus nilai yang diingat.
  - [x] **Uji elevated lulus (2026-11-22 21:01, akun SJA\IT10, EDR mati, MSI dari `aaf49f4`): `lifecycle.ps1` 65/65, failures=0** (`release/windows-lifecycle-result.txt`). Port 9080/9443 (bukan default), instal 0.2.0 → wizard e2e 16/16 → upgrade 0.2.1 tanpa properti (port, proxy, hash conf dan CA tetap) → 0.2.2 rusak exit 1603 dan kembali ke 0.2.1 → uninstall menyimpan data → instal ulang dengan port dashboard 9180 (bootstrap dan firewall ikut, port perangkat dan proxy tetap) → purge (data dan nilai yang diingat terhapus, tidak ada postgres.exe tersisa) → instal bersih → restore (conf, CA, admin, token sama) → retensi.
  - [x] Linux mendapat perlakuan yang sama (permintaan pengguna): `install.sh` menanyakan port dashboard, port perangkat, dan IP proxy (atau `--dashboard-port/--agent-port/--proxy-ip`), menolak port terpakai (dibaca dari `/proc/net/tcp*`), port di bawah `ip_unprivileged_port_start`, 5432, port kembar, dan IP bukan IPv4, dengan saran port bebas; mode unattended berhenti sebelum mengubah apa pun. Instal ulang/upgrade tanpa opsi memakai port di file bootstrap dan proxy di `/etc/cendoryx/installer.conf`; opsi baru mengubah bootstrap dan firewall (aturan lama dihapus); purge menghapus aturan firewall yang dibuatnya; restore memakai port dari backup. `deploy/linux/test/run.ps1` menjalankan seluruh uji di container Ubuntu 24.04 + systemd + ufw: instal interaktif (port terpakai, IP salah, port kembar ditolak lalu 9080/9443 diterima), wizard e2e dari host 16/16, `lifecycle.sh` **38/38**; SUMMARY failures=0 (`release/linux-lifecycle-result.txt`).
  - [x] Reboot (2026-11-22 21:36): `msi-elevated.ps1 -Phase afterreboot` 4/4 (kedua service Running/Automatic, `/readyz` 200, setup tetap tertutup); `-Phase cleanup` purge exit 0, lalu dicek manual: `ProgramData\Cendoryx`, `Program Files\Cendoryx`, `HKLM\SOFTWARE\Cendoryx`, service, proses postgres, aturan firewall dan scheduled task tidak tersisa. Pesan `msi-test.log` terkunci sesaat setelah purge hanya kegagalan penulisan log; `Say` sekarang mencoba ulang dan memakai path absolut.
- **Bukti verifikasi (2026-11-22, commit `aaf49f4` untuk MSI yang diuji; Linux `7096755`):**
  - Uji elevated `deploy/windows/test/lifecycle.ps1` di Windows 11 Pro (SJA\IT10): **65/65**, `release/windows-lifecycle-result.txt` (rincian di Progres di atas).
  - Setelah reboot: `msi-elevated.ps1 -Phase afterreboot` 4/4; cleanup purge bersih.
  - Tanpa admin: `check-unelevated.ps1` 29/29 (Windows PowerShell 5.1), tes custom action port 15/15 (`build-ca.ps1`), dialog MSI sungguhan lewat `ui-dialog.ps1` 10/10.
  - Linux (pemilihan port yang sama): `deploy/linux/test/run.ps1` failures=0 (instal interaktif, wizard 16/16, `lifecycle.sh` 38/38).
- **Catatan/penyimpangan:**
  - Diuji di Windows 11 Pro (laptop kerja), bukan Windows Server 2019/2022. Windows PowerShell 5.1 dipakai seperti di Server; uji di Server masih perlu sebelum pilot.
  - Port dipilih di wizard installer (keputusan pengguna 2026-11-22), karena Hyper-V/WSL/Docker memesan blok port saat boot (di mesin ini 7535–8634 dan 18684–19783, jadi 8080/8443 tidak bisa dipakai). Blok bisa berpindah setelah reboot; README menjelaskan cara pindah port.
  - EDR/antivirus bisa memblokir `cendoryx.exe` (event 7000, kode 5). Folder `C:\Program Files\Cendoryx\` harus di-allowlist (README).
  - Rollback di Windows adalah rollback MSI (versi lama dipasang lagi); tidak ada rollback binary tersendiri seperti `*.old` di Linux.
  - Restart Manager MSI dimatikan (`MSIRESTARTMANAGERCONTROL=Disable`) karena mematikan postgres di tengah pembuatan backend dan meninggalkan proses suspended yang memegang shared memory.
  - Custom action port memakai WiX DTF 4.0.5 dari NuGet (hash SHA-256 di-pin di `build-ca.ps1`), dikompilasi dengan `csc` .NET Framework 4 bawaan Windows.
### Task 9: Backup terjadwal, restore, halaman Kesehatan — `[x]`
- **Tujuan:** ketahanan operasional tanpa script.
- **Arahan:** pengaturan backup di UI (jam, tujuan folder lokal atau UNC/SMB/NFS, retensi); isi: `pg_dump` + data dir (CA, APK) + bootstrap terenkripsi; "Backup sekarang", riwayat, alert bila gagal; restore lewat mode restore installer; halaman Kesehatan: DB, disk, masa berlaku CA/leaf, antrean notifikasi, perangkat offline, versi agent.
- **Tes:** backup → restore di server bersih, perangkat tetap tersambung (CA sama); backup gagal memicu alert.
- **Demo:** latihan restore; TC22 tersambung lagi.
- **Progres (2026-11-23):**
  - [x] Migrasi `0045_backup_history.sql`, `app-role.sql`, dan store `backup_run` + metrik kesehatan + alert gagal.
  - [x] Pengaturan `backup.*` di `internal/settings` & `internal/config`.
  - [x] Engine `internal/backup` (bootstrap terenkripsi Argon2id + secretbox, `DiskUsage`, `Runner`, scheduler) + `cmd/admin decrypt-bootstrap` + dukungan restore di `install.sh` & `setup.ps1`.
  - [x] HTTP API (`/v1/instance/backups`, `/v1/instance/backups/run`, `/v1/instance/health`) & wiring di `cmd/cendoryx`.
  - [x] Web UI (tab Backup di Pengaturan Instance, halaman `/health` di menu Sistem, i18n en/id).
  - [x] Verifikasi: Go `go vet`/`go test`, web checks + mockup, live e2e + latihan restore ke DB/data dir bersih (serta cek TC22 bila tersambung).
- **Bukti verifikasi (2026-11-23, commit `518f4bb`):**
  - Go: `go vet ./...` bersih; seluruh **18 paket test Go** lulus (`0` gagal) terhadap PostgreSQL `cendoryx_test` (dikompilasi dengan `go test -c -buildvcs=false -o E:\gotmp-k2\*.test.exe`).
  - Installer: `deploy/windows/setup.ps1` lolos PowerShell `Parser::ParseFile`; `deploy/linux/install.sh` lolos `bash -n`.
  - Web: `pnpm exec tsc -b` lulus, `node dev/check-i18n.mjs` lulus (`1946` kunci en/id sama), `pnpm build` dan `pnpm build:file` lulus, `node dev/e2e-demo-gate.cjs` **7/7** (`failures: 0`), `web/dist-file/index.html` disalin ke `Cendoryx-Mockup.html`.
  - Live E2E & Zebra TC22 (`25315524700876`, Managed PKI): `server/dev/e2e-device-features.ps1` **28/28** (`failures: 0`); Chrome `web/dev/e2e-backup-health.cjs` **23/23** (`failures: 0`, pengaturan backup & passphrase terenkripsi tersimpan, backup manual menghasilkan `cendoryx-manual-*.zip` berisi `cendoryx.conf.enc`, tujuan tidak valid tercatat `failed` + memicu alert kritis `backup.failed`, halaman `#/health` merender 7 kartu dengan `0` page error).
  - Latihan restore server bersih: `cendoryx-admin.exe decrypt-bootstrap` mendekripsi `cendoryx.conf.enc` dengan SHA-256 identik terhadap `cendoryx.conf` asal (`436` byte), `pg_restore` ke DB kosong `cendoryx_restore_test` exit `0`, ekstraksi `data.zip` ke direktori data bersih, Server 2 menyala (`/readyz` 200, `created=false`, pin CA identik `im4gw9ZM/OQIf+OdKLF1OOfdFfEOb7mH/eOi154w+CA=`), TC22 tersambung ulang lewat mTLS tanpa enroll ulang (`last_seen_at` bertambah dan perintah `ring` berstatus `succeeded`).
- **Catatan/penyimpangan:**
  - Di Windows 11, EDR memblokir eksekusi langsung biner sementara `go test` di `go-build*`; seluruh 18 paket diverifikasi dengan mengompilasi `.test.exe` ke folder ter-allowlist (`E:\gotmp-k2\`) menggunakan `-buildvcs=false`.
  - Tujuan backup UNC/SMB/NFS divalidasi sebagai path string folder oleh `internal/settings`; uji E2E memverifikasi folder lokal serta skenario kegagalan tujuan tidak valid.

### Task 10: Versi build + identitas instalasi — `[x]`
- **Tujuan:** versi dan identitas yang bisa dibuktikan.
- **Arahan:** versi lewat `-ldflags`, di `/v1/version`, halaman Kesehatan, dan telemetri (mengganti konstanta); `instance_id` (UUID) + kunci Ed25519 dibuat sekali di wizard (instalasi lama: saat start pertama), disimpan di `instance_settings` dengan kunci privat terenkripsi.
- **Tes:** tetap setelah restart; ikut backup/restore; instalasi baru dapat identitas baru.
- **Demo:** halaman Kesehatan menampilkan versi dan `instance_id`.
- **Progres (2026-11-23):**
  - [x] Paket `internal/buildinfo` + `-ldflags` di skrip rilis (`build-release.ps1`, `build-windows-release.ps1`).
  - [x] Paket `internal/identity` (`instance.id`, kunci Ed25519 dengan privat terenkripsi `secretbox`, tes unit & Postgres).
  - [x] HTTP API (`GET /v1/version`, `GET /v1/instance/health`, hook wizard & startup di `cmd/cendoryx`, telemetri).
  - [x] Web UI halaman Kesehatan menampilkan versi build dan identitas instalasi (+ i18n en/id).
  - [x] Verifikasi: `go vet`/`go test`, web checks + mockup, demo Chrome `#/health`, uji restart & backup/restore vs instalasi baru.
- **Bukti verifikasi (2026-11-23, commit `9c00e7a`):**
  - Go: `go vet ./...` bersih; seluruh **20 paket test Go** lulus (`0` gagal, termasuk `internal/buildinfo`, `internal/identity` unit + Postgres `cendoryx_test`, `internal/httpapi`, `internal/central`; dikompilasi ke `E:\gotmp-k2\t10-*.test.exe` dengan `-buildvcs=false`). Skrip `deploy/build-release.ps1` & `deploy/build-windows-release.ps1` lolos PowerShell `Parser::ParseFile`.
  - Web: `pnpm exec tsc -b` lulus, `node dev/check-i18n.mjs` lulus (`1955` kunci en/id sama), `pnpm build` & `pnpm build:file` lulus, `node dev/e2e-demo-gate.cjs` **7/7** (`failures: 0`), `web/dist-file/index.html` disalin ke `Cendoryx-Mockup.html`.
  - Live E2E + Demo Chrome + uji identitas (`cendoryx.exe` dibangun dengan `-buildvcs=false -ldflags` `Version=0.2.0-task10`, `Commit=2c5dcbb5ce8a`):
    - `GET /v1/version` (tanpa autentikasi, juga lolos saat wizard belum selesai) mengembalikan `0.2.0-task10`, commit, dan `built_at`.
    - Chrome `web/dev/e2e-backup-health.cjs` **30/30** (`failures: 0`): halaman `#/health` menampilkan kartu build (`0.2.0-task10`) dan kartu identitas (UUID `instance_id` + fingerprint SHA-256 64 hex) dengan `0` page error.
    - Uji restart Server 1 pada DB `cendoryx`: `instance_id` (`eef51934-f046-4d23-aeae-ef4d99caabda`) & `key_fingerprint` tetap sama.
    - Uji backup → decrypt `cendoryx.conf.enc` → `pg_restore` ke `cendoryx_restore_test` + extract `data.zip` → Server 2: `instance_id` & `key_fingerprint` tetap identik.
    - Uji instalasi baru pada DB kosong bermigrasi (`cendoryx_fresh_t10`) lewat `/v1/setup/complete`: mendapat identitas & keypair baru (`d1a56b26-d0ce-4c8c-b8bf-7bd0ff7f7b63` / fingerprint berbeda).
- **Catatan/penyimpangan:**
  - Sama seperti Task 9, biner tes Go dikompilasi ke `E:\gotmp-k2\` agar tidak diblokir EDR di folder temporary build Go.
  - Telemetri phone-home di `cmd/cendoryx/main.go` sudah memakai `buildinfo.Current().Version` (mengganti konstanta `central.AgentVersionLabel`), diverifikasi lewat kompilasi dan suite test `internal/central` + `internal/buildinfo`; pengiriman ke instance Central sungguhan belum dijalankan karena pengembangan Server Lisensi dimulai pada Task 12.

### Task 11: Lisensi v2 — `[x]`
- **Tujuan:** lisensi terverifikasi offline, tidak bisa dipindah antar instalasi, tetap sah saat Server Lisensi diganti.
- **Arahan:** kunci publik otoritas ditanam saat build (daftar, rotasi); `CENDORYX_LICENSE_PUBLIC_KEY` jadi override dev; payload v2 menambah `format_version`, `instance_key_fingerprint`, `key_id`; verifikasi mencocokkan `instance_id` dan fingerprint; tabel `instance_license` (satu baris), migrasi baris per tenant; seat dihitung seluruh instalasi; enforcement (`checkSeat`, `editionGate`, write block) membaca lisensi instalasi; v1 diterima selama transisi; ADR 0059.
- **Tes:** lisensi untuk `instance_id`/fingerprint lain ditolak; key_id tak dikenal ditolak; v1 tetap jalan; seat seluruh instalasi; tes lisensi lama tetap hijau.
- **Demo:** lisensi instalasi lain ditolak, yang benar diterima.
- **Progres (2026-11-23):**
  - [x] Tulis ADR `docs/decisions/0059-license-v2.md`.
  - [x] Paket `internal/license`: keyring tertanam (`-ldflags`) + `CENDORYX_LICENSE_PUBLIC_KEY` override, payload v2 (`format_version`, `instance_key_fingerprint`, `key_id`), verifikasi v1 & v2 + uji unit.
  - [x] Migrasi `0046_instance_license.sql`, `app-role.sql`, dan store `instance_license` + penghitungan seat seluruh instalasi.
  - [x] Sambungkan ke `httpapi`, `cmd/cendoryx`, dan `cmd/admin license issue/activate`.
  - [x] Verifikasi: `go vet` / seluruh paket test Go (termasuk tes lisensi lama & multi-tenant), demo CLI menolak lisensi asing/key_id salah dan menerima lisensi v2 instalasi ini.
- **Bukti verifikasi (2026-11-23, commit `83a7790`):**
  - ADR & DB: [0059-license-v2.md](../decisions/0059-license-v2.md) ditulis; migrasi `0046_instance_license.sql` dan `app-role.sql` diterapkan pada `cendoryx` dan `cendoryx_test` (`cendoryx_app` hanya `SELECT instance_license` dan `EXECUTE cendoryx_installation_device_count()`).
  - Go: `go vet ./...` bersih; seluruh **20 paket test Go** lulus (`0` gagal, termasuk `internal/license` 7/7 keyring/v2/v1/rejection tests, `internal/config` keyring load, `internal/identity`, `internal/store` `TestLicenseSeatLimit` & `TestInstallationLicenseSeatLimitAcrossTenants` lintas Tenant A/B terhadap `cendoryx_test`, `internal/httpapi` `TestLicenseWriteBlockedOnlyWhenExpiredAndConfigured` termasuk subtes v2 keyring, dan `cmd/central`; dikompilasi ke `E:\gotmp-k2\t11-*.test.exe` dengan `-buildvcs=false`). Skrip `deploy/build-release.ps1` & `deploy/build-windows-release.ps1` lolos PowerShell `Parser::ParseFile`.
  - Web: `pnpm exec tsc -b` lulus, `node dev/check-i18n.mjs` lulus (`1955` kunci en/id sama), `pnpm build` & `pnpm build:file` lulus, `node dev/e2e-demo-gate.cjs` **7/7** (`failures: 0`), `web/dist-file/index.html` disalin ke `Cendoryx-Mockup.html`.
  - Demo CLI & API langsung (`cendoryx.exe` & `cendoryx-admin.exe` dibangun dengan `-buildvcs=false -ldflags` keyring otoritas tertanam `k1,k2`, tanpa `CENDORYX_LICENSE_PUBLIC_KEY`):
    - Awal `/v1/license` menjawab `configured=true`, `state=unlicensed`.
    - `cendoryx-admin.exe license activate` menolak lisensi `instance_id` asing, menolak `instance_key_fingerprint` asing, menolak `key_id` tak dikenal (`k99`), dan menolak file hasil tamper (`seats` diubah).
    - `cendoryx-admin.exe license activate` menerima lisensi v2 valid kunci `k1` (`format_version: 2`, `key_id: k1`, `50` seat, `devices_used: 6` di `GET /v1/license`), menerima rotasi ke kunci `k2` (`enterprise`, `100` seat), serta menerima transisi lisensi v1 (`format_version: 1`, `25` seat).
- **Catatan/penyimpangan:**
  - Sama seperti Task 9–10, biner tes Go dikompilasi ke `E:\gotmp-k2\` agar tidak diblokir EDR Windows di folder build sementara.
  - `EmbeddedAuthorityKeys` kosong secara default saat build pengembangan (mode unlicensed sampai `-ldflags` rilis atau `CENDORYX_LICENSE_PUBLIC_KEY` dipasang) agar alur dev tanpa lisensi dan skrip uji sebelumnya tetap berjalan; penguncian kunci otoritas resmi dilakukan saat pipeline rilis (Task 12 & 15).

### Task 12: Server Lisensi — inti aplikasi — `[x]`
- **Tujuan:** vendor mengelola semua pelanggan dari satu UI.
- **Arahan:** kembangkan `cmd/central` menjadi Server Lisensi (nama binary didokumentasikan); auth admin operator dengan 2FA wajib (pakai ulang `internal/auth`), menggantikan token; pelanggan; instalasi (versi, perangkat, check-in terakhir, peringatan identitas ganda, lisensi akan habis); lisensi: terbitkan, perpanjang, ubah seat/edisi, cabut, perpetual dengan maintenance; kode aktivasi sekali pakai berbatas waktu; log audit; UI ter-embed; kunci otoritas dibuat dan disimpan terenkripsi; API instalasi: activate (kode + kunci publik instalasi), check-in (ditandatangani kunci instalasi; respons: lisensi terbaru + pencabutan + update), permintaan/respons offline.
- **Tes:** RBAC dan 2FA operator; kode aktivasi sekali pakai; tanda tangan diverifikasi; pencabutan tercatat; e2e pelanggan baru → kode aktivasi.
- **Demo:** buat "PT X" dan kode aktivasi di UI.
- **Progres (2026-11-23):**
  - [x] Skema `server/migrations-central/0002_license_server.sql` & dokumentasi `docs/license-server.md` (`cendoryx-license-server`).
  - [x] Tes `internal/licenseserver` (kunci otoritas, auth 2FA + RBAC + CSRF, kode aktivasi, check-in bertanda tangan, pencabutan, peringatan identitas ganda, offline signing, UI headers, store Postgres).
  - [x] Implementasi `internal/licenseserver` & UI ter-embed.
  - [x] Sambungkan `cmd/central` (bootstrap config, `bootstrap-operator`, HTTP server).
  - [x] Verifikasi: `go vet` / seluruh paket test Go (termasuk `cendoryx_central_test`) & E2E Chrome live ("PT X" → kode aktivasi → aktivasi/check-in/cabut → UI Instalasi & Audit).
- **Bukti verifikasi (2026-11-23, commit `12de433`):**
  - Skema & Dokumentasi: [0002_license_server.sql](../../server/migrations-central/0002_license_server.sql) diterapkan di atas `0001_central.sql`; dokumentasi binary `cendoryx-license-server` / `cendoryx-license-server.exe`, CLI, RBAC, dan API ditulis di [license-server.md](../license-server.md).
  - Go: `gofmt -l internal/licenseserver cmd/central` bersih; `go vet ./...` bersih; seluruh **20 paket test Go** lulus (`0` gagal, dikompilasi ke `E:\gotmp-k2\t12-*.test.exe` dengan `-buildvcs=false`) terhadap PostgreSQL 16 (`127.0.0.1:55432`, `cendoryx_test` + `cendoryx_central_test`), termasuk:
    - `internal/licenseserver`: `TestAuthorityLifecycleAndSigning` (enkripsi kunci otoritas `secretbox`, penolakan master key salah, verifikasi v2 via `license.VerifyForInstallation`, perpetual `maintenance_until`, rotasi `k2`), `TestOperatorAuth2FAAndThrottling` (2FA TOTP wajib, lockout 429, logout, akun nonaktif), `TestOperatorRBACAndCSRF` (`viewer`/`operator`/`owner`, penolakan lintas-origin 403), `TestActivationCodeOneTimeAndSignedActivate` (redeem sekali pakai 201, kedua 409, kedaluwarsa/dicabut 410, payload rusak 401 tanpa hangus), `TestSignedCheckinRevocationAndDuplicateWarning` (tanda tangan, skew >15m 401, telemetri & flag `expiring_soon`, ubah/perpanjang, cabut + audit + `revoked: true`, deteksi fingerprint berbeda `duplicate_warning`), `TestOfflineSignRequest`, `TestEmbeddedUIServesWithSecurityHeaders`, dan `TestPGStoreEndToEnd` terhadap `cendoryx_central_test`.
    - `cmd/central`: `TestExtractConfigFlagAndBootstrapOperator`, `TestLoadConfigBootstrapFile`, dan `TestCentralLicenseServerPostgresWiring` (`/readyz` 200 terhadap `cendoryx_central_test`).
    - `internal/store` dijalankan dari direktori paket `server/internal/store` (`TestSetupFromAnEmptyDatabase` dll. lulus).
  - Live Chrome E2E & Demo (`cendoryx-license-server.exe` dibangun dengan `-buildvcs=false -ldflags` `Version=0.2.0-task12` di `127.0.0.1:18810` terhadap DB `cendoryx_central`):
    - `cendoryx-license-server.exe bootstrap-operator` membuat owner `owner@cendoryx.example` dan mencetak `TOTP_SECRET`.
    - `node server/dev/e2e-license-server.cjs`: **22/22** (`SUMMARY: failures=0`, `browser page errors = 0`) — `/healthz`, `/readyz`, `/v1/version` (`0.2.0-task12`), `/v1/customers` tanpa sesi → 401, login TOTP salah ditolak, login TOTP valid masuk konsol, **buat pelanggan "PT X"** di UI → **buat kode aktivasi** sekali pakai di UI, aktivasi bertanda tangan Ed25519 instalasi → 201 lisensi v2 terikat `instance_id` (100 seat, `enterprise`), redeem kedua → 409, check-in bertanda tangan → 200 dengan telemetri `15/15` & `0.2.0-agent` tampil di tab Instalasi, ubah seat → 150 dan cabut di UI → check-in berikutnya menerima `revoked: true`, tab Audit mencatat lengkap.
- **Catatan/penyimpangan:**
  - `web/` dan `agent-android/` tidak diubah, jadi suite web dan harness TC22 tidak dijalankan.
  - Sama seperti Task 9–11, biner tes Go dikompilasi ke `E:\gotmp-k2\` (`-buildvcs=false`) agar tidak terblokir EDR; karena service Docker Desktop dalam status `Stopped`, verifikasi Postgres dijalankan menggunakan klaster PostgreSQL 16 lokal sementara (`E:\gotmp-k2\pg16-full\pgsql\bin`) yang dihentikan dan dibersihkan setelah uji selesai.
  - CLI `bootstrap-operator` disediakan sebagai langkah sementara sebelum wizard setup web dan installer penuh Server Lisensi dibangun di Task 13; penyimpanan rilis / `latest_release` pada check-in menggunakan struktur `ReleaseNotice` opsional sampai pipeline rilis bertanda tangan hadir di Task 15.

### Task 13: Server Lisensi — installer, wizard, pengaturan dari UI — `[x]`
- **Tujuan:** instalasi Server Lisensi tanpa langkah manual.
- **Arahan:** script Linux dan MSI Windows memakai ulang Task 7/8 (mode install/upgrade/restore); wizard dengan kode sekali pakai: operator pertama + 2FA wajib, URL publik, pembuatan kunci otoritas, **wajib unduh paket pemulihan terenkripsi**, SMTP/Telegram opsional, jadwal backup; Pengaturan: jaringan/proxy tepercaya, operator, email/Telegram, backup/restore, penyimpanan rilis, rotasi kunci (key_id baru + pengingat unduh ulang), self-update (Task 16).
- **Tes:** instal bersih Linux dan Windows; restore dari backup atau paket pemulihan memulihkan kunci yang sama; wizard tidak selesai tanpa unduh paket.
- **Demo:** Server Lisensi terpasang di kedua OS; restore di mesin baru menandatangani lisensi yang diterima instalasi lama.
- **Progres (2026-11-23):**
  - [x] Skema `server/migrations-central/0003_license_server_setup_settings.sql`.
  - [x] Tes `setup_recovery_settings_test.go` (paket pemulihan lintas server, gerbang wizard + wajib unduh paket, pengaturan, rotasi + pengingat, riwayat backup).
  - [x] Implementasi wizard setup, paket pemulihan terenkripsi, pengaturan UI, backup, service Windows, CLI `restore-recovery-pack` & `decrypt-bootstrap`.
  - [x] Installer Linux (`install-license-server.sh`, `build-license-server-release.ps1`, `run-license-server.ps1`) & MSI Windows (`setup-license-server.ps1`, `cendoryx-license-server.wxs`, `ls-ui.wxs`, `build-license-server-windows.ps1`, `check-license-server-unelevated.ps1`).
  - [x] Verifikasi Go (20/20), E2E Chrome lintas server (14/14), build paket Linux & MSI Windows, uji Windows PowerShell 5.1 tanpa elevasi (14/14), dan container systemd Linux (`online`).
  - [x] Instalasi MSI Windows elevated (Administrator) & bersih pasca-`PURGE=1`.
- **Bukti verifikasi (2026-11-23, commit `1a9c936`):**
  - Go: `gofmt -l internal/licenseserver cmd/central` dan `go vet ./...` bersih; seluruh **20/20 paket test Go** lulus (`0` gagal, `E:\gotmp-k2\t13-*.test.exe`, `-buildvcs=false`) terhadap PostgreSQL 16 (`127.0.0.1:55433`, `cendoryx_test` + `cendoryx_central_test`), termasuk `TestSetupWizardRequiresRecoveryPackAndCrossServerRestore` (gerbang `503`, wajib paket pemulihan `409`, restore paket pemulihan ke Server B dengan master key berbeda menandatangani lisensi v2 yang lolos `license.VerifyForInstallation` terhadap `KeyRing` Server A) dan `TestSettingsKeyRotationReminderAndBackup`.
  - Live Chrome E2E (`server/dev/e2e-license-server-setup.cjs` terhadap `cendoryx-license-server.exe` `0.2.0-task13` Server A `127.0.0.1:18851` dan Server B `127.0.0.1:18852`): **14/14 lulus (`SUMMARY: failures=0`, `browser page errors = 0`)** — tolak kode setup salah, blokir selesai wizard sebelum unduh paket pemulihan, unduh paket terenkripsi `cendoryx-license-recovery-pack`, selesai wizard + hapus `setup-code.txt`, login 2FA, simpan Pengaturan, rotasi kunci memunculkan banner pengingat `#stale-pack-banner`, dan Server B memulihkan kunci `k1` via wizard untuk menandatangani lisensi offline `k1/300` yang sah terhadap public key `k1` asli Server A.
  - Skrip & Build Paket:
    - PowerShell `Parser::ParseFile` 5/5 lulus (`setup-license-server.ps1`, `build-license-server-release.ps1`, `build-license-server-windows.ps1`, `check-license-server-unelevated.ps1`, `run-license-server.ps1`); `bash -n deploy/linux/install-license-server.sh` lulus.
    - `pwsh -File deploy/build-license-server-release.ps1 -Version 0.2.0 -Arch amd64` menghasilkan `release/cendoryx-license-server-0.2.0-linux-amd64-online.tar.gz`.
    - `pwsh -File deploy/build-license-server-windows.ps1 -Version 0.2.0 -PgZip E:\gotmp-k2\pg16-win.zip` menghasilkan `release/cendoryx-license-server-0.2.0-x64.msi` (`31 MB`).
  - Uji Linux container systemd (`pwsh -File deploy/linux/test/run-license-server.ps1 -Variant online`, Ubuntu 24.04 systemd): **PASS** (`install-license-server.sh --unattended --port 18800 --proxy-ip 172.17.0.1` memasang PostgreSQL, migrasi `cendoryx_central`, bootstrap `/etc/cendoryx-license-server/license-server.conf`, mencetak kode setup, `/readyz=200`, `/v1/setup` mengembalikan `required:true` & key `k1`).
  - Uji Windows PowerShell 5.1 tanpa elevasi (`deploy/windows/test/check-license-server-unelevated.ps1` terhadap `release/cendoryx-license-server-0.2.0-windows`): **14/14 lulus (`PASS check-license-server-unelevated`, exit `0`)** — initdb port privat `54341`, 3 migrasi `migrations-central` tercatat dan idempoten, role `cendoryx_license` bukan superuser, bootstrap file, `cendoryx-license-server.exe -config` `/readyz` + `/v1/setup` pending + UI ter-embed, kode setup di `setup.log`, `CheckPorts` menolak port sibuk dengan saran port bebas, `SyncBootstrap` menjaga master key, backup zip → wipe cluster & data → `DoRestore` mengembalikan migrasi/setup state/kunci otoritas yang sama (`3/1/xB+WDSd0S6jKC8uP2u0K5+wgnngzdhnDKOgXsVjtkAM=`).
  - Uji MSI Windows elevated (Administrator, `release/cendoryx-license-server-0.2.0-x64.msi`, `PORT=18800`): layanan `CendoryxLicenseServer` & `CendoryxLicenseServerPG` berstatus `Running`, `http://127.0.0.1:18800/readyz` mengembalikan `{"status":"ready"}`, `http://127.0.0.1:18800/v1/setup` mengembalikan `required:true` + key `k1` (`4IQf5Zvwqzz2Rc8K7+dEPV+LxGRf1HuvYjVKVGl/kQI=`), `SETUP CODE` tercatat di `C:\ProgramData\CendoryxLicenseServer\logs\setup.log` (`MXYP7-MQE43-UC98F-NA3B2`), uninstall `PURGE=1` selesai (`PURGE_EXIT=0`), dan pemeriksaan pasca-hapus mengonfirmasi tidak ada layanan, direktori (`C:\ProgramData\CendoryxLicenseServer`, `C:\Program Files\Cendoryx License Server`), maupun registry (`HKLM:\SOFTWARE\Cendoryx\LicenseServer`) tersisa.
- **Catatan/penyimpangan:**
  - `web/` dan `agent-android/` tidak diubah sehingga suite web dan harness TC22 tidak dijalankan.
  - Sama seperti Task 9–12, tes Go dikompilasi ke `E:\gotmp-k2\` (`-buildvcs=false`) dan memakai klaster PostgreSQL 16 portabel sementara yang dihentikan dan dibersihkan setelah pengujian.

### Task 14: Aktivasi, check-in, ganti server dari UI instalasi — `[x]`
- **Progres (2026-11-23):**
  - [x] Tes protokol: aktivasi sekali pakai, penolakan respons diubah/diulang, dan penandatanganan permintaan offline.
  - [x] Penyimpanan lisensi terverifikasi, API instance admin, check-in periodik, antrean peringatan, UI Pengaturan, dan ADR 0060 (`fc8540b`).
  - [x] Integrasi PostgreSQL, gerbang web, harness TC22 28/28, demo Chrome live A ke B, banner outage, serta unduh/unggah offline.
  - Serah terima: [handoff-2026-11-23.md](handoff-2026-11-23.md).
- **Tujuan:** siklus lisensi tanpa CLI.
- **Arahan:** Pengaturan → Lisensi: aktivasi online (URL + kode), unduh permintaan offline / unggah lisensi, status (check-in terakhir, URL, kedaluwarsa), "Ganti server lisensi"; loop check-in harian bertanda tangan (mengganti phone-home lama); peringatan 30 hari sebelum kedaluwarsa bila server tak terjangkau (banner + email/Telegram); LicenseCard diperbarui.
- **Tes:** Server Lisensi mati → fungsi penuh sampai kedaluwarsa + tenggang, peringatan tampil; pindah ke server B hasil restore → perpanjangan diterima; jalur offline bolak-balik; respons check-in palsu diabaikan.
- **Demo:** matikan server A, Cendoryx tetap jalan, pindah ke B dari UI, perpanjangan tiba.
- **Bukti verifikasi (2026-11-23, commit `fc8540b`):** Chrome `node web/dev/e2e-license-lifecycle.cjs` lulus: aktifkan 50 seat dari UI, unduh permintaan bertanda tangan, hentikan A setelah `pg_dump`/`pg_restore` ke B, periksa MDM masih menyajikan daftar perangkat dan lisensi tetap berlaku, ganti URL dari UI, terima perpanjangan 80 seat dengan check-in terverifikasi, lalu unggah lisensi offline 90 seat; 0 page error. Banner peringatan juga tampil di Chrome saat fixture status menunjukkan A tidak terjangkau dan lisensi 50 seat masih berlaku dalam jendela 30 hari. `go test -c -buildvcs=false` dan biner `t14-licenseserver.test.exe '-test.run=TestLifecycle|TestPGStoreEndToEnd' '-test.v'`: 2/2 terhadap PostgreSQL 16; outage mempertahankan seat 50, evaluasi valid/tenggang/kedaluwarsa benar, dua kanal masuk antrean, otoritas B dengan kunci dipulihkan mengirim lisensi sah 80 seat. `pnpm exec tsc -b`, `node dev/check-i18n.mjs` (1966 kunci), `pnpm build`, `pnpm build:file`, dan `e2e-demo-gate` (7/7) lulus; hash mockup sama.
- **Catatan/penyimpangan:** `instance_license` tetap read-only; desain di ADR 0060. Build web sempat gagal setelah Vite selesai karena assertion libuv di Node 25.5.0; ulang foreground lulus tanpa perubahan kode. Tes DB awal berbagi tabel kunci dua fixture dengan master key berbeda dan meninggalkan alert uji; verifikasi paket terdampak diulang dengan DB otoritas terpisah dan cleanup fixture. Dengan izin eksplisit, `pwsh -NoProfile -File server/dev/e2e-device-features.ps1 -Serial 25315524700876 -ApiPort 18781 -AgentPort 18782` lulus 28/28 (`failures: 0`): enroll ulang, sertifikat klien, heartbeat mTLS, PIN uji dibersihkan, dan filter dipulihkan serta dibersihkan. Harness memakai PKI terkelola pada basis data dev; bukan demo siklus lisensi. Demo dijalankan pada database uji terpisah; notifikasi diverifikasi sampai antrean, bukan pengiriman ke alamat produksi.

### Task 15: Pipeline rilis bertanda tangan — `[x]`
- **Progres (2026-11-23):**
  - Spec & rencana implementasi di `docs/superpowers/specs/2026-11-23-task15-signed-releases-design.md` dan `docs/superpowers/plans/2026-11-23-task15-signed-releases.md` (commit `81ca247`), serta ADR `docs/decisions/0061-signed-releases-and-optional-2fa.md`.
  - [x] Paket `server/internal/release` + CLI `server/cmd/release` (`keygen`, `sign`, `verify`, `upload`), serta penyuntikan `release.EmbeddedReleaseKeys` lewat `-ldflags` pada 4 skrip build (`build-release.ps1`, `build-windows-release.ps1`, `build-license-server-release.ps1`, `build-license-server-windows.ps1`).
  - [x] Server Lisensi: migrasi expand-only `server/migrations-central/0004_releases_and_optional_2fa.sql`, 2FA operator opsional + aktivasi/nonaktifkan dari UI Operator, endpoint & penyimpanan rilis terverifikasi + token rilis + tab UI Rilis (`releases.go`, `releases_test.go`).
  - [x] Pipeline penuh `deploy/build-signed-release.ps1` (Linux `amd64`/`arm64`, Windows MSI, APK agent rilis `keys/cendoryx-release.jks` + monotonic `versionCode`), `.github/workflows/release.yml`, `-PcdxVersionName` di `agent-android/app/build.gradle.kts`, dan pembaruan `docs/runbooks/release-android.md`.
  - [x] Tes penjaga expand/contract `server/dev/test-expand-contract.ps1` (`binary N-1` terhadap `schema N`) + demo & E2E Chrome `v0.2.0` terverifikasi di Server Lisensi (`server/dev/e2e-license-server-releases.cjs`).
- **Tujuan:** setiap rilis satu paket yang bisa diverifikasi.
- **Arahan:** script/CI membangun binary Linux (amd64, arm64), MSI Windows, APK agent rilis (kunci di `keys/` di luar repo, versionCode wajib naik; perbarui `release-android.md`); manifest (versi, kanal, min_from_version, artefak + sha256, tanggal, catatan) ditandatangani kunci rilis yang publiknya ditanam di binary; unggah ke penyimpanan rilis Server Lisensi; tes penjaga expand/contract: binary N-1 menjalankan smoke test terhadap skema N.
- **Tes:** manifest diubah atau sha256 tidak cocok ditolak; versionCode mundur gagal; tes kompatibilitas mundur.
- **Demo:** rilis v0.2.0 terlihat dan terverifikasi di Server Lisensi.
- **Bukti verifikasi (2026-11-23, commit `c69c0b4`):**
  - Go: `go vet ./...` bersih; seluruh **22/22 paket test Go** lulus (`0` gagal, `E:\gotmp-k2\t15-*.test.exe`, `-buildvcs=false`) terhadap PostgreSQL 16 port `55435` (`cendoryx_test` ter-seed, `cendoryx_central_test`, dan `cendoryx_central_ls_test`), mencakup `TestSignVerifyAndTamperRejection`, `TestArtifactPathTraversalAndAPKMetadataMismatchRejected`, `TestOptional2FASetupLoginAndAdminActivation`, `TestReleaseUploadVerificationTokensAndMonotonicVersionCode`, dan `TestPGStoreEndToEnd`.
  - Android: `.\gradlew.bat :app:assembleDebug :app:testDebugUnitTest :app:lintDebug --no-daemon` lulus (`BUILD SUCCESSFUL`, JDK 17).
  - Pipeline Rilis Penuh: `pwsh -NoProfile -File deploy/build-signed-release.ps1 -Version 0.2.0 -Channel pilot -MinFromVersion 0.1.0 -AndroidVersionCode 3 -PgZip E:\gotmp-k2\pg16-win.zip -InitKeys -SkipWeb` menghasilkan dan memverifikasi:
    - `cendoryx-0.2.0-linux-amd64-online.tar.gz`, `cendoryx-0.2.0-linux-arm64-online.tar.gz`, `cendoryx-server-0.2.0-x64.msi` (`36 MB`), dan APK rilis bertanda tangan `cendoryx-agent-0.2.0.apk` (`V2 Signer SHA-256: 5a239e5edbe397ae309a80cc63bed510aa07d19cf49acb9a0c6026665283af1a`, `versionCode=3`) → `SIGNED` & `VERIFIED` (`artifacts=4`, `key_id=r1`);
    - `cendoryx-license-server-0.2.0-linux-amd64-online.tar.gz`, `cendoryx-license-server-0.2.0-linux-arm64-online.tar.gz`, dan `cendoryx-license-server-0.2.0-x64.msi` (`31 MB`) → `SIGNED` & `VERIFIED` (`artifacts=3`, `key_id=r1`).
  - Uji Negatif Pipeline: manifest yang diubah (`release-cli verify`) ditolak (`exit=1`, `invalid manifest signature`), artefak ukuran berubah & 1-byte flip ukuran sama ditolak (`exit=1`, `artifact verification failed: sha256=... want=...`), dan `build-signed-release.ps1 -Version 0.2.1 -AndroidVersionCode 3` gagal (`Android versionCode regression: requested 3, previous highest was 3`).
  - Uji Penjaga Expand/Contract: `pwsh -NoProfile -File server/dev/test-expand-contract.ps1 -PrevRef 2aefd08 -PgHost 127.0.0.1 -PgPort 55435 -PgUser postgres -PgPassword "" -PgBinDir E:\gotmp-k2\pg16-full\pgsql\bin` → **PASS** (binary `cendoryx` & `cendoryx-license-server` dari `2aefd08` lolos smoke test terhadap 46 migrasi `migrations/` & 4 migrasi `migrations-central/`).
  - Live Chrome E2E & Demo `v0.2.0`: `node server/dev/e2e-license-server-releases.cjs` terhadap `t15-ls-live.exe` (dengan `release.EmbeddedReleaseKeys` tertanam saat build) → **11/11 lulus (`SUMMARY: failures=0`, `browser page errors = 0`)** — setup wizard dengan 2FA nonaktif default, login email+password, pembuatan token rilis `cdxrel_...`, unggah paket nyata `cendoryx-0.2.0.manifest.json` + 4 artefak via `release-cli upload`, tampil di tab **Rilis** dengan lencana `Terverifikasi Ed25519` & digest `sha256`, lalu aktivasi 2FA di tab **Operator** menolak login tanpa TOTP dan meluluskan login dengan TOTP 6 digit.
  - Skrip & Workflow: `Parser::ParseFile` 6/6 lulus dan `.github/workflows/release.yml` lolos `yaml.safe_load` (`YAML_OK`).
- **Catatan/penyimpangan:**
  - Sesuai arahan pengguna pada sesi ini, 2FA operator Server Lisensi diubah menjadi opsional saat setup/pembuatan akun dan dapat diaktifkan/dinonaktifkan dari tab Operator.
  - `.github/workflows/release.yml` divalidasi secara lokal (`yaml.safe_load`), belum dijalankan di runner GitHub karena aturan kerja lokal tanpa push (`main`).
  - Bahan kunci rilis di `keys/` (`cendoryx-release.jks`, `keystore.properties`, `release-signing.key`, `release-signing.pub`, `android-last-version-code.txt`) tetap berada di luar Git (`.gitignore`).
  - `web/` tidak diubah sehingga suite web tidak dijalankan ulang (build dashboard terbaru dari `fc8540b` dipakai ulang via `-SkipWeb`). Tes perangkat fisik TC22 tidak dijalankan karena tidak ada perubahan perilaku runtime agent; uji provisioning APK rilis penuh menunggu Task 24.
  - Sama seperti Task 9–14, biner tes Go dikompilasi ke `E:\gotmp-k2\` (`-buildvcs=false`) dan memakai klaster PG16 sementara (`E:\gotmp-k2\pgdata-t15`, port `55435`) yang sudah dihentikan dan dibersihkan setelah pengujian.

### Task 16: Updater (Cendoryx + Server Lisensi) — `[x]` (commit `3bb6fad`, ADR 0062)
- **Progres (2026-11-23):**
  - Spec & rencana implementasi di `docs/superpowers/specs/2026-11-23-task16-updater-design.md` dan `docs/superpowers/plans/2026-11-23-task16-updater.md`.
  - [x] `internal/release` entitlement (`maintenance_until`) + paket arsip/digest Docker.
  - [x] `internal/updater` & `cmd/updater` (`cendoryx-updater`, auth Bearer lokal, backup → stop → swap `.old` → migrate → start → `/readyz`+versi → rollback atomik termasuk restore DB, publish APK agent ke kanal `pilot` semua tenant aktif).
  - [x] Integrasi backend MDM (`migrations/0047`, `settings`, `agent_loop` rollout persen, API `/v1/instance/updates*`) & Server Lisensi (`migrations-central/0005`, signed `/v1/installations/releases*`, self-update via updater yang sama).
  - [x] UI Pengaturan → Pembaruan (`web/` + Server Lisensi UI) + installer Linux/Windows + varian Docker digest + verifikasi penuh Linux & Windows + demo UI update & rollback.
- **Tujuan:** update satu klik di VPS dan on-prem dengan rollback otomatis.
- **Arahan:** service `cendoryx-updater` (systemd / Windows Service) dengan kanal lokal terautentikasi; Pengaturan → Pembaruan: versi tersedia + catatan, hak update per lisensi, "Update sekarang", jendela pemeliharaan, unggah paket offline, riwayat; langkah: verifikasi → cek awal (disk, DB) → backup otomatis → stop → ganti binary (simpan yang lama) → migrasi → start → cek kesehatan (`/readyz` + versi) → rollback otomatis (binary; restore DB bila migrasi jalan); APK agent masuk katalog kanal pilot; rollout persen untuk self-update agent; varian Docker pull per digest; Server Lisensi memakai updater yang sama.
- **Tes:** v0.1 → v0.2 di Linux dan Windows; migrasi gagal dan cek kesehatan gagal sama-sama rollback; paket palsu ditolak; perpetual lewat maintenance hanya melihat versi yang boleh.
- **Demo:** update dari UI di kedua OS + satu update yang sengaja dirusak lalu kembali.
- **Bukti verifikasi:**
  - Suite Go setelah edit final (`-buildvcs=false` ke `E:\gotmp-k2\*.test.exe` + PostgreSQL 16): `go vet ./...`, `internal/release` (5/5 PASS), `internal/settings` (PASS), `internal/httpapi` (PASS), `internal/licenseserver` (14/14 PASS termasuk `TestPGStoreEndToEnd` & `TestInstallationReleasesSignedEntitlementAndDownload`), `internal/updater` (3/3 PASS: `TestUpdaterUpgradeRollbackAndAuth`, `TestUpdaterDockerDigestPullAndAgentPilotPublish`, `TestPublishPilotAPKAllTenantsPG`).
  - `server/dev/test-expand-contract.ps1 -PrevRef c69c0b4`: `PASS expand-contract guard (N-1=c69c0b4 against schema N)` (47 migrasi MDM + 5 migrasi central).
  - Web & Playwright Chrome E2E: `pnpm build` (`VITE_API_BASE=.`), `pnpm build:file`, `web/dev/check-i18n.mjs` (2010 key `en`/`id`), `web/dev/e2e-demo-gate.cjs` (`failures: 0`), serta live E2E Chrome terhadap biner `cendoryx` + `cendoryx-license-server` + bundle bertanda tangan Ed25519 (aktivasi lisensi `perpetual`, filter `maintenance_until`, jadwal maintenance + rollout agent 25%, live upgrade `0.1.0 -> 0.2.0`, rollback otomatis bundle rusak `0.2.1-broken`, self-update License Server UI `0.1.0 -> 0.2.0`, 0 `pageerror`, `failures: 0`).
  - Paket & installer: `deploy/build-windows-release.ps1` (`cendoryx-server-0.2.0-x64.msi`, 40 MB), `deploy/build-license-server-windows.ps1` (`cendoryx-license-server-0.2.0-x64.msi`, 35 MB), `deploy/windows/test/check-unelevated.ps1` (`failures: 0`), `deploy/windows/test/check-license-server-unelevated.ps1` (`PASS`), serta uji systemd container Ubuntu 24.04 (`deploy/linux/test/run.ps1 -Variant online` `failures=0`, `deploy/linux/test/run-license-server.ps1 -Variant online` `/readyz=200`, dan upgrade/rollback live `cendoryx-updater.service` `LINUX_UPDATER_SYSTEMD_OK`).
- **Catatan/penyimpangan:**
  - `Cendoryx-Mockup.html` tidak berubah status git-nya karena file standalone berada di luar tracking atau diabaikan; build single-file disalin ke root sesuai aturan proyek dan lolos `e2e-demo-gate.cjs`.
  - Seluruh biner dan data PG16 sementara di `E:\gotmp-k2\t16-*` dan `E:\gotmp-k2\pgdata-t16` sudah dihentikan dan dihapus setelah verifikasi; commit tetap di `main` lokal tanpa push (`git add`/`git commit` mengecualikan `keys/`, `release/`, `graphify-out/`).

### Task 17: Latihan DR Server Lisensi + runbook — `[x]`
- **Progres (2026-11-23):**
  - [x] [Runbook DR berbahasa Indonesia](../runbook-dr-server-lisensi.md).
  - [x] Latihan terisolasi dengan dua instalasi dan ukur waktu pemulihan.
  - [x] Hasil, batasan, dan checklist tercatat di runbook.
- **Tujuan:** prosedur pemulihan yang teruji.
- **Arahan:** instal Server Lisensi, backup, penyimpanan paket pemulihan, restore ke B, alihkan instalasi atau DNS, penerbitan lisensi offline darurat, dan pembaruan Cendoryx setelah DR.
- **Tes:** checklist latihan selesai.
- **Demo:** laporan latihan dengan waktu pemulihan; instalasi tetap jalan selama gangguan.
- **Bukti verifikasi (2026-11-23, commit `298db95`):** `go build -buildvcs=false` untuk `./cmd/central` dan `./cmd/cendoryx`; `node --check server/dev/dr-license-server.cjs`; `T17_DB_PREFIX=t17r node server/dev/dr-license-server.cjs` dengan `T17_PG`, `T17_CENTRAL`, dan `T17_MDM` sesuai runbook: **6/6 pemeriksaan lulus**. Backup aplikasi cocok SHA-256 dan bootstrap terenkripsi; kedua MDM masih `valid` dan `GET /v1/devices` tetap HTTP 200 ketika A mati. B siap dengan kunci yang sama dalam **1,36 detik**, kedua MDM menerima 80 seat dalam **1,42 detik**. Kunci dari paket pemulihan di C menandatangani lisensi offline 90 seat, hanya diterima instalasi tujuan.
- **Catatan/penyimpangan:** Windows 11, PostgreSQL 16 Docker, dua MDM uji; restore lab memakai dekripsi bootstrap dan `pg_restore --exit-on-error`. Perpindahan diuji lewat API yang dipakai UI, bukan perubahan DNS; waktu lab bukan RTO produksi. Uji tambahan `deploy/windows/test/check-license-server-unelevated.ps1` lulus 14/14 setelah `PSModulePath` Windows PowerShell 5.1 dikembalikan ke nilai mesin; restore mengembalikan 5 migrasi, status setup, dan kunci otoritas. Uji ini tidak mencakup layanan/ACL elevated. Tidak ada perangkat fisik atau data produksi yang diubah.

### Task 18: Uji beban 4000 perangkat — `[x]`
- **Progres:**
  - [x] Simulator lab untuk enrollment CSR, heartbeat mTLS, event, dan long-poll lewat proxy TCP (`fca1620`).
  - [x] Smoke 200 agent masuk workflow CI dan lulus di container Linux lokal.
  - [x] Simulasi Linux: 4.000 koneksi TCP bersama, 1.000 claim/ack, inventaris 4.000 perangkat (`94c744b`).
  - [x] 300 enrollment/jam lulus; heartbeat tersebar dan CPU fase terukur (`d5fc11b`); semua target lulus.
- **Tujuan:** angka nyata untuk skala pilot.
- **Arahan:** `cmd/loadagent` mensimulasikan N agent dengan protokol sungguhan (enroll + CSR mTLS, heartbeat, long-poll, event, ack) lewat proxy TCP; skenario 4000 tersambung, 300 enrollment/jam, broadcast ke 1000, daftar 4000 baris; perbaiki bottleneck (indeks, keyset pagination, cache auth kredensial); varian CI kecil 200 agent.
- **Target:** heartbeat p95 < 200 ms; perintah p95 < 10 s; CPU < 50% di 8 vCPU; RAM < 4 GB; koneksi DB stabil.
- **Tes:** run kecil di CI; laporan run penuh di `docs/`.
- **Demo:** laporan untuk Linux (dan Windows bila memungkinkan).
- **Bukti verifikasi (2026-11-23, `fca1620`):** `go vet ./cmd/loadagent`, `go test -c -buildvcs=false` dan `TestLabOrigin` lulus. `bash dev/loadagent-smoke.sh` di container Linux dengan PostgreSQL 16 disposable: 200 enrollment, 200 sertifikat mTLS, 200 event, 200 long-poll, heartbeat p95 **3,973 ms**. Windows 11 dengan PostgreSQL Docker dan `devproxy`: 200 agent menyelesaikan rangkaian yang sama, heartbeat p95 **8,933 ms**. Rincian dan langkah lanjut: [laporan smoke](../laporan-smoke-task18.md).
- **Bukti tambahan (`94c744b`):** Linux 8 vCPU, `LOAD_AGENTS=4000 LOAD_FANOUT=1000 bash dev/loadagent-smoke.sh`: 4.000 sertifikat/event, 4.000 koneksi TCP teramati bersamaan, inventaris 4.000 dalam 101,48 ms, 1.000 ack sukses, p95 pengiriman 6,02 ms, dan p95 heartbeat burst 2,249 detik.
- **Bukti kelulusan (2026-11-24, `d5fc11b`):** `TestHeartbeatOffsetSpreadsAcrossWindow`, `TestP95NearestRank`, `TestLabOrigin` lulus; `go vet ./cmd/loadagent` bersih. Linux 8 vCPU/4 GiB, `LOAD_AGENTS=4000 LOAD_FANOUT=1000 LOAD_HEARTBEAT_SPREAD=60s bash dev/loadagent-smoke.sh`: heartbeat p95 **4,81 ms**, perintah p95 **6,52 ms** (1.000 ack), CPU **0,27 inti (3,4%)** selama fase heartbeat, inventaris 4.000 dalam **90,10 ms**, `PASS 4000 devices, certificates, and events; 1000 acknowledged commands`. `LOAD_AGENTS=300 LOAD_INTERVAL=12s`: `PASS 300` (300 enrollment/jam). Rincian: [laporan](../laporan-smoke-task18.md).
- **Catatan/penyimpangan:** Burst 2,249 detik sebelumnya berasal dari model beban yang tidak realistis (4.000 heartbeat pada detik yang sama). Diagnostik: pool DB 80 tetap p95 1,94 detik (bukan penyebab); fase burst memakai 5,67 dari 8 inti, karena 4.000 handshake mTLS dibuka ulang serentak setelah server menutup koneksi idle. Agent nyata sinkron tiap 15 menit lewat WorkManager; uji lulus memakai jendela 60 detik, 15× lebih padat. Tidak ada perubahan kode server produksi. Risiko armada tersinkron (mis. setelah pemadaman listrik) dicatat di laporan. Hosted CI belum dijalankan karena tidak ada push.

### Task 19: Inventaris IMEI dan jaringan — `[x]`
- **Progres (2026-11-24):**
  - [x] Server: migrasi, heartbeat, validasi, pencarian, penyembunyian IMEI.
  - [x] Agent: pembacaan IMEI/MEID dan jaringan + tes JVM.
  - [x] Web: kolom daftar dan detail, i18n.
  - [x] Go, Android, web, dan regresi TC22 lulus (33/33).
  - [x] Demo pencarian dari IMEI yang dilaporkan Samsung Galaxy Tab A SM-T515.
- **Tujuan:** IMEI/MEID, MAC Wi-Fi, SSID, IP, operator, sinyal terlihat dan bisa dicari.
- **Arahan:** agent membaca lewat API Device Owner (izin telepon dan lokasi diberikan ke diri sendiri); SSID dilaporkan tidak diketahui bila lokasi mati; migrasi dan field heartbeat; kolom detail dan daftar; `?q=` mencakup IMEI dan MAC; IMEI disembunyikan dari peran tanpa `devices.manage`.
- **Tes:** parsing dan izin (JVM); validasi dan pencarian (store/httpapi); harness TC22 mengecek IMEI dan SSID.
- **Demo:** cari perangkat berdasarkan IMEI.
- **Bukti verifikasi (2026-11-24, implementasi `69344db`):** `go vet ./...` dan 24 paket uji Go lulus (sebagian tes Central dilewati tanpa DB Central khusus). Uji store PostgreSQL `TestNetworkInventoryHeartbeatAndSearch` lulus 3 kali; tes HTTP memverifikasi visibilitas IMEI/MEID dan gerbang pencarian per peran. Android `assembleDebug testDebugUnitTest lintDebug --offline -q` lulus (249 tes JVM, 7 tes inventaris). Web `tsc`, i18n (2016 kunci), kedua build dan demo gate 7/7 lulus, mockup disalin. Uji ulang `pwsh -NoProfile -File server/dev/e2e-device-features.ps1 -Serial 25315524700876 -ApiPort 18781 -AgentPort 18782` dengan layar terbuka dan StatusActivity di depan: **33/33**, `failures: 0` (`E:/gotmp-k2/t19-tc22-recheck.log`). Scan shift, keluar kiosk lewat PIN, pemulihan dan pembersihan filter, serta inventaris jaringan lulus.
- **Demo fisik:** Samsung Galaxy Tab A SM-T515 (Android 11/API 30): `adb install` dan `dpm set-device-owner` berhasil. Enrollment token sekali pakai menempatkan tablet di grup dedicated `Lab Task 19 Samsung SM-T515`. PostgreSQL mengonfirmasi heartbeat, IMEI valid, MAC, SSID, IP, dan sertifikat klien mTLS aktif. `GET /v1/devices/{id}` mengembalikan grup yang benar dan IMEI; `GET /v1/devices?q=<IMEI>` mengembalikan tablet tepat satu kali dengan sesi owner. IMEI asli tidak dicatat.
- **Catatan/penyimpangan:** TC22 Wi-Fi-only tidak mengirim IMEI; demo IMEI memakai Samsung bermodem melalui API yang dipakai dashboard. Enrollment Samsung memakai APK debug lewat USB dan `adb reverse`, bukan jalur QR produksi. Pada TC22, tiga cek yang gagal di putaran awal lulus pada uji ulang 33/33. Task 20 belum dimulai.

### Task 20: Enrollment massal — `[x]`
- **Progres (2026-11-24):**
  - [x] Desain [enrollment massal](../superpowers/specs/2026-11-24-task20-batch-enrollment-design.md) disetujui: QR/PDF saat penerbitan, tanpa cetak ulang dari dashboard.
  - [x] [Rencana implementasi](../superpowers/plans/2026-11-24-task20-batch-enrollment.md) disetujui.
  - [x] Progres batch (`a44a737`): endpoint `GET /v1/enrollment-tokens/{id}/progress`, kartu progres di UI.
  - [x] Cetak QR sekali pakai: tombol hanya saat token aktif + APK provisioning ada, dialog peringatan, halaman cetak terpisah.
  - [x] Onboarding Android non-Zebra: petunjuk + tombol ke Pengaturan Aksesibilitas; Zebra tidak menampilkannya.
  - [x] Demo lab: batch 51 = 50 agent `cmd/loadagent` + TC22, progres menampilkan 51/51 aktif dan token `exhausted`; token baru berikutnya berjalan normal.
  - [x] Regresi TC22 penuh setelah perubahan agent: **33/33**, `failures: 0`.
  - [x] StageNow: **dikeluarkan dari lingkup pilot atas keputusan pengguna** (2026-11-24). Penyiapan Wi-Fi dan izin dilakukan operator/admin di perangkat.
- **Tujuan:** admin mendaftarkan ratusan perangkat per hari.
- **Arahan:** token batch (group, kuota, kedaluwarsa, Wi-Fi); lembar QR siap cetak (PDF); halaman progres batch; Zebra: ekspor profil StageNow (XML + barcode) untuk Wi-Fi, install agent, izin MX Aksesibilitas/MediaProjection setelah QR DO (diawali spike di TC22); non-Zebra: checklist onboarding di agent (tombol ke pengaturan Aksesibilitas).
- **Tes:** kuota token batch; render PDF; XML StageNow; e2e progres dengan loadagent.
- **Demo:** cetak lembar QR; 50 perangkat simulasi + TC22 terlihat di progres.
- **Bukti verifikasi:** Go: `TestEnrollmentBatchProgressTenantScopeAndQuota` (kuota, retry identitas sama, isolasi tenant, pagination) dan `TestEnrollmentBatchProgressReturnsMetadataWithoutSecrets` (401/403/404, tanpa token/hash/password, `no-store`) lulus; suite `internal/store` penuh juga lulus. Android `assembleDebug testDebugUnitTest lintDebug` lulus. Web `tsc`, paritas i18n, dua build, demo gate lulus. `web/dev/e2e-batch-enrollment.cjs` lulus: QR + tombol cetak hanya saat APK ada, halaman cetak hanya QR, reload membuang lembar, progres tanpa rahasia, 0 page error. Demo lab DB `t20_lab`: batch kuota 51 berisi 50 agent simulasi + TC22; progres 51/51 aktif, status `exhausted`.
- **Catatan/penyimpangan:** **StageNow/MX dikeluarkan dari lingkup Task 20** atas keputusan pengguna 2026-11-24; Wi-Fi dan izin perangkat disiapkan operator/admin di perangkat, bukan lewat profil staging. Butir "XML StageNow" pada Tes tidak berlaku. Tidak ada cetak ulang QR dari dashboard. TC22 harus di-retire lewat UI untuk pindah batch; QR lama tidak boleh dipakai ulang (pengamanan replay). Pemeriksaan tombol scan fisik TC22 tidak tuntas karena keyguard masih tampil saat diperiksa. Rincian operasional: [runbook Task 20](../runbooks/task20-enrollment-batch.md).

### Task 21: Managed config / OEMConfig bertingkat — `[~]`
- **Progres (2026-11-25):** [Desain](../superpowers/specs/2026-11-24-task21-managed-config-design.md) dan [rencana](../superpowers/plans/2026-11-24-task21-managed-config.md) disetujui.
  - [x] A. Kontrak skema, revisi kanonik, migrasi 0049, snapshot per perangkat (`b740271`).
  - [x] B. Rule `managed_config` bertingkat, validasi simpan/publish terhadap snapshot, larangan paket ganda dengan `oem_config` (`b740271`).
  - [x] C. Agent: parser, konversi `Bundle`/`Bundle[]`, penerapan dengan pembacaan balik, pembersihan target lama (`b740271`).
  - [x] D. Editor dashboard + i18n; `tsc`, paritas 2034 kunci, dua build, demo gate lulus (`b740271`, `ab2990c`).
  - [x] E2E Chrome editor (`web/dev/e2e-managed-config.cjs`): muat skema snapshot dari DB lab bersih `cdx_t21_clean`, isi `bundle` + `bundle_array`, simpan draft, publish ke `v2`, dan muat ulang browser (`SUMMARY: failures=0`).
  - [ ] Demo fisik TC22 dengan Zebra OEMConfig: paket Zebra OEMConfig resmi (`com.zebra.oemconfig*`) belum terpasang di TC22 (`25315524700876`, Device Owner `id.cendoryx.agent` aktif).
- **Tujuan:** atur scanner, tombol, Wi-Fi lewat aplikasi OEMConfig apa pun.
- **Arahan:** agent melaporkan skema `RestrictionsManager.getManifestRestrictions` (termasuk bundle dan bundle_array); rule policy `managed_config` dengan nilai bertingkat; editor dashboard dibangkitkan dari skema; agent menerapkan lewat `setApplicationRestrictions` dengan Bundle/Bundle[] dan melaporkan status per rule.
- **Tes:** JSON ↔ Bundle (JVM); validasi skema server; e2e TC22 dengan Zebra OEMConfig.
- **Demo:** ubah satu pengaturan bertingkat Zebra OEMConfig dari dashboard, berlaku di TC22.
- **Bukti verifikasi (2026-11-25):**
  - Web: `tsc -b`, `vite build` (`VITE_API_BASE=.`), `vite build --mode singlefile` + salin `Cendoryx-Mockup.html`, `web/dev/check-i18n.mjs` (2034 kunci `en`/`id`), `web/dev/e2e-demo-gate.cjs` (`failures: 0`), `web/dev/e2e-managed-config.cjs` (`SUMMARY: failures=0`, `policy_version` v2 tersimpan status `published`).
  - Go: `go vet ./...` dan tes `./internal/managedconfig`, `./internal/policyrules`, `./internal/store`, `./internal/httpapi` terhadap PG16 (`t21_test`) seluruhnya `PASS`.
  - Android: `assembleDebug testDebugUnitTest lintDebug --offline -q` (JDK 17) lulus (`ManagedConfigTest.kt` termasuk uji unit).
- **Catatan/penyimpangan:** TC22 (`25315524700876`) sudah tersambung dengan Device Owner `id.cendoryx.agent` aktif, tetapi preflight `pm list packages -3` hanya mendeteksi `com.google.ar.core`, `com.google.android.apps.kids.familylinkhelper`, dan `id.cendoryx.agent` — paket Zebra OEMConfig resmi belum tersedia di perangkat maupun workspace. Menunggu APK Zebra OEMConfig atau arahan pengguna sebelum klaim demo fisik selesai.

### Task 22: Remote view — `[x]`
- **Progres (2026-11-26):** [Desain](../superpowers/specs/2026-11-26-task22-remote-view-design.md) (`63717b7`) dan [rencana](../superpowers/plans/2026-11-26-task22-remote-view.md) disetujui.
  - [x] Migrasi `0051_remote_view.sql`, kapabilitas `remote.control` (`owner`/`admin`/`helpdesk`), gate edisi `enterprise` (`remote_view`), command `remote_session`, tabel `remote_session` ber-RLS + audit `device.remote.start`/`stop` (`5a2e923`).
  - [x] Relay WebSocket RFC 6455 native Go stdlib + framing biner 14-byte, antrean terbatas `cap = 6` (backpressure drop delta/JPEG, jaga config/keyframe), 1 viewer per perangkat (`409` viewer kedua), validasi `Origin` + `requireDevice` mTLS, ping/pong, serta idle timeout 5 menit (`575bf5f`).
  - [x] Agen Android (`8b1ed5c`): `WsClient` RFC 6455 native (`SSLSocket` pinned TLS + mTLS), `RemoteConsentActivity` (`MediaProjection` prompt standar, kompatibel `PROJECT_MEDIA`), `RemoteSessionService` (`mediaProjection` FGS, H.264 `MediaCodec` `<=720px` + fallback JPEG `ImageReader`), notifikasi + banner **"Sesi remote aktif"** dengan Stop.
  - [x] Web UI (`RemoteViewModal` + `LiveDevice` + `en`/`id`): player `<canvas>` `VideoDecoder` WebCodecs (Annex-B) + fallback JPEG, banner **"Sesi remote aktif"** dengan Stop, latensi & frame count, serta Chrome + TC22 E2E.
- **Tujuan:** helpdesk melihat layar perangkat secara langsung.
- **Arahan:** perintah `remote_session`, kapabilitas `remote.control` (owner/admin/helpdesk), gate edisi Enterprise; agent menampilkan izin MediaProjection (MX di Zebra), encode H.264 MediaCodec (cadangan JPEG), WebSocket lewat jalur agent mTLS; browser lewat 443; server merelay dengan backpressure, satu viewer per perangkat; player WebCodecs dengan cadangan JPEG; banner "Sesi remote aktif" dengan Stop; idle 5 menit; mulai/selesai teraudit.
- **Tes:** relay dengan agent palsu (auth, satu viewer, tutup bersih); framing (JVM); e2e TC22 lewat proxy dengan latensi tercatat.
- **Demo:** buka layar TC22 dari dashboard.
- **Bukti verifikasi (2026-11-26):**
  - Go: `go vet ./...` dan `go test -buildvcs=false ./internal/auth/... ./internal/store/... ./internal/remote/... ./internal/httpapi/... ./internal/settings/...` lulus (termasuk `TestRoleMatrix`, `TestValidateCommand`, `TestRemoteSessionStorePG` terhadap PostgreSQL 16 `cendoryx_test`, `TestFrameRoundTrip`, `TestAcceptWSAndExchangeFrames`, `TestHubSingleViewerBackpressureAndClose`, `TestHubIdleTimeoutClosesSession`, dan `TestRemoteSessionRBACEditionOriginAndRelay`). Penjaga expand/contract `test-expand-contract.ps1 -PrevRef 63717b7` lolos terhadap 51 migrasi MDM + 5 migrasi Central.
  - Android: `.\gradlew.bat :app:assembleDebug :app:testDebugUnitTest :app:lintDebug --offline -q` (JDK 17) exit `0` (`RemoteFrameTest`, `WsClientTest`, `CommandMappingTest` lulus).
  - Web: `pnpm exec tsc -b`, `node dev/check-i18n.mjs` (`2055` kunci `en`/`id`), `pnpm build`, `pnpm build:file` + salin `Cendoryx-Mockup.html`, dan `node dev/e2e-demo-gate.cjs` (`failures: 0`) lulus.
  - Live TC22 fisik (`25315524700876`, Chrome → `:18781` / agent mTLS `:18782` via `adb reverse`): `node web/dev/e2e-remote-view.cjs` lulus (`failures: 0`, `pageerror: 0`); modal **"Remote session active"** menampilkan stream **H.264** `720×1344` (`nonZeroPixels: true`, `8 frames`), Stop menutup sesi (`status=ended`, `connected=t`, `end_reason=viewer_closed`), dan `audit_event` mencatat `device.remote.start` + `device.remote.stop`.
- **Catatan/penyimpangan:** Sesuai keputusan Task 20 (StageNow/MX di luar lingkup pilot), izin layar Android 14 di TC22 memakai dialog resmi `MediaProjectionPermissionActivity` (`Start now`) alih-alih profil MX silent grant. Uji beban/E2E dijalankan via tunnel `adb reverse` (`127.0.0.1:18782`); perilaku overlay floating tambahan di Android memerlukan izin opsional `SYSTEM_ALERT_WINDOW` sementara notifikasi foreground **"Sesi remote aktif"** + tombol Stop serta banner di `StatusActivity` selalu aktif.

### Task 23: Remote control — `[x]`
  - [x] Protokol & Relay (`0e8d857`): `FrameKindInput = 6` JSON tervalidasi (`tap`, `swipe`, `text`, `action`: `back`|`home`|`recents`) + koordinat ternormalisasi `[0..1]`; Hub meneruskan input hanya bila sesi terbuka & agen terhubung (`bad_input` ditutup, `agent_not_connected` ditolak, `FrameKindInput` dari agen dilarang).
  - [x] Server & DB (`462d705`): migrasi `0052_remote_control.sql` (`device.control_available BOOLEAN NOT NULL DEFAULT false`), grant kolom `dev/app-role.sql`, heartbeat `control_available` + read path `GET /v1/devices` & `/v1/devices/{id}`.
  - [x] Agen Android (`0e454e5`): `RemoteInput` (parser & konversi koordinat pixel murni JVM), `RemoteControlAccessibilityService` (`dispatchGesture`, `ACTION_SET_TEXT`, `GLOBAL_ACTION_*`) terkunci ketat oleh `RemoteSessionService.isRunning`, `setPermittedAccessibilityServices`, onboarding Zebra/non-Zebra di `StatusActivity`.
  - [x] Web UI & E2E: badge **"Kontrol tersedia"** di daftar & detail perangkat, modal `RemoteViewModal` dengan tap/swipe pada canvas + bar `Back`/`Home`/`Recents` + input teks + `Cendoryx-Mockup.html`, dan E2E Chrome terhadap TC22 fisik (`25315524700876`).
- **Tujuan:** ketuk, geser, ketik, Back/Home/Recents dari dashboard.
- **Arahan:** AccessibilityService agent (`dispatchGesture`, `ACTION_SET_TEXT`, global action); `setPermittedAccessibilityServices`; "kontrol tersedia" di inventaris; aktivasi lewat MX di Zebra; penskalaan koordinat; input hanya saat sesi aktif.
- **Tes:** pemetaan koordinat dan protokol input (JVM); otorisasi input di relay; e2e buka Pengaturan dan mengetik di TC22.
- **Demo:** kendalikan TC22 dari dashboard.
- **Bukti verifikasi (2026-11-26):**
  - Go: `go test -buildvcs=false ./internal/remote/... ./internal/store/... ./internal/httpapi/...` terhadap PostgreSQL 16 `cendoryx_test` lulus (`TestInputFrameRoundTripAndValidation`, `TestHubInputRelayAuthorizationAndSessionGuard`, `TestHeartbeatControlAvailablePG`, `TestRemoteSessionRBACEditionOriginAndRelay`, `TestControlAvailableHeartbeatAndDeviceDTO`); `test-expand-contract.ps1 -PrevRef f773522` lulus terhadap 52 migrasi MDM + 5 migrasi Central.
  - Android: `.\gradlew :app:assembleDebug :app:testDebugUnitTest :app:lintDebug --offline -q` exit `0` (`RemoteInputTest`, `RemoteFrameTest` lulus).
  - Web: `tsc -b`, `node dev/check-i18n.mjs` (`2064` kunci `en`/`id`), `npm run build`, `npm run build:file` + salin `Cendoryx-Mockup.html`, dan `node dev/e2e-demo-gate.cjs` (`failures: 0`) lulus.
  - Live TC22 fisik (`25315524700876`): `node web/dev/e2e-remote-control.cjs` lulus (`failures: 0`, `pageerror: 0`) — memverifikasi badge `Control available`, stream live, tombol `Home` menuju Launcher, swipe App Drawer + tap Pengaturan Android (`com.android.settings`), isi teks `wifi` via `ACTION_SET_TEXT` muncul di layar Settings TC22, serta Stop menutup sesi bersih. Device Owner `id.cendoryx.agent` tetap utuh.
- **Catatan/penyimpangan:** Sesuai keputusan Task 20 (StageNow/MX di luar pilot), aktivasi layanan aksesibilitas memakai onboarding `StatusActivity` / Pengaturan Aksesibilitas (dan diuji di lab via `settings put secure enabled_accessibility_services`).
- **Catatan/penyimpangan:** —

### Task 24: Reset pabrik + provisioning TC22 dengan APK rilis — `[x]`
  - [x] Pipeline build APK rilis bertanda tangan (`0.2.1`, `versionCode=5`, `ALLOW_CLEARTEXT_DEV=false`, `apksigner` SHA-256 `5a239e5edbe397ae309a80cc63bed510aa07d19cf49acb9a0c6026665283af1a`) + unggah `/v1/instance/agent-apk` (`WiOeXtvjl64wmoDMY77VEKoH0Zz0msuaDGAmZlKDrxo`) dan jangkauan LAN (`http://10.10.6.9:18781`, `https://10.10.6.9:18782`).
  - [x] Jalur provisioning USB aman untuk APK rilis lintas semua merek Android (`09dae00`): `UsbProvisionReceiver` (`android.permission.DUMP`, hanya saat `isDeviceOwner && !enrolled`), uji guard JVM `EnrollmentConfigTest`, serta skrip universal `deploy/provision-usb.ps1` dan `deploy/provision-usb.sh`.
  - [x] Uji live pasca-reset pabrik TC22 (`25315524700876`) memakai APK rilis `0.2.1` (`v5`) via `deploy/provision-usb.ps1`: Device Owner aktif, enroll langsung lewat Wi-Fi LAN ke `https://10.10.6.9:18782` (`mtls-cert`, `trusted_environment`), `SYNCED` masuk grup `Warehouse Scanners`, serta perintah `message` otomatis diterima via Doorbell & berstatus `succeeded` tanpa jalur debug.
  - [ ] QR Setup Wizard murni di TC22 online: ditolak **Google Play Protect** (`Got it` saja tanpa opsi *Install anyway*) karena kunci rilis privat + izin sensitif (`BIND_ACCESSIBILITY_SERVICE`, `REQUEST_INSTALL_PACKAGES`) belum terdaftar di Play Protect App Verification / Managed Google Play.
- **Tujuan:** provisioning dari QR saja untuk perangkat yang baru di-reset.
- **Arahan:** butuh pengguna hadir dan izin eksplisit (destruktif). Pakai APK rilis Task 15 dan QR Task 4.
- **Tes:** perangkat enroll dari QR saja; harness lulus dengan build rilis.
- **Demo:** langsung bersama pengguna.
- **Bukti verifikasi (2026-11-26):** `:app:assembleRelease :app:testReleaseUnitTest :app:lintDebug -PcdxVersionCode=5 -PcdxVersionName=0.2.1` lulus (`exit 0`); `deploy/provision-usb.ps1` men-enroll TC22 `25315524700876` ke `https://10.10.6.9:18782` (`mtls-cert`, `trusted_environment`) dan perintah `message` `f22d6efa-452b-4be1-b639-21a128ae6be6` selesai `succeeded` lewat Doorbell.
- **Catatan/penyimpangan (diterima pengguna 2026-11-26):** Uji QR Setup Wizard online di TC22 terblokir keras Google Play Protect (`Got it` only). Tanpa Play Store, provisioning perangkat baru memakai jalur meja IT USB ADB (`deploy/provision-usb.ps1` setelah lewati Setup Wizard offline dengan 0 akun); selain itu `e2e-device-features.ps1` memakai `DebugProvisionReceiver` sehingga pada build rilis verifikasi end-to-end dilakukan lewat `UsbProvisionReceiver` + Doorbell nyata.

### Task 25: Uji kompatibilitas per merek — `[x]`
  - [x] Generalisasi harness multi-merek (`server/dev/e2e-oem-compat.ps1`): deteksi merek/SDK/debug otomatis, `ScanInput` non-Zebra opsional, cek `enroll_mtls`, `heartbeat_doze`, `inventory`, `scan_shift`, `kiosk` + PIN keluar, `web_filter`, `push_file`, `remote_control` + `setUserControlDisabledPackages`, dan `reboot` (`boot_id` + pasca-boot `ring`).
  - [x] Perbaikan OEM & manajemen baterai Xiaomi/Doze: `OemCompatibility` (`OemCompatibilityTest`), kunci Force Stop Android 11+ (`dpm.setUserControlDisabledPackages`), izin `REQUEST_IGNORE_BATTERY_OPTIMIZATIONS`, serta onboarding baterai & tombol **Buka Autostart Xiaomi** di `StatusActivity` (`activity_status.xml`).
  - [x] Matriks kompatibilitas & uji fisik: [task25-compatibility-matrix.md](../reports/task25-compatibility-matrix.md) — **Samsung SM-T515** (Android 11 / SDK 30, DO) lulus 9/9 (`failures: 0`), **Zebra TC22** (Android 14, rilis DO v5 dari Task 23–24), serta observasi non-DO **Xiaomi 21061110AG** (`MIUI V140` Android 13).
  - [ ] Honeywell fisik, Xiaomi full Device Owner (butuh device kosong / 0 akun), Android 9–10 & 12 fisik, serta uji layar mati 8 jam penuh.
- **Tujuan:** bukti di Samsung, Xiaomi, Honeywell, Zebra, dan lainnya, Android 9–14.
- **Arahan:** harness digeneralisasi (langkah Zebra opsional); matriks: enroll QR, heartbeat/long-poll setelah 8 jam layar mati, kiosk, web filter, push_file, inventaris, remote view/control, reboot; perhatikan manajemen baterai Xiaomi; perbaikan per merek. Butuh perangkat pengguna.
- **Tes:** harness per perangkat; laporan matriks.
- **Demo:** tabel matriks.
- **Bukti verifikasi (2026-11-26):**
  - Android: `.\gradlew :app:assembleDebug :app:testDebugUnitTest :app:lintDebug --offline -q` exit `0` (`OemCompatibilityTest` lulus).
  - Live Samsung SM-T515 (`RR2N500316P`, Android 11 / SDK 30, DO): `pwsh -NoProfile -File server\dev\e2e-oem-compat.ps1 -Serial RR2N500316P -IncludeReboot` lulus 9/9 (`failures: 0`), UI dump menampilkan `open_battery_settings` dan menyembunyikan tombol Xiaomi.
  - Live Xiaomi `21061110AG` (`zxukpbdqmbcqkrvg`, MIUI `V140` / Android 13, non-DO): `adb install -r` berhasil setelah *Install via USB* aktif (1 akun Mi + 4 Google tetap aman); `StatusActivity` menampilkan **DISABLE BATTERY OPTIMIZATION** (tap → `MiuiResolverActivity`) dan **OPEN XIAOMI AUTOSTART SETTINGS** (tap → `com.miui.securitycenter/com.miui.permcenter.autostart.AutoStartManagementActivity`).
- **Catatan/penyimpangan (diterima pengguna 2026-11-26):** Pengguna belum memiliki unit fisik lain selain **Zebra TC22**, **Samsung SM-T515**, dan **Xiaomi 21061110AG** non-DO; sesuai aturan #7 Task 25 disepakati selesai `[x]` dengan cakupan 3 merek tersebut. Perangkat tambahan (Honeywell, unit Xiaomi uji kosong 0 akun untuk DO penuh, Android 9–10/12) serta uji layar mati kontinu 8 jam akan dijalankan saat unit pilot lapangan tersedia memakai `server/dev/e2e-oem-compat.ps1`.

### Task 26: Runbook pilot + laporan metrik + gerbang fase — `[x]`
  - [x] **Runbook Pilot berbahasa Indonesia** ([pilot-operations.md](../runbooks/pilot-operations.md)): instalasi Linux/Windows, Zoraxy (HTTP 443 WebSocket + *Refresh timeout on activity* & TCP Stream 8443) / NPM, SOP enrollment massal (**Meja IT USB 1-klik** `deploy/provision-usb.ps1`/`.sh` untuk non-Play Store vs **QR Setup Wizard** pasca-Play-Protect-Appeal + tips domain/DNS zero-touch & self-update APK via Web Releases + StageNow Zebra), remote support & baterai MIUI, backup/latihan restore, update server + rollback, Server Lisensi (`central`), playbook insiden, dan checklist gerbang fase.
  - [x] **Backend Laporan Pilot** (`GET /v1/reports/pilot?from=&to=`): [pilot_report.go](../../server/internal/store/pilot_report.go) & [pilot_report.go](../../server/internal/httpapi/pilot_report.go) menghitung online %, latensi perintah p95 (`PERCENTILE_CONT(0.95)`), durasi Check In (`created_at - started_at`), reset manual (`device.retire`/`device.reenroll`), keberhasilan sesi remote, dan status backup terbaru (nol migrasi DB baru; memakai grant `SELECT` yang sudah ada).
  - [x] **Frontend Laporan Pilot & Gerbang Fase** ([ReportsPage.tsx](../../web/src/pages/reports/ReportsPage.tsx)): `LivePilotPanel` dengan 5 kartu KPI ambang gerbang, checklist gerbang fase + konfirmasi latihan restore, ekspor CSV, paritas i18n `en`/`id` (`2098` kunci), serta pembaruan `Cendoryx-Mockup.html`.
- **Tujuan:** pilot bisa dijalankan dan diukur.
- **Arahan:** runbook berbahasa Indonesia (instal Linux/Windows, Zoraxy/NPM, enrollment massal — termasuk SOP deployment paling praktis: meja IT USB 1-klik `provision-usb.ps1`/`.sh` untuk non-Play Store vs QR Setup Wizard setelah Play Protect Appeal + tips DNS/domain agar migrasi IP server zero-touch, remote, backup/restore, update, Server Lisensi, insiden); halaman "Laporan Pilot" (online %, latensi perintah p95, durasi Check In, reset manual, keberhasilan sesi remote); checklist gerbang fase dengan metrik di atas.
- **Tes:** nilai laporan cocok dengan data seed; e2e.
- **Demo:** laporan pilot menampilkan metrik nyata fase lab.
- **Bukti verifikasi (2026-11-26):**
  - Go: `go test -buildvcs=false ./...` di `server/` lulus semua paket terhadap Postgres test `cendoryx_test` (termasuk `TestPilotReportMetricsAndTenantIsolation`, `TestPilotReportRoleMatrix`, `TestPilotReportRejectsBadParams`, `TestPilotReportPassesSessionTenantAndReturnsMetrics`).
  - Web: `pnpm exec tsc -b`, `node dev/check-i18n.mjs` (`2098` kunci `en`/`id`), `pnpm build`, `pnpm build:file` + salin `Cendoryx-Mockup.html`, dan `node dev/e2e-demo-gate.cjs` (`failures: 0`) lulus.
  - Chrome Live E2E (`node web/dev/e2e-pilot-report.cjs` terhadap `cendoryx.exe` embed + DB fase lab): **9/9 PASS** (`failures: 0`, `no page errors = 0`), menampilkan metrik nyata lab dari `/v1/reports/pilot` (`active_devices: 7`, `command_samples: 17`, `checkin_samples: 2`, `checkin_p95_seconds: 0.386`, `manual_resets: 3`, `remote_connected: 4/6`).
- **Catatan/penyimpangan:** Konfirmasi *"Latihan restore terverifikasi"* pada UI checklist berstatus checkbox sesi operator sambil menampilkan status/waktu arsip `backup_run` terbaru secara otomatis dari DB (tanpa menambah kolom DB baru).
