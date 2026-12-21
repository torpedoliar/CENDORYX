# Daftar agent Android (MDM Docker)

Sama dengan `10-Instalasi-MDM/Linux/22-Daftar-Agent-Android.md`; hanya catatan Docker yang berbeda.

## 1. Prasyarat khusus Docker

- Port perangkat dipublikasikan: `CENDORYX_AGENT_BIND` dan `CENDORYX_AGENT_PORT` di `.env`
  (bawaan `127.0.0.1:8443`). Bila perangkat harus menghubungi langsung, setel
  `CENDORYX_AGENT_BIND=0.0.0.0` (atau IP LAN) dan batasi dengan firewall.
- `CENDORYX_AGENT_PUBLIC_URL` dan `CENDORYX_AGENT_SPKI_PINS` diisi (dipakai QR dan token).
- APK agent diunggah dari dashboard (tersimpan di volume `cendoryx_apk`, bertahan saat update).

## 2. Langkah

1. Unggah APK 0.3.0 di **Pengaturan instalasi → APK Agent**.
2. **Pendaftaran** → pilih grup, masa berlaku, maksimum perangkat (opsional Wi-Fi) → **Terbitkan token**.
3. Reset pabrik perangkat, buka pembaca QR di layar sambutan, pindai QR.
4. Tunggu **Perangkat siap**.

## 3. Verifikasi

- `docker compose --env-file .env -f compose.prod.yml logs --tail 50 api` tanpa error pendaftaran.
- Perangkat muncul di dashboard dengan heartbeat terbaru.

## 4. Rollback

Cabut token (perangkat terdaftar tetap terkelola). Reset perangkat lalu ulangi.

## 5. Kalau gagal

| Gejala | Penyebab | Solusi |
|---|---|---|
| Perangkat tidak bisa menghubungi 8443 | bind loopback | setel `CENDERYX_AGENT_BIND`/`CENDORYX_AGENT_PORT` dan buka firewall |
| Agent tidak terunduh | APK belum diunggah / alamat salah | unggah APK; cek `CENDORYX_AGENT_PUBLIC_URL` |
| Sertifikat ditolak | proxy memutus TLS | passthrough L4 |
| `401/403` | kredensial dicabut | daftar ulang |

Setelah mengubah `.env`, jalankan ulang `docker compose ... up -d api` agar port/alamat baru berlaku.
