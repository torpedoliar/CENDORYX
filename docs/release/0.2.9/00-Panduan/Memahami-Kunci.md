# Memahami kunci: r1, k1, dan m1

Tiga kunci berbeda dipakai untuk tiga hal berbeda. Mencampurnya adalah penyebab paling umum "lisensi ditolak".

| Kunci | ID | Dipakai untuk | Siapa yang memegang |
|---|---|---|---|
| Rilis | `r1` | menandatangani manifest rilis (bundle) | vendor |
| Otoritas lisensi | `k1` | menandatangani lisensi pelanggan | License Server (+ recovery pack) |
| Peta | `m1` | menandatangani paket peta Indonesia | vendor (kunci privat tidak pernah dikirim) |

## k1 pada paket standar 0.2.9: kunci otoritas milik License Server vendor

Binary MDM menanam k1 saat build (`CENDORYX_EMBEDDED_LICENSE_KEYS`, lihat
`deploy/lib/license-keys.ps1` dan `server/internal/license/keyring.go`). Pada paket standar ini yang
tertanam hanya **satu** kunci: **kunci otoritas k1 milik License Server vendor**
(`https://license-cendoryx.santos.co.id`), fingerprint **`53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`**
(awal `53e39545...`; = SHA-256 dari teks `k1:<kunci publik>`, ditampilkan di
`GET /v1/authority/info` License Server, di menu **Keamanan**, dan di **Pelanggan → detail → tab Kode**). Lisensi hanya diterima bila
ditandatangani License Server yang kunci otoritasnya sama dengan yang tertanam itu.

### Aturan penting

1. **Kunci License Server HARUS dijaga.** License Server baru membuat kunci acak pada start pertama
   di database kosong. MDM hanya mempercayai kunci yang tertanam saat build, jadi kunci itu tidak
   bisa diganti di sisi MDM. **Segera setelah setup License Server selesai, ekspor Paket Pemulihan**
   (tab **Pengaturan** -> **Paket Pemulihan Terenkripsi** -> **Unduh Paket Pemulihan**) dan simpan
   **offline** (frasa sandi terpisah dari berkasnya). **Kehilangan kunci ini = semua MDM harus dibangun
   ulang** dengan kunci baru dan disebar ulang; tidak ada jalan lain.
2. **License Server cadangan atau pengganti** (server rusak, pindah host, DR): pasang License Server
   baru, lalu di wizard setup pilih **Opsi B: Pulihkan dari Paket Pemulihan Lama (DR)** dan tempel
   Paket Pemulihan beserta frasa sandinya. Opsi B hanya ada **sebelum wizard setup selesai**; setelah
   selesai, kunci tidak bisa diganti dengan memulihkan pack. Jangan memilih Opsi A (kunci baru).
3. **Jangan wipe atau Purge License Server produksi** (`PURGE=1` pada uninstall MSI, `-Purge`,
   hapus volume Docker, `DROP`/kosongkan database). Database kosong = kunci acak baru = MDM yang
   sudah terpasang tidak cocok lagi. Backup database tanpa Paket Pemulihan tidak menggantikan
   langkah (1). Jangan memakai rotasi kunci atau rekey tanpa memahami akibatnya pada MDM terpasang.
4. **Registrasi atau lisensi ditolak "kunci otoritas tidak dipercaya"**
   (`license key_id is not trusted by this binary`):
   - Ambil fingerprint License Server: `GET https://license-cendoryx.santos.co.id/v1/authority/info`
     (atau menu **Keamanan** di License Server).
   - Bandingkan dengan fingerprint paket ini: `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`.
   - Bandingkan juga kunci yang tertanam di biner MDM (`strings cendoryx | grep -o 'k1:[A-Za-z0-9+/=]*'`;
     harus `k1:39SvOY3/BPNT4wW/Sv1wRk+R+d93yc7E/VEMaL4zBuc=`).
   - Sama = masalah lain (jam, lisensi kedaluwarsa). Berbeda = License Server memakai kunci lain:
     pulihkan Paket Pemulihan yang benar (aturan 2), atau bangun ulang MDM dengan kunci License Server
     saat ini (bagian vendor).
5. **MDM dan License Server dari paket 0.2.9 yang sama** (kunci publik di atas milik License Server
   vendor, bukan kunci MDM).
6. `CENDORYX_LICENSE_PUBLIC_KEY` di `cendoryx.conf` **diabaikan** binary rilis
   (`override_ignored: true` di `GET /v1/license`); jangan mengandalkannya untuk mengganti kunci.

## Cara memeriksa tanpa membuka rahasia

- MDM: `GET /v1/license` menampilkan `key_id` lisensi aktif dan `override_ignored`.
- License Server: login owner, menu **Keamanan** (`Kunci Publik Otoritas`): cocokkan `Key ID`
  dan beberapa karakter awal kunci publik.
- Jangan pernah menyalin kunci penuh, apalagi kunci privat, ke tiket, chat, atau dokumen.

## m1 (peta) dan r1 (manifest)

- Kunci peta publik dibawa installer dan ditulis ke `CENDORYX_MAP_PUBLIC_KEY` hanya bila belum ada;
  tidak pernah diambil dari folder paket.
- Manifest rilis diverifikasi dengan `release-signing.pub` (`50-Manifest/`); lihat
  `50-Manifest/70-Memahami-Manifest-dan-Tanda-Tangan.md`.
