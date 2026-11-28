# Desain perbaikan temuan audit keamanan (run-1)

## Tujuan

Menangani 18 item audit `e25318a` (9 berstatus `confirmed` pada tahap validasi kandidat, 9 berstatus `needs_validation`) tanpa mengubah alamat bind atau pemetaan port: **semua bind `0.0.0.0` dipertahankan**, termasuk publish port perangkat `:8443`, dan firewall Windows tidak diubah. Untuk item `needs_validation`, validasi kondisi instalasi atau perangkat yang relevan sebelum memutuskan perubahan, dan catat hasilnya. Ruang lingkup mencakup server, klien dashboard, installer, agen Android/Windows, dan CI. Tidak termasuk:

- temuan firewall Windows `local-subnet-dashboard-exposure` (memperkecil jangkauan LAN — keputusan terpisah),
- perubahan pada instalasi produksi atau klaim bahwa semua item sudah terverifikasi akhir,
- temuan rejected `signOut` (bukan pelanggaran trust boundary),
- refactor, redesign UI, upgrade dependency.

## Batasan

- Baseline audit `e25318a`. Status `confirmed` bukan pengganti review akhir; sebagian record masih menunggu Phase 5.
- Bind `0.0.0.0` tidak disentuh. Kebocoran management-plane di port perangkat ditutup dengan **menyaring rute**, bukan dengan mempersempit bind.
- Tidak ada abstraksi baru: setiap perbaikan memakai helper, tipe, atau pola yang sudah ada di repo.
- Setiap perbaikan meninggalkan satu test yang gagal bila logikanya rusak. Test Android memakai JDK 17 + Android SDK; test Go memakai `go test` dengan DB uji terisolasi bila menyentuh SQL.

## Pendekatan

- **A — bertahap per gelombang (dipilih).** Empat gelombang: auth & session, parsing & deployment, ketahanan agen & kepercayaan host, lalu CI/pelaporan/limiter. Tiap gelombang bisa diuji dan di-merge sendiri; gelombang 1 memberi nilai keamanan tertinggi per baris diff.
- **B — hanya 9 confirmed.** Diff lebih kecil, tetapi membiarkan 9 pertahanan berbiaya rendah (ledger-sebelum-eksekusi, predikat tenant, redaksi log, pin ref workflow).
- **C — semua 19 termasuk firewall Windows.** Bertentangan dengan batasan di atas.

## Gelombang 1 — Auth dan session

1. **`POST /v1/auth/2fa/confirm` wajib password.** Pakai `verifyOwnPassword` seperti pada `begin` dan `disable`; tidak perlu penyimpanan pending-secret baru. Perbarui klien dashboard dan tes API/UI dalam perubahan yang sama. File: `server/internal/httpapi/account_security.go`, `account_security_test.go`, dan pemanggil di `web/`.
2. **Stream remote-control mengikuti pencabutan session.** Teruskan callback otorisasi dari `httpapi` saat viewer terhubung. Callback memeriksa session, akun aktif, tenant, dan kapabilitas remote saat ini. Relay menutup viewer bila pemeriksaan gagal atau timeout. Tetapkan batas waktu pencabutan yang eksplisit dan uji bahwa aliran gambar serta input berhenti setelah batas itu. File: `server/internal/remote/hub.go`, `server/internal/httpapi/remote.go`, `remote_test.go`.
3. **License server: bukti segar sebelum mengubah postur 2FA.** Verifikasi password aktor, bukan target. Pada jalur self dengan faktor aktif, wajibkan kode TOTP saat ini terpisah dari kode faktor baru. Cabut session target setelah perubahan dan pertahankan kapabilitas owner-or-self. Perbarui `server/internal/licenseserver/releases.go`, `ui/app.js`, `ui/index.html` dan tes; alur self meminta login ulang setelah session dicabut.

## Gelombang 2 — Parsing dan deployment

