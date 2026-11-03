# ADR 0042: Pin SPKI server pada transport bearer — sebagian dari ADR 0032 §4

**Status:** Diterima (2026-11-03). Mengimplementasikan **sebagian** [ADR 0032 §4](0032-device-identity.md) (pinning server) pada transport bearer yang ada, tanpa mengubah ADR 0032 (masih "Diusulkan"). Identitas perangkat — sertifikat klien berumur pendek, Keystore, attestation — **tetap belum dikerjakan** dan menjadi ADR lanjutan.

## Masalah

Jalur agent masih bearer 90 hari di atas TLS sistem (ADR 0035, ADR 0040). Audit milestone sebelumnya jujur mencatat: "bearer berjalan tidak sama dengan sudah aman". Ancaman yang paling bisa ditutup tanpa membangun PKI perangkat penuh adalah **server spoofing/MITM** (T3/T4 di model ancaman ADR 0032): perangkat yang memercayai trust store sistem bisa ditipu oleh proxy TLS-inspection pabrik atau DNS hijack karena CA korporat yang dipasang di perangkat ikut dipercaya.

## Keputusan

### 1. Pin = SHA-256 SPKI, dibawa saat provisioning

- QR `ADMIN_EXTRAS_BUNDLE` kini boleh membawa `server_spki_pins` (dipisah koma) — pin base64 dari SHA-256 SubjectPublicKeyInfo sertifikat manapun dalam rantai (leaf atau CA). Maksimum 3 pin (anchor aktif + cadangan).
- **Tanpa pin, `https://` ditolak saat provisioning** (`PINS_MISSING`) — tidak ada TOFU. Hanya `http://` ke host-semula-emulator (debug, `allowCleartextDev`) yang boleh tanpa pin; rilis tidak mengizinkan cleartext sama sekali.
- Pin salah bentuk ditolak saat provisioning (`PINS_MALFORMED`), bukan di lapangan.

### 2. Trust manager pin-only, tanpa store sistem

- `PinnedTrust` membangun `SSLContext` dengan `X509TrustManager` yang **hanya** menerima rantai yang cocok dengan salah satu pin; store sistem/pengguna **tidak** dikonsultasikan. Validitas masa berlaku tetap ditegakkan (rantai kedaluwarsa gagal tertutup), dan verifikasi hostname tetap standar platform.
- Mismatch → `CertificateException` → `IOException` → agent `Retryable` dengan backoff maksimum, sesuai agent-v1 §9 ("jangan fallback ke trust store sistem; tampilkan jaringan memblokir koneksi aman"). Tidak ada pemulihan jarak jauh: pin hilang/rusak berarti enroll ulang lewat QR (sengaja, ADR 0032 §4).

### 3. Server menyajikan TLS dari proses (opsional)

- `CENDORYX_TLS_CERT` / `CENDORYX_TLS_KEY` (harus berpasangan) membuat proses Go melayani TLS langsung. Dokumentasi ADR 0031 §4 mewajibkan mTLS diterminasi di proses Go, bukan proxy — jalan ini memenuhi bentuknya untuk arah server-ke-klien.
- File cert server **harus berisi rantai lengkap** (leaf + CA); dev CA tersedia via `server/dev/gen-dev-tls.ps1` (gitignored; `dev-server-fullchain.pem` + SPKI pin dicetak).
- mTLS (client cert) **tidak** diaktifkan oleh env ini: itu bagian identitas perangkat ADR 0032 yang belum dibangun.

### 4. Serialisasi satu pass sinkron

Provisioning bisa menjadwalkan lebih dari satu pass WorkManager dalam proses yang sama; dua pass yang enroll bersamaan saling merotasi kredensial (yang terakhir menang, yang pertama dicabut). `AgentSync.runOnce` ditandai `@Synchronized` sehingga satu pass per proses menyelesaikan "enroll lalu buang token" secara utuh. Ini bukan kunci, melainkan penjaga determinisme yang ditemukan saat proof e2e.

## Yang tetap BELUM dikerjakan (jujur)

- **Identitas perangkat** (ADR 0032 §1–3): kunci EC di Keystore, attestation, CSR, sertifikat klien 30 hari, rekey, pencabutan di DB. mTLS penuh tetap nanti.
- **Rotasi pin dinamis** (`HeartbeatResponse.trust_anchors`, ADR 0032 §4): pin saat ini statis dari QR; cadangan dimuat ulang dengan re-provisioning.
- Pin server terminal di Android masih memakai `HttpsURLConnection` + `SSLContext` custom — tidak ada dependensi ketiga; hostname verifier tetap default.
- `CENDORYX_TLS_CERT` melayani **seluruh** listener (dashboard + agent) dalam satu proses; pemisahan host agent ke listener tersendiri (ADR 0031 §4) belum ada.

## Verifikasi

- **JVM (120 tes, `assembleDebug` + `lintDebug` bersih):** `PinnedTrustTest` — parsing pin std/url-safe/dedup/cap-3/garbage, `pinOf` cocok fixture, `verify` menerima hanya rantai ter-pin, trust manager menolak rantai lain/empty/client, dua pin diterima; `EnrollmentConfigTest` — https tanpa pin → `PINS_MISSING`, pin malformed → `PINS_MALFORMED`, dev cleartext tetap tanpa pin.
- **Server:** `go vet`/`gofmt`/`build`/seluruh tes (unit + PostgreSQL sebagai `cendoryx_app`) lulus; `config.Load` menolak pasangan TLS setengah-setengah.
- **Emulator** (`server/dev/e2e-emulator-tls.ps1`, `failures: 0`): enrollment sukses atas `https://10.0.2.2:18779` dengan pin dev CA, heartbeat mendarat atas jalur ter-pin, rantai diverifikasi terhadap dev CA, dan pin yang salah tidak pernah menyelesaikan enrollment (nol perangkat terdaftar untuk token itu).

## Konsekuensi

- Threat T3/T4 (MITM/proxy inspeksi, server palsu) kini gagal tertutup untuk jalur bearer, sebatas pin dari QR benar dan kunci CA server aman.
- Biaya: QR wajib membawa pin untuk produksi; operator yang membuat QR harus menempelkan pin server (runbook release update). Tidak ada dampak pada tenant isolation/RLS/CSRF/audit (transport, bukan otorisasi).