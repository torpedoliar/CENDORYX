# Runbook: backup dan rotasi kunci CA

Untuk operator yang memegang kunci CA Cendoryx: **Agent Server CA** (TLS yang dipin agent,
`CENDORYX_TLS_CERT/KEY` + pin SPKI) dan **Device Issuing CA** (menandatangani sertifikat
klien mTLS, `CENDORYX_DEVICE_CA_CERT/KEY`). Keduanya adalah kunci privat terpisah dengan
dampak berbeda; runbook ini mencatat apa yang harus dibackup, cara merotasinya, dan cara
membuktikan hasilnya.

Rujukan: [ADR 0032](../decisions/0032-device-identity.md) §3/§4 (sertifikat klien 30 hari, pin CA, rotasi),
[ADR 0042](../decisions/0042-agent-server-spki-pinning.md) (pin SPKI), dan
[`dev/gen-dev-tls.ps1`](../../server/dev/gen-dev-tls.ps1) untuk bentuk material dev.

## 1. Inventaris kunci dan masa hidupnya

| Material | Dipakai untuk | Masa hidup | Tempat |
|---|---|---|---|
| Agent Server CA (kunci+cert) | menandatangani leaf TLS server; **di-pin agent** | 30 hari (dev) — produksi: 1–3 tahun, putuskan sebelum pilot | server, di luar image |
| Server leaf (fullchain) | TLS listener | 30 hari (dev) — produksi: 90 hari | server |
| Device Issuing CA (kunci+cert) | menandatangani sertifikat klien mTLS | 1–3 tahun | server |
| Pin SPKI CA | dikirim ke agent saat provisioning (`server_spki_pins`) | mengikuti CA | payload QR/StageNow |
| Attestation roots (bundle publik) | memverifikasi rantai attestation | mengikuti Google | file, bukan rahasia |

**Pin agent mengikat ke CA, bukan ke leaf**: leaf boleh berputar sesering apa pun tanpa
menyentuh agent, selama CA yang sama menandatanganinya (ADR 0032 §4). Rotasi CA berarti
menyentuh armada — perlakukan sebagai operasi terjadwal, bukan pemeliharaan rutin.

## 2. Backup (wajib, sebelum apa pun)

1. Salin **kunci privat CA** ke media terenkripsi offline (dua salinan, dua lokasi), bukan
   ke repo, bukan ke image, bukan ke log. Kunci Device Issuing CA yang bocor = siapa pun
   bisa mencetak identitas perangkat.
2. Salin **sertifikat CA** (publik) dan **daftar serial** yang diterbitkan
   (`device_credential.serial_number_hex`) untuk audit.
3. Catat **pin SPKI** yang aktif (`openssl x509 -in ca.pem -pubkey -noout |
   openssl pkey -pubin -outform DER | openssl dgst -sha256 -binary | base64`) dan di mana
   ia dikirim (payload provisioning, `server_spki_pins`).
4. Uji restore: pada host bersih, jalankan server dengan salinan kunci+cert dan buktikan
   `CENDORYX_TLS_CERT/KEY` + `CENDORYX_DEVICE_CA_CERT/KEY` termuat, listener TLS hidup, dan
   satu enrollment uji berhasil (`dev/e2e-emulator-mtls.ps1` tanpa `-Serial`).

**Jangan pernah** menyimpan kunci privat di commit, tiket, chat, atau artifact CI. `.gitignore`
menutup `server/dev/tls/`, tetapi kunci produksi disimpan di secret manager/filesystem
terenkripsi.

## 3. Rotasi Device Issuing CA (perangkat)

Sertifikat klien berumur 30 hari dan direkey otomatis; mengganti CA berarti **semua
sertifikat lama tidak lagi dipercaya** — hanya lakukan bila kunci dicurigai bocor atau
kebijakan memaksa.

1. Buat CA baru (kunci EC P-256 atau RSA 3072+) dan simpan seperti §2.
2. Siapkan jendela: perangkat akan gagal heartbeat dan masuk `REENROLL_REQUIRED` sampai
   re-enroll. Untuk armada, siapkan token/StageNow baru lebih dulu.
3. Ganti `CENDORYX_DEVICE_CLIENT_CA` + `CENDORYX_DEVICE_CA_CERT/KEY` ke CA baru, restart.
4. Bukti: enrollment + heartbeat mTLS perangkat baru lulus pada CA baru; perangkat lama
   ditolak (`401`) sampai re-enroll; `device_credential` lama tetap tercatat (audit) dan
   sertifikat baru tercatat dengan serial CA baru.
