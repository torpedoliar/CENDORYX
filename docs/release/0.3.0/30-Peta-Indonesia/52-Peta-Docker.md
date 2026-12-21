# Pemasangan peta Indonesia: Docker

Sumber: `deploy/docker-install-maps.sh`, `deploy/docker-install-maps.ps1`,
`deploy/compose.prod.yml`, `deploy/.env.example`.

Peta disimpan di volume Docker `cendoryx_maps`, dipasang **read-only** di layanan `api` pada
`/var/lib/cendoryx/maps`. Peta tidak pernah masuk ke image atau tarball. Stack License Server tidak
memakai peta sama sekali.

## 1. Prasyarat

- Stack MDM sudah berjalan (`docker compose ... ps` menampilkan `api`).
- `.env` berisi `CENDORYX_API_IMAGE` (skrip memakai image api yang ada untuk menyalin).
- Paket peta utuh di media lokal.

## 2. Pasang

Dari folder `deploy/`:

```bash
./docker-install-maps.sh /media/peta/package
# atau:
MAPS_SRC=/media/peta/package ./docker-install-maps.sh
```

Dari Windows (PowerShell, host Docker):

```powershell
pwsh -File deploy/docker-install-maps.ps1 -Path E:\Peta\package
```

Tanpa argumen, skrip mencari paket di folder `deploy/` (`Peta-Indonesia/package`, lalu `peta/package`).

Yang dilakukan: verifikasi paket -> bandingkan dengan versi di volume (sama/lebih baru dilewati) ->
salin ke staging -> verifikasi ulang -> tar ke volume sebagai root, `chown 10001:10001`,
izin `u=rwX,go=rX` -> isi `CENDORYX_MAP_PUBLIC_KEY` di `.env` dari `map-public-key.txt` bila kosong ->
`docker compose up -d --no-build api`.

## 3. Update berikutnya

Skrip yang sama; bila volume sudah berisi paket versi sama/lebih baru, skrip keluar tanpa mengubah
apa pun. `docker-update.sh` tidak menyentuh volume peta.

## 4. Verifikasi berhasil

```bash
docker compose --env-file .env -f compose.prod.yml ps api
grep CENDORYX_MAP .env
docker run --rm -v "$(docker volume ls -q | grep cendoryx_maps | head -1):/maps:ro" --entrypoint sh "$(grep '^CENDORYX_API_IMAGE=' .env | cut -d= -f2)" -c 'head -c 300 /maps/manifest.json'
curl -fsS http://127.0.0.1:8080/readyz
```

Lalu login dashboard: peta tampil setelah muat ulang; `GET /v1/maps/config` = `ready`.

## 5. Kalau gagal

| Gejala | Penyebab | Solusi |
|---|---|---|
| `no api container found; start the stack first` | stack belum jalan | `docker compose ... up -d` dulu |
| `CENDORYX_API_IMAGE is not set` | `.env` belum diisi | isi image api |
| `CENDORYX_MAP_PUBLIC_KEY is empty` | `map-public-key.txt` tidak ada di folder deploy | salin dari tarball Linux/rilis, atau isi manual dari vendor |
| `staged copy does not match the manifest` | disk penuh / paket rusak | cek ruang, salin ulang paket |
| Peta tidak tampil | kunci kosong atau tanda tangan tidak cocok | isi kunci m1 yang benar, restart api |
| `env file permissions ... too open` | `.env` 644 | `chmod 600 .env` |

Setelah pindah versi peta, cukup muat ulang dashboard (api sudah di-restart oleh skrip).
