# Rencana kerja — Zebra TC22 (mTLS penuh + validasi fisik)

Target: membawa agent Cendoryx ke **identitas perangkat penuh (ADR 0032)** dan memvalidasinya pada **Zebra TC22** yang sudah tersedia.

Perangkat: TC22F · Android 14 (API 34) · patch 2024-08-05 · Qualcomm · GMS ada · `25315524700876` · belum Device Owner · agent belum terpasang.

Prinsip: validasi fisik sedini mungkin, keamanan dulu, setiap fase punya Definition of Done + bukti, tidak mengklaim production-ready tanpa bukti, dan langkah destruktif hanya di unit test dengan konfirmasi.

## Fase A — Bring-up (baseline fisik)
- `adb reverse` + install debug APK + `dpm set-device-owner`.
- Provision, enroll, heartbeat, policy enforcement nyata (camera/password/install/kiosk di DPM Zebra), lock/message/reboot.
- **DoD:** laporan model/OS/GMS/latensi; perintah yang lulus/gagal; diff perilaku vs emulator.

## Fase B — Identitas perangkat + mTLS (ADR 0032 §1–3, §5, §7) — terbesar
- EC P-256 di Android Keystore (StrongBox→TEE) + attestation challenge + CSR PKCS#10.
- Verifikasi attestation di server (root Google offline; status pencabutan bila online).
- Sertifikat klien 30 hari, rekey, `RenewCertificate` (terima cert expired ≤180 hari).
- Pencabutan di DB + lookup `cert_sha256 → tenant/device` sebelum konteks tenant (rekomendasi: indeks global hash→tenant, tanpa `SECURITY DEFINER`, selaras ADR 0017 dan ADR 0032 §7 — dituangkan sebagai ADR baru).
- `requireDevice` beralih bearer → mTLS; bearer di-sunset.
- **DoD:** enrollment mTLS di AVD dan di TC22; kunci hardware-backed tak bisa diekspor; revoke berlaku ≤60 dtk; tes integrasi lintas-tenant pada lookup identitas.

