# Memverifikasi paket

Verifikasi cepat sebelum memasang apa pun. Tidak pernah menyalin atau mencetak kunci rahasia.

## 1. SHA-256 berkas

Windows:

```powershell
Get-FileHash -Algorithm SHA256 .\cendoryx-server-0.2.8-x64.msi
Get-Content .\SHA256SUMS.txt
```

Linux/macOS:

```bash
cd <folder-berisi-berkas>
sha256sum -c SHA256SUMS.txt
```

Setiap folder (termasuk `01-INSTALLER/`) punya `SHA256SUMS.txt` sendiri (format GNU `<hash> *<nama>`), dibuat perakit
langsung dari berkas nyata. `80-Verifikasi/SHA256SUMS.txt` mencakup dokumen di pohon rilis.

## 2. Manifest bertanda tangan (bukti asal)

```powershell
.\release-cli.exe verify -manifest .\cendoryx-0.2.8.manifest.json -dir .\bundle-cendoryx-0.2.8 -pub .\release-signing.pub
```

Lihat `50-Manifest/70-Memahami-Manifest-dan-Tanda-Tangan.md`. Manifest adalah acuan; `SHA256SUMS.txt`
hanya untuk salinan media.

## 2a. Berkas di `50-Manifest/` (dibuat perakit dari berkas nyata)

<!-- CHECKSUM-TABLE:start -->
| Berkas | Ukuran (byte) | SHA-256 |
|---|---|---|
<!-- CHECKSUM-TABLE:end -->


## 3. Kunci: cocokkan tanpa membuka isinya

| Yang diperiksa | Di mana |
|---|---|
| k1 MDM vs License Server | fingerprint kunci otoritas License Server (`GET /v1/authority/info` atau tab **Kunci Otoritas**) harus `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152` (awal `53e39545...`), sama dengan k1 tertanam di biner MDM; `key_id` lisensi aktif di `GET /v1/license` MDM. Bila berbeda: `00-Panduan/Memahami-Kunci.md` aturan 4 |
| kunci peta m1 | terisi di `cendoryx.conf` / `.env` sebagai `CENDORYX_MAP_PUBLIC_KEY`; tidak diambil dari folder paket |
| kunci rilis r1 | `release-signing.pub`; dipakai verifikasi manifest |

Jangan pernah menyalin kunci penuh, apalagi kunci privat, ke dokumen, tiket, atau chat. Cukup `key_id`
dan beberapa karakter awal.

## 4. Integritas paket peta

Paket peta diverifikasi installer (manifest + SHA-256 tiap aset) dan server (tanda tangan m1 saat
melayani). Pemeriksaan manual cepat:

```powershell
Get-FileHash -Algorithm SHA256 .\Peta-Indonesia\package\basemap.pmtiles
# cocokkan dengan "pmtiles_sha256" di package\manifest.json
```

## 5. Kalau gagal

| Gejala | Arti | Solusi |
|---|---|---|
| hash tidak sama | berkas rusak/berbeda | salin ulang dari sumber resmi |
| `signature` manifest tidak valid | bukan dari vendor | jangan dipakai |
| `sha256sum -c` gagal satu berkas | salinan tidak lengkap | unduh ulang berkas itu |
| peta ditolak server | tanda tangan tidak cocok m1 | paket resmi saja |
