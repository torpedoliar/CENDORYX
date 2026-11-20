# ADR 0032: Identitas perangkat — kunci di Android Keystore, sertifikat klien berumur pendek, mTLS, dan pinning server

**Status:** Diterima dan diimplementasikan (2026-11-04; lihat [ADR 0042](0042-agent-server-spki-pinning.md), [ADR 0043](0043-device-credential-lookup.md), audit 2026-11-03 addendum). Sejak 2026-11-20 deployment compose mewajibkan mTLS untuk perangkat secara default (`CENDORYX_AGENT_REQUIRE_MTLS=1`, listener agen terpisah `CENDORYX_AGENT_LISTEN_ADDR`). Diusulkan 2026-11-02, aliran F. Menjawab open-questions B3. Pasangan dari [ADR 0031](0031-agent-protocol.md); detail pesan di [agent-v1](../protocol/agent-v1.md).

## Konteks
- Perangkat corporate-owned, Device Owner (ADR 0006), di-enroll via QR yang memuat token sekali pakai (ADR 0014, tabel `enrollment_token` menyimpan hash token).
- Perangkat dipakai bergantian antar shift (ADR 0009): **identitas yang diautentikasi adalah perangkat**, bukan operator. Employee ID adalah klaim di dalam event, divalidasi terhadap daftar operator — bukan kredensial (sesuai komentar `operator.employee_id` di proto v1).
- Tenant tidak boleh berasal dari isi request (ADR 0017 §2, ADR 0018 §2). Untuk agent, tenant harus berasal dari **identitas kriptografis perangkat**, setara "tenant dari sesi" untuk admin.
- On-prem bisa sepenuhnya offline dari internet; tidak boleh bergantung pada layanan Google atau CA publik untuk keamanan inti.

## Keputusan

