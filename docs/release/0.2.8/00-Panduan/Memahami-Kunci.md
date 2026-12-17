# Memahami kunci: r1, k1, dan m1

Tiga kunci berbeda dipakai untuk tiga hal berbeda. Mencampurnya adalah penyebab paling umum "lisensi ditolak".

| Kunci | ID | Dipakai untuk | Siapa yang memegang |
|---|---|---|---|
| Rilis | `r1` | menandatangani manifest rilis (bundle) | vendor |
| Otoritas lisensi | `k1` | menandatangani lisensi pelanggan | License Server (+ recovery pack) |
| Peta | `m1` | menandatangani paket peta Indonesia | vendor (kunci privat tidak pernah dikirim) |

## k1 pada paket standar 0.2.8

Binary MDM menanam k1 saat build (`CENDORYX_EMBEDDED_LICENSE_KEYS`, lihat
`deploy/lib/license-keys.ps1` dan `server/internal/license/keyring.go`). Pada paket standar ini,
base64 k1 berawalan **`8G7Y`**. Lisensi hanya diterima bila ditandatangani License Server yang
kunci otoritasnya ada di ring itu.

Aturan:

1. **MDM dan License Server satu rilis.** Pakai MDM dan License Server dari paket 0.2.8 yang sama.
   Recovery pack yang dipulihkan di wizard License Server juga harus pack dari kunci yang sama.
2. Lisensi dari kunci lain ditolak dengan pesan `license key_id is not trusted by this binary`
   (`server/internal/license/license.go`).
3. `CENDORYX_LICENSE_PUBLIC_KEY` di `cendoryx.conf` **diabaikan** binary rilis
   (`override_ignored: true` di `GET /v1/license`); jangan mengandalkannya untuk mengganti kunci.

## Cara memeriksa tanpa membuka rahasia

- MDM: `GET /v1/license` menampilkan `key_id` lisensi aktif dan `override_ignored`.
- License Server: login owner, tab **Kunci Otoritas** (`Kunci Publik Otoritas`): cocokkan `Key ID`
  dan beberapa karakter awal kunci publik.
- Jangan pernah menyalin kunci penuh, apalagi kunci privat, ke tiket, chat, atau dokumen.

## m1 (peta) dan r1 (manifest)

- Kunci peta publik dibawa installer dan ditulis ke `CENDORYX_MAP_PUBLIC_KEY` hanya bila belum ada;
  tidak pernah diambil dari folder paket.
- Manifest rilis diverifikasi dengan `release-signing.pub` (`50-Manifest/`); lihat
  `50-Manifest/70-Memahami-Manifest-dan-Tanda-Tangan.md`.