## Status Fase D (2026-11-04): doorbell + outbox terbukti — 25/25
- Server: `POST /v1/agent/signal` (kursor `seq|policy|group`, hold ≤ 270 s,
  [SignalHub](../..//server/internal/store/signalhub.go) LISTEN/NOTIFY dengan reconnect)
  dan `POST /v1/agent/events` (tabel `device_event` migrasi 0015, watermark
  `device.event_seq`, idempoten per `client_event_id`, whitelist kind/payload server-side).
- Agent: hold adaptif (60→270 s, kunci 6 jam saat putus dini) di dalam pass sinkron
  (batas 3 menit/pass), outbox JSONL terenkripsi kunci Keystore terpisah, upload batch
  ≤ 100 dengan disposition ACCEPTED/DUPLICATE/REJECTED/RETRY.
- Bukti fisik TC22: perintah yang di-dispatch saat perangkat menahan long-poll sampai
  `succeeded` dalam **3 detik**; `policy_applied` tersimpan tepat satu kali.
  **25 checks, failures 0** pada `dev/e2e-emulator-mtls.ps1 -Serial <TC22>`.
- ADR: [0044](decisions/0044-doorbell-and-outbox-mvp.md) — termasuk keterbatasan jujur
  (revocation tidak membangunkan hold; hold global bukan per-SSID; event shift menyusul).

## Status attested rekey + CRL attestation (2026-11-04): selesai
- **Attested rekey**: `POST /v1/agent/credentials/renew/begin` menerbitkan nonce perangkat
  (migrasi 0016, 10 menit, sekali pakai, terikat device, RLS hash sempit seperti 0014);
  agent membuat kunci cadangan dengan challenge itu dan mengirim chain + nonce bersama CSR;
  server memverifikasi sebelum kredensial lama dicabut — attestation ditolak berarti
  identitas lama tetap hidup. Bukti TC22: kunci hasil rekey tercatat
  `trusted_environment`, nonce terpakai, **27/27 checks, failures 0**.
- **CRL attestation**: daftar status Google (revoke/suspend) dimuat dari file
  (`CENDORYX_ATTESTATION_STATUS_FILE`) atau URL (fetch sekali saat start), mode `warn`
  (default) atau `enforce`; serial tidak dikenal selalu lolos. Snapshot kedaluwarsa tidak
  mengunci armada (default warn) — enforce untuk yang mau ketat.
- Gap tersisa: daftar status belum di-refresh berkala di background (fetch sekali per start).

## Status kiosk UX (2026-11-04): single-app hold terbukti di TC22
- Aturan kiosk (allowlist) tetap dari ADR 0041; UX-nya kini nyata: allowlist **satu paket**
  membuat agent meluncurkan paket itu dengan `ActivityOptions.setLockTaskEnabled(true)`
  (butuh `FLAG_ACTIVITY_NEW_TASK` dari konteks background — tanpa itu lock task tidak
  pernah aktif, ketahuan di TC22). Allowlist kosong/multi-app tetap menyerahkan start/stop
  ke operator; pembersihan allowlist membuat sistem keluar dari lock task sendiri.
- Aplikasi target yang tidak terpasang dilaporkan `failed` (bukan setengah jalan).
- Bukti fisik TC22: `mLockTaskModeState=LOCKED` saat v2 (pin agent) dan `NONE` setelah v3
  (allowlist kosong) — **29 checks, failures 0** pada harness mTLS.

## Status B11 (2026-11-04): pemantauan umur sertifikat/CA
- `GET /v1/certificates` (devices.read): kedaluwarsa leaf TLS server + Device Issuing CA
  (dibaca dari file saat start) dan hitungan kredensial mTLS tenant (live / berakhir ≤30
  hari / sudah lewat). Tidak pernah merotasi apa pun — rotasi tetap prosedur runbook.
- Dashboard: strip di panel Devices menampilkan kedua tanggal + badge peringatan untuk
  kredensial yang akan/ sudah kedaluwarsa; EN/ID seimbang.
- Batas jujur: sertifikat klien berumur 30 hari dan direkey otomatis, jadi angka "berakhir
  ≤30 hari" normal; yang penting `expired` harus 0 (kalau tidak, jalur renewal macet).

## Status A1 (2026-11-04): wipe fisik TC22 — DITOLAK PLATFORM (temuan jujur)
- Harness fisik baru `dev/e2e-device-wipe.ps1` (guard `-ConfirmWipe` = serial, menolak
  emulator): enroll mTLS + attestation + CRL enforce, dispatch wipe, konfirmasi dua dialog,
  verifikasi reset. UI dialog berjalan, tetapi `wipeData` **ditolak platform**:
  `DevicePolicyManagerService.enforcePermissionsAndGetEnforcingAdmin` → SecurityException,
  dengan WTF platform "Not holding DPMS lock" (Android 14, build Zebra TC22). Terjadi
  konsisten (3 percobaan + reboot); agent meng-ack `failed` dengan alasan jujur — tidak ada
  klaim sukses, perangkat tidak berubah.
- Bukti wipe yang valid tetap dari emulator (`e2e-emulator-wipe.ps1`, 11/11). Untuk fisik:
  perlu firmware Zebra yang memperbaiki bug DPM, atau factory reset via recovery (di luar
  alur MDM, bukan bukti wipe end-to-end).
- Catatan operasional: dialog wipe di layar StatusActivity bisa berada di bawah lipatan pada
  layar ponsel — harness kini scroll sebelum mencari tombol.

## Status B6 + B8 (2026-11-04): inventaris aplikasi & retensi event
- **B6 Inventaris aplikasi**: agent melaporkan snapshot paket terpasang (≤500, nama+versi+
  system) ke `POST /v1/agent/inventory` (mTLS); server mengganti snapshot per perangkat
  dalam satu transaksi ber-RLS (migrasi 0020, `device_app`); dashboard menampilkan jumlah +
  daftar (EN/ID, 1288 kunci). Laporan dikirim saat sync pertama, saat daftar berubah, atau
  sekali sehari (`InventoryReport` — hash + interval, diuji JVM). Bukti TC22: **199 paket**
  dilaporkan, satu baris per paket.
- **B8 Retensi event**: `device_event` (telemetri, bukan audit) disapu per tenant setelah
  `EventRetentionDays` (default 90, migrasi 0019 + index); DELETE hanya untuk sweeper dan
  tetap dibatasi RLS tenant. Test: event lama terhapus, event baru bertahan.
- Kedua endpoint baru tetap di belakang `requireDevice`/`requireCap`; grant runtime minimal
  (INSERT/DELETE `device_app`, DELETE `device_event`).

## Status A1–A5 (2026-11-04): keputusan operator dieksekusi
- **CRL enforce**: mode default kini `enforce` saat daftar status dikonfigurasi; harness
  memakai URL Google + enforce. **Temuan kritis**: file status Google memakai serial
  **desimal**, sedangkan verifier mencari hex — pemeriksaan tidak pernah cocok. Verifier
  kini mencocokkan keduanya; e2e TC22 lulus dengan enforce aktif.
- **Kunci signing**: folder `keys/` (gitignored) berisi `cendoryx-release.jks` (RSA 4096,
  alias `cendoryx-release`) + `keystore.properties`; Gradle release bertanda tangan bila
  file ada, unsigned di CI. Runbook: [release-keys.md](runbooks/release-keys.md).
- **Zebra**: runbook [zebra-stagenow-oemconfig.md](runbooks/zebra-stagenow-oemconfig.md)
  (fakta terverifikasi StageNow 5.22 / OEMConfig 15.x, resep staging, batas jujur).
- **Jaringan nyata**: harness mendukung `-DeviceServer https://<lan-ip>:<port>` tanpa adb
  reverse; leaf dev membawa SAN IP host. Bukti TC22 via WiFi 10.10.6.9: **30 cek,
  failures 0** (attestation, CRL enforce, doorbell 3 s, kiosk LOCKED→NONE, rekey attested).
- **Kiosk hold**: Android membuang launch activity dari background worker (BAL), jadi
  pola yang dipakai adalah kiosk app mem-pin dirinya (`StatusActivity.startLockTask()`);
  applier hanya mengelola allowlist. Terbukti LOCKED di WiFi.
- Wipe fisik TC22 menyusul di akhir rangkaian (disetujui operator).

## Runbook kunci CA (2026-11-04)
- [ca-backup-and-rotation.md](runbooks/ca-backup-and-rotation.md): inventaris kunci, backup
  wajib (dua salinan offline, uji restore), rotasi Device Issuing CA (armada re-enroll),
  rotasi Agent Server CA dua tahap (overlap pin maks 3 → cutover), bukti cepat pasca-rotasi,
  dan batas jujur (belum ada alat cutover otomatis).

## Status audit pasca-Fase D (2026-11-04): 5 bug + 4 fitur diperbaiki
- **Bug**: watermark event off-by-one (event pertama `sequence 0` selalu RETRY — event
  `enrolled` selama ini macet); re-enroll meracuni outbox (watermark direset); batas
  validasi event tidak ditegakkan (payload/occurred_at/whitelist/normalisasi); long-poll
  per perangkat tak dibatasi (cap 2); nonce menumpuk + policy DELETE tidak cukup (butuh
  policy SELECT `expires_at < now()` — RLS membaca baris saat DELETE).
- **Fitur kurang**: refresh CRL berkala (`CENDORYX_ATTESTATION_STATUS_REFRESH_MINUTES`),
  event `outbox_overflow` saat trim, sapuan nonce di sweeper, migrasi 0017/0018.
- Bukti TC22: harness mTLS **30 cek, failures 0**, termasuk
  `enrolled event stored (sequence 0 accepted) = 1`. Detail keputusan:
  [ADR 0045](decisions/0045-doorbell-outbox-hardening.md).

## Fase C — Validasi OEM & cycle hidup
- Doze/power manager Zebra, FGS `specialUse`, latency (diukur ulang setelah Fase D).
- Factory reset & enterprise reset; re-enroll otomatis via StageNow.
- **DoD:** runbook hasil; angka latency; prosedur re-enroll pasca-reset.

## Fase D — Doorbell long-poll + outbox (agent-v1 §5, §8)
- `WaitForSignal` (hold adaptif, `LISTEN/NOTIFY`), `UploadEvents` (shift event, telemetri, `policy_applied`).
- **DoD:** perintah tiba < 5–10 dtk saat online; event idempoten; outbox tahan-crash.

## Fase E — OEMConfig/StageNow (Fase 2)
- Profil MX (EZConfig/StageNow), staging massal, barcode enroll.
- **DoD:** satu profil OEM diterapkan dashboard → TC22; batas per model terdokumentasi.

## Fase F — Pengerasan rilis
- Kunci signing APK (kustodi+backup), build rilis + checksum QR di CI (ADR 0037).
- Backup/rotasi kunci CA + runbook on-prem (open-questions B7).

## Kebutuhan tersisa
- Konfirmasi izin set Device Owner pada unit ini (dan factory/enterprise reset bila diperlukan).
- StageNow/EZConfig sample profile (dari dokumentasi Zebra resmi; bisa saya ambil sendiri).
- Untuk Fase B: keputusan jalur lookup §7 (best practice → indeks global hash→tenant).
## Status Fase A — selesai & tervalidasi di TC22 (2026-11-03)
- Device Owner diset (`dpm set-device-owner`, berhasil tanpa factory reset; device clean: GMS ada, belum ada akun pemblokir).
- Enrollment via debug receiver + `adb reverse http://127.0.0.1:18778`: **device ter-enroll**, serial `25315524700876` terbaca (README_PHONE_STATE granted Device Owner), baterai 75%, agent `0.2.0-agent-loop`, heartbeat mendarat (`last_seen_at`).
- Policy v1 (kiosk [], camera false, install blocked) diterapkan: `policy_version_seen=1`, `applied_policy_version=1`, **ketiganya `applied`**; `install` effectif (`Effective restrictions: no_install_unknown_sources`).
- Perintah `message` pulled+executed+acked `succeeded` di perangkat fisik.
- Temuan yang dicatat: (1) `password` `clear` (reset kategori yang hilang) gagal `IllegalStateException` karena perangkat punya lock credential — `state=partial` jujur, bukan bug; (2) restriction Device Owner tampil di `Device policy restrictions`/`Effective restrictions`, bukan `Device policy global restrictions` — variasi permukaan `dumpsys` pada Zebra.
- **Lock/reboot belum**: lock credential PIN tidak diketahui, `lockNow` akan mengunci tanpa bisa dibuka; perlu PIN/unlock policy sebelum menguji.

## Status B7 — mTLS terbukti di TC22 fisik (2026-11-03)
- `e2e-emulator-mtls.ps1 -Serial 25315524700876`: **12/12, failures 0** — enroll via CSR,
  credential `mtls-cert`, heartbeat mTLS, revoke → re-enroll.
- Bug ditemukan & diperbaiki: `csr_der` nested vs top-level (server), dan transport tidak
  dibangun ulang setelah cert dipasang (agent).
- Sisa: `RenewCertificate`/rekey otomatis, sunset bearer penuh, attestation chain verification.

## Status tambahan (2026-11-03): renewal, sunset bearer, key level
- `POST /v1/agent/credentials/renew`: perpanjangan cert diautentikasi kredensial perangkat
  saat ini, sertifikat lama dicabut atomik. Agent memperpanjang pada 2/3 umur (10 hari
  sebelum kedaluwarsa) lalu menyimpan+memasang cert baru dan membangun ulang transport.
- `CENDORYX_AGENT_REQUIRE_MTLS=1` menonaktifkan jalur bearer untuk endpoint perangkat
  (enrollment tetap berbasis token). Divalidasi wajib bersama client CA.
- `key_security_level` (StrongBox→TEE, fallback `isInsideSecureHardware` di API <31)
  dilaporkan sebagai klaim dan disimpan pada kredensial (whitelist server).
- **e2e fisik dijalankan ulang pada build final: 12/12, failures 0.**
- Masih terbuka: verifikasi rantai attestation (root Google offline), rekey (kunci baru tiap
  perpanjangan), dan sunset default (flag masih opt-in).

## Status attestation (2026-11-03)
- `internal/attestation` (inti kripto) selesai & teruji: parse KeyDescription (OID
  1.3.6.1.4.1.11129.2.1.17), ambil challenge/attestationSecurityLevel/verifiedBootState,
  verifikasi rantai ke root yang dikonfigurasi, tolak challenge salah / rantai tak tepercaya
  / sertifikat tanpa ekstensi.
- **Belum di-wire**: alur `BeginEnrollment` (nonce 32 byte, 10 menit, sekali pakai) +
  `setAttestationChallenge` di agent + pengiriman rantai attestation saat enroll. Tanpa nonce
  server-issue, verifikasi akan teater, jadi wiring menunggu langkah berikutnya.

## Status alur nonce + verifikasi attestation (2026-11-03)
- `POST /v1/agent/enroll/begin` menerbitkan nonce 32 byte (10 menit, sekali pakai, terikat
  hash token) lewat migrasi `0014_enrollment_nonce.sql` + policy RLS sempit (tanpa
  `SECURITY DEFINER`).
- Enroll menerima `enrollment_nonce` + `attestation_chain`; nonce dikonsumsi lebih dulu,
  rantai diverifikasi ke `CENDORYX_ATTESTATION_ROOTS`, kunci leaf harus sama dengan CSR, dan
  hasilnya (`security_level`, `verified_boot_state`) disimpan pada kredensial. Klaim klien
  diabaikan bila attestation terverifikasi.
- **Belum di-wire di agent**: panggilan `BeginEnrollment`, `setAttestationChallenge(nonce)`,
  dan pengiriman rantai attestation. Sampai itu ada, server menerima enrollment tanpa
  attestation (sesuai ADR 0032: dicatat, tidak diwajibkan).

## Koreksi status (2026-11-03): agent attestation sudah di-wire
- Agent kini memanggil `POST /v1/agent/enroll/begin`, dan bila server melaporkan
  `attestation_required` (root attestation dikonfigurasi) ia membuat ulang kunci yang belum
  ter-enroll dengan `setAttestationChallenge(nonce)`, mengekspor rantai sertifikat Keystore
  sebagai PEM, dan mengirim `enrollment_nonce` + `attestation_chain` bersama CSR.
- Server tanpa root attestation tetap kompatibel (`attestation_required=false`); e2e fisik
  TC22 pada build ini **12/12, failures 0**.
- **Batas jujur:** jalur ter-attestasi baru diuji lewat tes host/handler dengan rantai
  sintetis. Di perangkat nyata ia memerlukan bundle root attestation Google
  (`CENDORYX_ATTESTATION_ROOTS`) yang belum tersedia offline di mesin ini, sehingga e2e
  fisik berjalan tanpa attestation. Rekey (kunci baru tiap perpanjangan) juga masih terbuka.
- **Lanjutan (2026-11-04):** batas di atas sudah ditutup — bundle dua root resmi Google
  (`server/dev/tls/attestation-roots.pem`) dipasang, dan e2e fisik TC22 membuktikan
  enrollment ter-attestasi (`trusted_environment`, verified boot state 0) plus rekey paksa
  (lihat bagian berikutnya). Parser RootOfTrust `[704]` diperbaiki (verifiedBootState
  sebelumnya tidak pernah terbaca), dan klaim "heartbeat mTLS perangkat" pada run lama
  ternyata **vacuous** (lihat runbook) sehingga empat bug agent harus diperbaiki dulu.

## Status rekey (2026-11-03): selesai
- Renewal kini **rekey**: kunci baru dibuat di alias cadangan (`cdx_device_key_v1`/`v2`
  bergantian), sertifikat baru dipasang di sana, alias aktif ditukar, baru kunci lama
  dihapus. Renewal gagal tidak menyentuh identitas yang sedang bekerja.
- Bukti host: 11 check hijau termasuk "renewal accepted", "renewed certificate
  authenticates 200", "renewal revoked the previous certificate 401".
- Bukti fisik TC22 pada build final: **15/15, failures 0** (klaim heartbeat perangkat pada
  run ini dikoreksi jujur di runbook — cek lama vacuous).
- **Catatan:** rekey di perangkat belum terpicu otomatis karena sertifikat baru berumur 30
  hari dan ambang renew 10 hari; jalur renew diuji pada host (rantai+probe) dan secara
  logika di tes JVM. Uji perangkat untuk ambang renew memerlukan manipulasi waktu/sertifikat.

## Status final (2026-11-04): attestation + rekey terbukti di TC22 fisik — 22/22
- e2e `dev/e2e-emulator-mtls.ps1 -Serial <TC22>` dengan `CENDORYX_ATTESTATION_ROOTS`:
  **22 checks, failures 0** — host (CSR → mTLS → renew → revoke) dan perangkat
  (enroll ter-attestasi `trusted_environment` + verified boot 0, heartbeat mTLS sungguhan
  `last_seen_at > enrolled_at`, rekey paksa, revocation noticed).
- Rekey dipicu di perangkat lewat seam debug-only `DEBUG_FORCE_RENEW` (hanya ada di APK
  debug): kunci baru di alias cadangan, sertifikat baru, alias aktif ditukar, kunci lama
  dihapus; DB membuktikan public key berubah dan tepat satu kredensial live.
- Empat bug agent ditemukan dan diperbaiki dalam proses ini (rincian di runbook):
  parser menolak respons enroll berbasis sertifikat → loop re-enroll;
  `checkClientTrusted` membatalkan handshake mTLS; `setDigests` membuat Keystore menolak
  tanda tangan TLS (`NONEwithECDSA`); `normalize` memaksa re-enroll untuk secret kosong.
- **Sisa terbuka:** kunci hasil rekey belum ter-attestasi (kolom level kosong sampai
  attested rekey diimplementasikan), CRL attestation belum diperiksa, sunset bearer
  bersifat struktural (satu kredensial live per perangkat) tanpa flag per-perangkat.