4. **Batasi kerja parser APK.** Validasi offset terhadap region string-data dan terapkan anggaran kumulatif sebelum alokasi/dekode. Uji batas anggaran dan APK valid; jangan menambah syarat urutan offset tanpa dasar format. File: `server/internal/apkinfo/apkinfo.go` + tes. Selesaikan sebelum tugas 5.
5. **Identitas katalog berasal dari manifest APK.** Pertahankan form/API lama dengan validasi ketat untuk metadata yang dikirim dan pesan mismatch yang jelas. Cadangkan package agen untuk kanal penerbitan agen yang berwenang; tidak ada pengecualian di katalog generik untuk build lama dengan package yang sama. Periksa rilis yang sudah ada dan siapkan pemulihan operator jika metadata lama memblokir update. File: `server/internal/httpapi/apps.go`, `apps_test.go`, dan UI katalog bila perlu.
6. **Pisahkan rute perangkat dari dashboard.** Pertahankan bind/publish `0.0.0.0:8443` dan TLS. Daftarkan rute perangkat saja, termasuk download APK provisioning di path persisnya jika dipakai, serta `/healthz`. `/readyz` tetap pada jalur dashboard/operasional; perbarui runbook yang memeriksa kesiapan lewat `8443`. Uji enrollment/QR, heartbeat, renewal, download, WebSocket, dan penolakan rute dashboard pada port perangkat. File: `server/cmd/cendoryx/main.go`, `server/internal/httpapi/`, dan runbook.
7. **Cookie Secure pada instalasi dashboard HTTPS.** Sediakan opsi HTTPS eksplisit di installer Linux/Windows untuk instalasi baru dan upgrade; IP proxy saja tidak membuktikan HTTPS. Pertahankan konfigurasi operator saat upgrade. Pada jalur HTTPS, pastikan proxy menimpa header skema dari klien dan backend tidak mempercayainya dari peer sembarang. Pertahankan LAN HTTP yang disengaja sebagai mode kompatibilitas dengan risiko jelas; cookie Secure bukan pengganti TLS. Uji login HTTPS dan alur setup lama. Firewall tetap.
8. **Data demo hanya di dashboard loopback.** Pakai pemisahan rute tugas 6 agar API demo tidak pernah terdaftar di listener perangkat, termasuk saat managed PKI aktif. Pertahankan guard loopback dashboard demo dan semua pengaturan bind; uji kombinasi demo + managed PKI dan jalur demo lama.
9. **TLS file-mode dengan device client CA mewajibkan mTLS secara default.** Pertahankan opt-out `CENDORYX_AGENT_REQUIRE_MTLS=0` untuk migrasi yang disengaja, dokumentasikan, dan uji kedua mode. Sebelum upgrade, inventarisasi perangkat bearer-only dan verifikasi kesiapan sertifikat. File: `server/internal/config/config.go`, `config_test.go`.

## Gelombang 3 — Ketahanan agen dan kepercayaan host

10. **Pemulihan perintah setelah restart.** Persist status `started` sebagai status lokal sebelum efek yang tidak aman diulang; jangan kirim `started` sebagai ACK. Jika penulisan gagal, jangan eksekusi. Setelah restart, verifikasi hasil bila bisa; jika hasil tidak diketahui dan pengulangan tidak aman, laporkan kegagalan dengan alasan yang jelas, bukan sukses palsu. Uji persistensi `started`, kegagalan commit, dan pemulihan. File: `SyncEngine.kt`, `AckLedger.kt`, `AgentStore.kt`, `AgentSync.kt`.
11. **Wipe punya status pemulihan durabel.** Pisahkan penerimaan wipe dari keberhasilan reset. Persist intent sebelum ACK penerimaan, lalu lanjutkan hanya intent yang masih sah dan terikat ke enrollment yang sama. Uji restart pada tiap transisi pakai executor palsu; jangan menjanjikan eksekusi tepat sekali atau bukti sukses dari perangkat yang sudah terhapus.
12. **WSS memverifikasi nama host.** Transport WebSocket mengaktifkan endpoint identification (`HTTPS`) pada `SSLParameters`, atau memverifikasi host + EKU di dalam trust manager, sehingga pin tidak lagi berdiri sendiri. File: `core/WsClient.kt`, `core/PinnedTrust.kt` + test.
13. **Batasi pengirim event scan.** Inventarisasi integrasi scanner OEM sebelum mengganti receiver. Gunakan receiver non-exported untuk sumber internal; untuk sumber lintas aplikasi, gunakan kanal OEM yang dapat mengautentikasi pengirim, atau minta konfirmasi pengguna sebelum event yang tidak terautentikasi mengubah status shift. Jangan anggap nama paket di payload sebagai identitas. Uji scanner yang didukung dan event dari aplikasi yang tidak dipercaya. File: `ui/StatusActivity.kt` dan integrasi scanner terkait.
14. **State file Windows divalidasi.** Direktori ProgramData diberi ACL saat dibuat (bukan hanya tepat sebelum menulis file sementara), dan pembacaan memvalidasi scheme serta kepemilikan nilai yang tersimpan. File: `agent-windows/platform_windows.go`, `state.go`, `transport.go` + test.