5. Catat di audit trail operasi (tiket) tanggal, alasan, dan serial CA lama/baru.

## 4. Rotasi Agent Server CA (pin agent)

Pin mengikat agent ke CA; mengganti CA tanpa mengirim pin baru akan mematikan transport
semua agent (fail-closed, disengaja). Prosedur dua tahap:

1. **Overlap**: buat CA baru, tetapi terus layani leaf dari CA baru **dan** pertahankan pin
   CA lama di payload provisioning; agent baru mendapat pin CA baru, agent lama tetap hidup.
   Karena pin mendukung maksimal 3 nilai (ADR 0042), masa overlap harus pendek.
2. **Cutover**: setelah semua perangkat diprovision ulang dengan pin CA baru, hentikan
   penerbitan leaf dari CA lama dan hapus pin lama dari template provisioning.
3. Bukti: `dev/e2e-emulator-mtls.ps1 -Serial <perangkat>` lulus dengan bundle TLS dari CA
   baru; probe dengan pin lama gagal (tanpa TOFU, tanpa fallback).

Rotasi leaf saja (tanpa ganti CA) aman kapan saja: ganti `CENDORYX_TLS_CERT/KEY`,
`restart`, lalu buktikan heartbeat perangkat masih `200` — pin CA tidak berubah.

## 5. Bukti cepat setelah setiap rotasi

```powershell
# server memuat material baru dan TLS hidup
curl.exe -sk https://127.0.0.1:18782/healthz

# rantai yang disajikan memuat CA yang benar (fullchain, bukan leaf saja)
openssl s_client -connect 127.0.0.1:18782 -showcerts </dev/null 2>/dev/null | grep -c "BEGIN CERTIFICATE"

# pin yang dikirim ke agent = SPKI CA baru
openssl x509 -in ca-baru.pem -pubkey -noout | openssl pkey -pubin -outform DER | openssl dgst -sha256 -binary | base64
```

Untuk perangkat fisik, jalankan harness mTLS penuh (`-Serial <serial>`); ia memeriksa
attestation, heartbeat mTLS, rekey, dan pencabutan sekaligus.

## 5b. Materi CA untuk deployment compose (`deploy/compose.prod.yml`)

Sejak 2026-11-20 compose produksi membuka **listener perangkat terpisah** (`CENDORYX_AGENT_LISTEN_ADDR=0.0.0.0:8443`,
dipublikasikan di `${CENDORYX_AGENT_BIND:-0.0.0.0}:${CENDORYX_AGENT_PORT:-8443}`) yang mengakhiri TLS dan
mTLS di dalam proses API, dan mewajibkan sertifikat klien (default fail-closed sejak file-mode dengan `CENDORYX_DEVICE_CLIENT_CA`; `CENDORYX_AGENT_REQUIRE_MTLS=1` boleh ditulis eksplisit).
Listener dashboard (8080) tetap HTTP polos di belakang proxy di host yang sama. API **menolak start**
bila file di bawah belum ada:

| File di `deploy/tls/` | Isi |
|---|---|
| `server-fullchain.pem` | leaf TLS server + rantai sampai Agent Server CA (yang dipin agent) |
| `server-key.pem` | kunci privat leaf |
| `device-ca.pem` | sertifikat Device Issuing CA (juga dipakai sebagai `CENDORYX_DEVICE_CLIENT_CA`) |
| `device-ca-key.pem` | kunci privat Device Issuing CA |

- File harus terbaca oleh uid **10001** di container (`chown 10001` atau mode `0640` dengan grup yang sesuai);
  `deploy/tls/` di-gitignore.
- URL server di payload provisioning/QR harus menunjuk ke listener perangkat (`https://<host>:8443`),
  dengan `server_spki_pins` = SPKI Agent Server CA (§5).
- `CENDORYX_AGENT_REQUIRE_MTLS=0` di `deploy/.env` menghidupkan kembali fallback bearer — hanya untuk lab.

## 6. Yang belum ada (jujur)

- Belum ada alat rotasi otomatis (script cutover pin) — prosedur ini manual dan sengaja
  konservatif.
- Belum ada pemantauan umur sertifikat di dashboard; sertifikat klien 30 hari + rekey
  otomatis menutupinya, tetapi CA jangka panjang perlu pengingat kalender.
- Kunci signing APK rilis (ADR 0037) mengikuti disiplin yang sama (§2) dan belum
  didokumentasikan terpisah.