### 1. Kunci dibuat di perangkat, tidak pernah keluar
- Agent membuat pasangan kunci **EC P-256 (secp256r1), SHA-256 ECDSA** di [Android Keystore](https://developer.android.com/privacy-and-security/keystore) dengan `KeyGenParameterSpec`, `PURPOSE_SIGN`, tanpa *user authentication* (perangkat shift tidak punya pemilik layar kunci).
- **Hardware-backed bila tersedia**: TEE pada mayoritas perangkat Android 8+; `setIsStrongBoxBacked(true)` dicoba dulu pada API 28+ dan jatuh ke TEE bila `StrongBoxUnavailableException`. Tingkat keamanan aktual (Software / TrustedEnvironment / StrongBox) **dilaporkan dan disimpan** server, tidak diasumsikan.
- P-256 dipilih karena didukung Keystore sejak API 23 dan StrongBox; Ed25519 tidak tersedia di Keystore Android 8.
- **Key attestation**: kunci dibuat dengan `setAttestationChallenge(nonce)` (API 24+) memakai nonce dari server ([Key attestation](https://developer.android.com/privacy-and-security/security-key-attestation)). Server memverifikasi rantai ke root attestation Google yang **disertakan di binary** (bisa offline) dan mencatat `attestationSecurityLevel`, `verifiedBootState`, `deviceLocked`, paket & digest signing agent dari `attestationApplicationId`.
  - **MVP: attestation dicatat, tidak diwajibkan** (beberapa perangkat lama punya rantai *software*/batch). Policy tenant `require_hardware_attestation` (default mati) menolak enrollment tanpa TEE/StrongBox dan boot terverifikasi.
  - Status pencabutan attestation ([status list](https://android.googleapis.com/attestation/status)) hanya dicek bila server punya internet; on-prem offline mencatat "tidak dicek".
  - **Device ID attestation** (serial/IMEI ikut tertanda tangan) via `DevicePolicyManager.generateKeyPair` + `ID_TYPE_SERIAL` hanya tersedia API 28+ untuk Device Owner; dipakai bila ada, sehingga serial di inventaris bukan sekadar klaim.

### 2. Enrollment: CSR ditukar dengan token sekali pakai
1. QR provisioning (ADR 0014) memuat di `ADMIN_EXTRAS_BUNDLE`: `server` (URL agent), `token`, dan **`server_spki_pins`** = SHA-256 SPKI (base64) dari CA root agent instance + cadangan. Dengan itu koneksi pertama sudah ter-pin; tidak ada *trust on first use*.
2. Agent → `EnrollmentService.BeginEnrollment(token)` (TLS server-only, ter-pin) → server memeriksa token **tanpa memakainya**, mengembalikan `enrollment_nonce` (32 byte acak, berlaku 10 menit, terikat ke hash token).
3. Agent membuat kunci dengan challenge = nonce, membangun **CSR PKCS#10** ([RFC 2986](https://www.rfc-editor.org/rfc/rfc2986)) yang ditandatangani kunci Keystore (CSR dibangun dengan BouncyCastle; tanda tangan lewat `java.security.Signature` dengan alias Keystore), lalu `CompleteEnrollment(token, nonce, csr, attestation_chain, device_facts)`.
4. Server dalam **satu transaksi** (sesuai komentar migrasi 0001): kunci baris token (`FOR UPDATE`), cek `revoked_at`/`expires_at`/sisa pemakaian, `uses_count + 1`, buat `device` di tenant/group milik token, simpan kredensial, tulis `audit_event` (actor_type `device` / aksi `device.enrolled`). Nonce dihapus (sekali pakai). Tenant **hanya** dari baris token.
5. Server menandatangani sertifikat klien dan mengembalikan: sertifikat + rantai, `device_id`, `tenant_id`, trust anchor agent (sertifikat CA lengkap, divalidasi agent terhadap pin dari QR), policy awal.
6. **Idempoten**: bila respons hilang dan agent mengulang `CompleteEnrollment` dengan token + nonce + **kunci publik yang sama**, server mengembalikan sertifikat yang sama tanpa memakai kuota token lagi.
- Opsi tenant **"perlu persetujuan"** (default mati): perangkat masuk state `pending_approval`; sertifikat diterbitkan tetapi semua RPC selain heartbeat ditolak sampai admin menyetujui. Mengurangi dampak QR yang bocor.

### 3. Sertifikat klien berumur pendek
| Atribut | Nilai |
|---|---|
| Penerbit | **Device Issuing CA** per instance (intermediate), di bawah **Device Root CA** offline. Satu CA per instance; tenant **tidak** dikodekan sebagai CA terpisah karena pemetaan tenant berasal dari DB. |
| Subject | `CN=<device_id>` (UUID). Tidak ada nama/serial/Employee ID (data pribadi tidak masuk sertifikat). |
| SAN | `URI:urn:cendoryx:device:<device_id>` |
| EKU / KU | `clientAuth` saja; `digitalSignature` |
| Masa berlaku | **30 hari**; `notBefore` = waktu terbit − 5 menit (toleransi jam) |
| Perpanjangan | Mulai pada **2/3 umur** (hari ke-20), lewat `CredentialService.RenewCertificate` di atas mTLS dengan sertifikat lama |
| Rekey | **Setiap perpanjangan memakai kunci baru** (kunci lama dihapus setelah sertifikat baru dipakai sukses sekali) |

- **Kenapa 30 hari, bukan 24 jam**: perangkat bisa offline berminggu-minggu (laci, gudang). Umur pendek + **pemeriksaan status di DB pada setiap request** (lihat §5) memberi pencabutan instan; umur sertifikat hanya membatasi dampak bila CA/DB dikompromikan.
- **Pemulihan sertifikat kedaluwarsa**: hanya endpoint `RenewCertificate` yang menerima sertifikat kedaluwarsa, maks **180 hari** setelah `notAfter`, bila kunci cocok dengan kredensial terdaftar dan device tidak dicabut. Lebih dari itu → re-enrollment (QR). Semua RPC lain menolak sertifikat kedaluwarsa.
- Kunci CA: file terenkripsi atau PKCS#11/KMS (Cloud: KMS region Jakarta). Root CA offline; rotasi intermediate tiap ≤ 1 tahun dengan tumpang tindih. Penyimpanan & backup kunci CA masuk runbook on-prem (open-questions B7).

### 4. mTLS & pinning server
- **Server agent memakai PKI privat milik instance** ("Agent Server CA"), bukan CA publik — baik Cloud maupun on-prem. Alasan: pin tetap stabil walau sertifikat leaf berganti, tidak bergantung CA publik/ACME di on-prem tertutup, dan proxy TLS inspection (yang memakai CA perusahaan yang dipasang di perangkat) **gagal** alih-alih diam-diam menyadap.
- Agent memakai `X509TrustManager` khusus yang **hanya** mempercayai trust anchor agent (bukan store sistem/pengguna) + verifikasi hostname standar. **Pin = SHA-256 SPKI** dari root/intermediate CA, minimal **2 pin** (aktif + cadangan) sesuai pelajaran [RFC 7469](https://www.rfc-editor.org/rfc/rfc7469) §4.3. `network_security_config` statis tidak dipakai karena pin berbeda per instance.
- **Rotasi pin**: server mengiklankan trust anchor berikutnya di `HeartbeatResponse.trust_anchors` (diterima hanya lewat kanal yang sudah ter-pin), ≥ 30 hari sebelum dipakai. Agent menyimpan maks 3 anchor.
- **Pemulihan pin** (anchor hilang/rusak): tidak ada bypass jarak jauh; perangkat di-enroll ulang lewat QR. Ini sengaja.
- Server: Go `tls.Config{ClientAuth: tls.VerifyClientCertIfGiven}` di host agent (enrollment belum punya sertifikat), lalu middleware per-RPC mewajibkan sertifikat untuk semua layanan kecuali `EnrollmentService`. TLS ≥ 1.2, AEAD saja.
- **Jam perangkat**: validasi sertifikat server butuh jam benar. Policy dasar mewajibkan waktu otomatis (`setAutoTimeRequired` API ≤ 29 / `setAutoTimeEnabled` API 30+); agent memakai jam server dari header `Date` untuk diagnosa dan menampilkan "jam perangkat salah" alih-alih gagal diam. Sertifikat server diterbitkan dengan `notBefore` mundur 1 hari.

### 5. Autentikasi per request & pencabutan
- Setiap RPC: ambil SHA-256 sertifikat klien → cari `device_credential` aktif → dapat `tenant_id` + `device_id` → `set_config('app.tenant_id', …, true)` → RLS. **Tenant/device dari isi pesan diabaikan** (hanya dipakai sebagai *assertion* yang harus cocok; tidak cocok = 403 + audit).
- Hasil lookup boleh di-cache di memori maks **60 detik**; pencabutan berlaku ≤ 60 s di semua replika (atau segera via `NOTIFY`).
- Karena server adalah satu-satunya *relying party*, **CRL/OCSP tidak diperlukan**: status di DB adalah daftar pencabutan. (Untuk audit, nomor seri sertifikat yang dicabut tetap dicatat.)
- **Pemicu pencabutan** (transisi, masing-masing satu baris audit — ADR 0025):
  | Peristiwa | Kapan dicabut |
  |---|---|
  | Unenroll oleh admin | Segera. Bila perangkat online: perintah `unenroll` dikirim dulu; respons RPC berikutnya `DEVICE_RETIRED`. |
  | Wipe | Saat agent melaporkan ack `wipe` diterima **atau** 24 jam setelah dispatch, mana yang lebih dulu. Factory reset menghapus kunci Keystore. |
  | Hilang/dicuri | Admin "retire": dicabut segera. |
  | Rekey | Kredensial lama dicabut setelah yang baru dipakai sukses atau 7 hari. |
  | Attestation/anomali | Kunci publik sama dipakai dari 2 perangkat (serial attested berbeda) → keduanya dikunci, alert. |

### 6. Anti-uninstall & anti-tamper (Device Owner)
- Aplikasi Device Owner **tidak bisa di-uninstall atau dinonaktifkan** pengguna dari Settings ([Device Owner](https://developer.android.com/work/dpc/dedicated-devices)). Agent juga memanggil `setUninstallBlocked` untuk aplikasi pendukung.
- User restriction default dari policy dasar: `DISALLOW_FACTORY_RESET`, `DISALLOW_SAFE_BOOT`, `DISALLOW_DEBUGGING_FEATURES` (ADB), `DISALLOW_ADD_USER`, `DISALLOW_INSTALL_UNKNOWN_SOURCES`, `DISALLOW_USB_FILE_TRANSFER`, `DISALLOW_CONFIG_DATE_TIME` ([UserManager](https://developer.android.com/reference/android/os/UserManager)). Admin bisa melonggarkan per group.
- **Batas jujur**: factory reset dari **recovery mode** (tombol fisik) tidak bisa dicegah sepenuhnya oleh DPC. Factory Reset Protection (`setFactoryResetProtectionPolicy`, API 30) butuh akun Google → tidak untuk on-prem. Mitigasi: perangkat yang hilang kontak > N hari → alert "last holder" (ADR 0009); Zebra/Honeywell punya mekanisme *enterprise reset*/persistensi staging (StageNow, EZConfig) yang dapat meng-enroll ulang otomatis — dievaluasi di Fase 2 dengan perangkat fisik.
- Agent ditandatangani kunci signing yang di-pin; attestation `attestationApplicationId` membuktikan paket & digest signing yang meminta kunci (melawan APK tiruan). Lihat B4 untuk penjagaan kunci signing.

### 7. Model data (usulan untuk Gelombang 2, bukan migrasi di aliran ini)
Tabel `device_credential` (ber-tenant, RLS FORCE): `id, tenant_id, device_id, cert_sha256 (unik global), public_key_sha256, serial_number_hex, not_before, not_after, key_security_level, attestation jsonb, state (active|superseded|revoked), revoked_at, revoke_reason, created_at`. Lookup `cert_sha256 → tenant_id` harus terjadi **sebelum** konteks tenant ada → butuh fungsi/jalur sempit tersendiri (mis. fungsi `SECURITY DEFINER` yang hanya mengembalikan `(tenant_id, device_id, state)` untuk satu hash) — keputusan ini wajib di-review karena ADR 0017 menghindari `SECURITY DEFINER`. Alternatif: tabel indeks global non-tenant berisi hanya hash → tenant. Nomor migrasi ditentukan integrator.

## Model ancaman

| # | Ancaman | Aset | Mitigasi | Sisa risiko |
|---|---|---|---|---|
| T1 | QR enrollment difoto/bocor, perangkat liar ikut mendaftar | Tenant, data policy (Wi-Fi) | Token hash di DB, kedaluwarsa, batas pemakaian, cabut; opsi "perlu persetujuan"; opsi wajib attestation hardware; audit tiap enrollment | Dalam masa berlaku & kuota, penyerang dengan Android asli bisa enroll; terlihat di daftar perangkat |
| T2 | Kunci perangkat diekstrak untuk menyamar | Identitas perangkat | Kunci non-exportable di TEE/StrongBox; level keamanan dicatat; rekey tiap 20 hari | Perangkat root/bootloader terbuka dengan kunci *software*: kunci dapat dicuri; terdeteksi via `verifiedBootState` bila attestation ada |
| T3 | MITM / proxy TLS inspection pabrik | Perintah, policy, event | Pin SPKI CA privat, trust store sistem tidak dipakai, mTLS | Koneksi gagal (by design) → dokumen instalasi mewajibkan pengecualian inspeksi |
| T4 | Server palsu (DNS hijack) mengirim perintah `wipe` | Semua perangkat | Pinning; perintah hanya diterima dari kanal ter-pin | Kompromi kunci Agent Server CA = kompromi armada → kunci di KMS/HSM, root offline |
| T5 | Replay perintah atau event | Integritas state | `command_id` unik + catatan perintah selesai di agent; `client_event_id` unik per device di DB; TLS mencegah replay jaringan | — |
| T6 | Perangkat satu tenant mengakses data tenant lain | Isolasi tenant | Tenant dari kredensial di DB, bukan dari pesan; RLS FORCE; mismatch = 403 + audit | Bug di jalur lookup global (§7) — wajib tes integrasi lintas tenant |
| T7 | Perangkat hilang/dicuri tetap terhubung | Data perusahaan | Retire → cabut ≤ 60 s; perintah wipe; sertifikat ≤ 30 hari | Perangkat offline tidak menerima wipe; data lokal terlindung enkripsi perangkat |
| T8 | Pengguna uninstall/disable agent, factory reset, ADB | Kendali MDM | Device Owner + user restriction; kunci hilang saat reset → harus enroll ulang | Reset via recovery tidak bisa dicegah; deteksi via "tidak terlihat > N hari" |
| T9 | APK agent tiruan meminta enrollment | Identitas | Attestation `attestationApplicationId` (paket + digest signing); provisioning QR memverifikasi checksum signing | Tanpa attestation (opsi mati) tidak terdeteksi kriptografis |
| T10 | Bocornya kunci Device Issuing CA | Semua identitas perangkat | Lookup per request mewajibkan sertifikat **terdaftar** di DB (sertifikat palsu yang sah secara kriptografis tetap ditolak); rotasi intermediate | Perlu juga kompromi DB untuk dampak penuh |
| T11 | Jam perangkat salah (baterai RTC habis) | Ketersediaan | Waktu otomatis wajib; `notBefore` mundur; diagnosa dari header `Date` | Perangkat tanpa NTP & jam ngawur tidak bisa TLS sampai jam benar |
| T12 | Spoof operator (Employee ID orang lain) di perangkat shift | Custody | Di luar identitas perangkat: Employee ID bukan kredensial; PIN opsional (ADR 0009) | Tetap risiko sosial; laporan custody harus menyebut ini |
| T13 | Banjir request (perangkat bug/rusak) | Ketersediaan | Rate limit per sertifikat, backoff+jitter wajib (agent-v1), `RetryInfo` dari server | — |

## Konsekuensi
- Butuh komponen PKI kecil di server (CA penerbit, penyimpanan kunci) — tidak ada layanan eksternal, cocok on-prem.
- Lookup kredensial sebelum konteks tenant adalah lubang desain yang harus diputuskan dengan hati-hati (§7).
- Re-enrollment setelah wipe (B1) tetap lewat QR sampai Fase 2.

## Sumber
- Android Keystore: https://developer.android.com/privacy-and-security/keystore
- Key & ID attestation: https://developer.android.com/privacy-and-security/security-key-attestation
- `DevicePolicyManager.generateKeyPair`: https://developer.android.com/reference/android/app/admin/DevicePolicyManager#generateKeyPair(android.content.ComponentName,%20java.lang.String,%20android.security.keystore.KeyGenParameterSpec,%20int)
- UserManager restrictions: https://developer.android.com/reference/android/os/UserManager
- Dedicated devices / Device Owner: https://developer.android.com/work/dpc/dedicated-devices
- PKCS#10 RFC 2986: https://www.rfc-editor.org/rfc/rfc2986 · X.509 profil RFC 5280: https://www.rfc-editor.org/rfc/rfc5280 · TLS 1.3 RFC 8446 (mTLS): https://www.rfc-editor.org/rfc/rfc8446 · pinning RFC 7469: https://www.rfc-editor.org/rfc/rfc7469
- Android network security (pinning): https://developer.android.com/privacy-and-security/security-config