## Gelombang 4 — CI, pelaporan, limiter, log

15. **`release.yml` memaku ref dan memvalidasi input.** Job penandatanganan mengambil ref dari allowlist (tag rilis) alih-alih ref dispatch bebas, input free-text diteruskan lewat `env` dan bukan interpolasi shell langsung, dan ada gerbang environment. File: `.github/workflows/release.yml`.
16. **Pisahkan status backup instalasi dari laporan tenant.** `backup_run` tidak punya kolom tenant. Usulan: pertahankan akses laporan pilot bagi role tenant, hilangkan dua field backup dari respons tenant, dan gunakan jalur instance-admin yang sudah tersedia untuk status backup. UI menampilkan status tidak tersedia bila tidak berwenang, bukan lulus. Uji role matrix dan regresi UI.
17. **Hapus setup code dari log.** Log startup hanya menunjukkan lokasi file yang aksesnya terbatas. Periksa jalur dashboard dan license server, termasuk installer dan tes yang masih mengandalkan log. Pastikan setup baru dan upgrade tetap punya kanal pengambilan kode yang terdokumentasi.
18. **Validasi konfigurasi rate limiting per klien.** Selaraskan ADR, README, dan contoh konfigurasi berdasarkan topologi proxy yang benar-benar dipakai. Jangan aktifkan trust global secara default. Jika staging masih menunjukkan pemakaian satu bucket untuk klien berbeda, koreksi konfigurasi proxy tepercaya dan pastikan header dari peer tidak tepercaya diabaikan. Dokumentasi saja bukan bukti masalah selesai.

## Urutan dan verifikasi

Kerjakan berurutan per gelombang; jangan gabungkan gelombang dalam satu PR. Gelombang 2 tugas 4 wajib mendahului tugas 5. Verifikasi:

- Go: `go test ./internal/... -count=1` dari `server/`, ditambah `-run` fokus per tugas; integrasi store memakai URL DB uji terisolasi, dan tidak boleh `SKIP`.
- Android: `./gradlew :app:testDebugUnitTest` (JDK 17, Android SDK).
- Windows agent: `go test` pada modul `agent-windows` dengan build tag Windows.
- Deploy: `shellcheck deploy/linux/install.sh`; skrip Windows diperiksa dengan `PSScriptAnalyzer` bila tersedia.
- Workflow: `act` tidak dipakai; verifikasi statis dengan review diff dan `actionlint` bila tersedia.
- Regresi yang harus tetap hijau: seluruh suite `config` dan `httpapi` setelah tugas 6, 7, 8, 9.

## Yang diserahkan ke pelaksana

- Tentukan interval validasi ulang relay dan timeout lookup. Dokumentasikan batas pencabutan dan uji dengan waktu yang dapat dikontrol.
- Cocokkan rute perangkat dengan kontrak Android, Windows, dan provisioning yang aktif. Jangan pindahkan rute admin ke listener perangkat untuk mempertahankan kompatibilitas.
- Sebelum rollout, uji satu instalasi Compose, satu native HTTPS, dan satu native LAN HTTP yang disengaja. Pantau login, enrollment, heartbeat, dan update agen. Tahan rollout bila salah satu jalur gagal; jangan ubah bind atau firewall sebagai langkah pemulihan.
