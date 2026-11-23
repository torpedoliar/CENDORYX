# Cendoryx License Server

Server Lisensi adalah produk terpisah bagi vendor untuk mengelola pelanggan, instalasi Cendoryx MDM, penerbitan dan pencabutan lisensi v2, kode aktivasi sekali pakai, penandatanganan permintaan offline, serta jejak audit.

## Binary & Build

- **Paket sumber:** `server/cmd/central`
- **Nama binary:** `cendoryx-license-server` (Linux) / `cendoryx-license-server.exe` (Windows)
- **Contoh build:**
  ```bash
  go build -buildvcs=false -ldflags "-X github.com/cendoryx/cendoryx/server/internal/buildinfo.Version=0.2.0" -o cendoryx-license-server ./cmd/central
  ```

## Konfigurasi

`cendoryx-license-server` menerima file bootstrap melalui flag `-config <path>` atau variabel lingkungan `CENDORYX_CENTRAL_CONFIG` (nilai environment menang atas file):

| Kunci | Wajib | Default | Keterangan |
|---|---|---|---|
| `CENDORYX_CENTRAL_DATABASE_URL` | Ya | — | URL koneksi PostgreSQL Server Lisensi |
| `CENDORYX_CENTRAL_MASTER_KEY` | Ya | — | Kunci AES-256 base64 (32 byte) untuk menyegel kunci otoritas & seed TOTP |
| `CENDORYX_CENTRAL_LISTEN_ADDR` | Tidak | `127.0.0.1:18800` | Alamat dan port HTTP listener |
| `CENDORYX_CENTRAL_ALLOWED_ORIGINS` | Tidak | `""` | Daftar origin CORS/CSRF tambahan (dipisah koma) |
| `CENDORYX_CENTRAL_TRUST_PROXY` | Tidak | `0` | Jumlah reverse proxy tepercaya untuk `X-Forwarded-For` (`0–5`) |
| `CENDORYX_CENTRAL_COOKIE_SECURE` | Tidak | `0` | Paksa atribut `Secure` pada cookie sesi (`1` di balik HTTPS proxy) |
| `CENDORYX_CENTRAL_SESSION_HOURS` | Tidak | `8` | Lama sesi operator dalam jam (`1–72`) |

## Bootstrap Operator Pertama

Setiap akun operator mewajibkan 2FA (TOTP RFC 6238). Untuk instalasi tanpa wizard (Task 12), operator pertama dapat dibuat lewat CLI:

```bash
cendoryx-license-server -config /etc/cendoryx/license-server.conf bootstrap-operator \
  --email ops@cendoryx.example \
  --name "Vendor Owner" \
  --role owner \
  --password "<kata-sandi-minimal-12-karakter>"
```

Perintah tersebut mencetak rahasia TOTP Base32 dan URI `otpauth://` satu kali untuk didaftarkan ke aplikasi authenticator.

## Peran RBAC Operator

| Peran | Hak Akses |
|---|---|
| `viewer` | Membaca dashboard, pelanggan, instalasi, kode aktivasi, kunci publik otoritas, dan log audit |
| `operator` | Semua hak `viewer`, ditambah mengelola pelanggan, kode aktivasi, menerbitkan/memperpanjang/mengubah/mencabut lisensi, serta menandatangani permintaan lisensi offline |
| `owner` | Semua hak `operator`, ditambah mengelola akun operator (`POST/PATCH /v1/operators`, reset 2FA) dan rotasi kunci otoritas |

## Keamanan & Penyimpanan Kunci

- **Kunci Otoritas:** Saat pertama start, Server Lisensi menghasilkan pasangan kunci Ed25519 (`k1`, dan `k2`, dst. saat rotasi). Kunci privat dienkripsi AES-256-GCM memakai `internal/secretbox` dengan label `license_authority/<key_id>` sebelum disimpan ke `license_authority_key`.
- **Sesi & CSRF:** Cookie `cendoryx_license_session` bertanda `HttpOnly`, `SameSite=Strict`, terikat ke token acak 256-bit yang di-hash SHA-256 di database. Mutasi memeriksa header `Origin` terhadap host permintaan atau `CENDORYX_CENTRAL_ALLOWED_ORIGINS`.
- **Throttling Login:** Menggunakan `auth.DefaultLoginPolicy` (5 gagal dalam 1 jam → kunci bertingkat 1–15 menit) ditambah pembatas per alamat klien.

## Permukaan API

### Kesehatan & Versi
- `GET /healthz`, `GET /readyz`, `GET /v1/version`

### Autentikasi & Operator
- `POST /v1/auth/login` (`email`, `password`, `totp_code`)
- `POST /v1/auth/logout`
- `GET /v1/auth/me`
- `GET /v1/operators`, `POST /v1/operators`, `PATCH /v1/operators/{id}` (khusus `owner`)

### Pelanggan, Kode Aktivasi, Lisensi, Audit (UI / Operator)
- `GET /v1/customers`, `POST /v1/customers`, `PATCH /v1/customers/{id}`
- `GET /v1/activation-codes`, `POST /v1/activation-codes`, `POST /v1/activation-codes/{id}/revoke`
- `GET /v1/installations`, `GET /v1/installations/{id}`
- `POST /v1/installations/{id}/licenses` (terbitkan / perpanjang / ubah seat & edisi, termasuk `perpetual` + `maintenance_months`)
- `POST /v1/licenses/{id}/revoke` (`reason`)
- `POST /v1/offline/sign` (verifikasi tanda tangan permintaan offline instalasi → kembalikan file lisensi v2 bertanda tangan)
- `GET /v1/authority-keys`, `POST /v1/authority-keys/rotate`
- `GET /v1/audit`

### API Instalasi Cendoryx (Tertandatangani Kunci Ed25519 Instalasi)
- `POST /v1/installations/activate`
  - Payload JSON: `activation_code`, `instance_id`, `public_key` (base64 Ed25519 32 byte), `key_fingerprint` (64-hex SHA-256), `name`, `platform`, `region`, `server_version`, `timestamp`, dan `signature` (Ed25519 atas canonical JSON payload aktivasi tanpa `signature`).
  - Memverifikasi tanda tangan dengan `public_key`, mencocokkan `key_fingerprint`, menukarkan kode aktivasi secara atomik (sekali pakai), mendaftarkan/mengikat instalasi ke pelanggan, dan mengembalikan file lisensi v2 bertanda tangan kunci otoritas.
- `POST /v1/installations/checkin`
  - Payload JSON: `instance_id`, `key_fingerprint`, `server_version`, `agent_version`, `device_count`, `seats_used`, `license_state`, `timestamp`, dan `signature` (Ed25519 atas canonical JSON payload check-in tanpa `signature`).
  - Memverifikasi jendela waktu (±15 menit) dan tanda tangan terhadap kunci publik instalasi terdaftar. Mencatat peringatan identitas ganda apabila fingerprint tidak cocok atau terjadi perpindahan alamat IP drastis berulang dalam selang singkat.
  - Mengembalikan status instalasi, file lisensi v2 aktif terbaru (bila ada), status pencabutan (`revoked`, `revoked_at`, `revoked_reason`), serta metadata `latest_release` (placeholder hingga Task 15).
