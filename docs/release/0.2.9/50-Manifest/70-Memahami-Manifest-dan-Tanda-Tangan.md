# Memahami manifest dan tanda tangan rilis

Sumber: `server/cmd/release/main.go`, `server/internal/release/`, `deploy/build-signed-release.ps1`,
`docs/runbooks/release-and-update.md`, `docs/runbooks/release-keys.md`.

## 1. Tiga kunci berbeda

| Kunci | ID | Dipakai untuk | Dipegang |
|---|---|---|---|
| Rilis | `r1` | menandatangani manifest rilis (bundle) | vendor |
| Lisensi/otoritas | `k1` | menandatangani lisensi pelanggan | License Server (+ recovery pack) |
| Peta | `m1` | menandatangani paket peta Indonesia | vendor (kunci privat tidak pernah dikirim) |

Menandatangani manifest rilis dengan `r1` tidak membuat lisensi diterima: lisensi diperiksa dengan `k1`
yang tertanam di MDM. Peta diperiksa server dengan `CENDORYX_MAP_PUBLIC_KEY` (`m1`).

## 2. Isi manifest

`cendoryx-0.2.9.manifest.json` (dan versi license-server) memuat metadata rilis dan daftar artifact:
nama berkas, ukuran, SHA-256, jenis (`msi`, `linux`, `android`, `docker`, ...), serta info Android
(`version_code`, `version_name`, `signature_checksum`). Manifest ditandatangani Ed25519; kunci publik
`r1` ada di `release-signing.pub`.

## 3. Memverifikasi secara offline

Dengan `release-cli.exe` (folder `50-Manifest/`) atau dari source:

```powershell
.\release-cli.exe verify -manifest .\cendoryx-0.2.9.manifest.json -dir .\bundle-cendoryx-0.2.9 -pub .\release-signing.pub
```

```bash
cd server
go run ./cmd/release verify -manifest ../cendoryx-0.2.9.manifest.json -dir ../bundle-cendoryx-0.2.9 -pub ../release-signing.pub
```

`-pub` menerima `<key_id>:<base64>` atau path berkas `.pub`. Hasil yang benar: setiap artifact cocok
ukuran dan SHA-256, tanda tangan valid.

## 4. Dipakai untuk apa

- Updater (dari web) mengunduh bundle dari License Server lalu memverifikasi tanda tangan dan SHA-256
  setiap artifact sebelum menerapkan.
- Arsip Docker offline belum bisa dipakai jalur web updater karena manifest memakai referensi
  `repo@sha256`, bukan tag image lokal hasil `docker load`.
- `SHA256SUMS.txt` per folder adalah pemeriksaan cepat untuk salinan media; manifest bertanda tangan
  adalah bukti asal. Keduanya bisa berbeda setelah folder disalin ulang - manifest adalah acuan.

## 5. Kalau verifikasi gagal

| Pesan | Arti | Solusi |
|---|---|---|
| `signature` tidak valid | manifest bukan dari vendor atau rusak | unduh ulang dari sumber resmi |
| `checksum mismatch` | berkas berbeda dari manifest | salin ulang berkas; jangan pakai |
| `missing artifact` | folder tidak lengkap | ambil dari paket resmi |

Jangan pernah mengedit manifest atau `SHA256SUMS.txt` agar cocok.
