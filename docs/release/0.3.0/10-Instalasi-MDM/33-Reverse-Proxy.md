# Reverse proxy dan DNS

Dua jalur, dua perlakuan berbeda. Ganti contoh IP/domain dengan isian formulir Anda.

| Domain | Jenis proxy | Tujuan | TLS |
|---|---|---|---|
| `mdm.perusahaan.com` | HTTP(S) proxy | `IP_SERVER:8080` (dashboard/API admin) | diterminasi di proxy (HTTPS publik) |
| `mdm-agent.perusahaan.com` | TCP/L4 passthrough | `IP_SERVER:8443` (jalur agen) | **tidak** diterminasi proxy |

Docker: dashboard yang benar adalah port web `8902` (nginx yang juga mem-proxy `/v1`), bukan 8080,
kecuali Anda sengaja memakai API langsung.

## 1. DNS

Buat dua A-record mengarah ke **IP reverse proxy**, bukan ke server Cendoryx:

```text
mdm.perusahaan.com        A  10.0.0.2
mdm-agent.perusahaan.com  A  10.0.0.2
```

Uji: `nslookup mdm.perusahaan.com` dan `nslookup mdm-agent.perusahaan.com`.

## 2. Zoraxy

1. **HTTP Proxy → Add Proxy Rule**: domain `mdm.perusahaan.com` → target `10.0.0.10:8080`.
   Aktifkan TLS/HTTPS, WebSocket, dan "Refresh timeout on activity".
2. **Stream Proxy → TCP**: listen `:8443` → `10.0.0.10:8443` (passthrough; TLS TIDAK diputus).

## 3. Nginx Proxy Manager

1. **Proxy Hosts → Add**: domain `mdm.perusahaan.com`, scheme `http`, host `10.0.0.10`, port `8080`.
   Centang **Websockets Support**, pasang SSL, dan di tab Advanced: `proxy_read_timeout 3600s;`.
2. **Streams → Add**: incoming `8443` → host `10.0.0.10`, port `8443`, protokol TCP.

## 4. Caddy (contoh di repo)

Contoh lengkap: `deploy/caddy/Caddyfile.example` (disalin ke paket Docker sebagai `caddy/`).
Ringkasnya: `reverse_proxy 127.0.0.1:8080` untuk dashboard; 8443 dibiarkan langsung/passthrough
(mis. modul caddy-l4 tanpa blok `tls`).

## 5. Proxy tepercaya di dashboard

Setelah proxy jalan, isi di MDM **Pengaturan → Jaringan → Proxy tepercaya (IP atau CIDR)**
(mis. `127.0.0.1/32` bila proxy satu host, atau `10.0.0.2`). Tanpa itu, cookie HTTPS dan IP klien
tidak dipercaya (rate limiter login bisa menganggap semua admin satu IP).

## 6. Verifikasi

```powershell
Test-NetConnection mdm-agent.perusahaan.com -Port 8443   # TcpTestSucceeded: True
```

- Browser: `https://mdm.perusahaan.com` menampilkan halaman Cendoryx.
- Perangkat Android bisa mendaftar lewat `mdm-agent.perusahaan.com:8443`.

## 7. Kalau gagal

| Gejala | Penyebab | Solusi |
|---|---|---|
| Dashboard error 502 | proxy menunjuk port salah | arahkan ke 8080 (atau 8902 untuk Docker web) |
| Perangkat gagal TLS | proxy menerminasi TLS di 8443 | ubah ke TCP passthrough |
| Login terus terlempar/logout | cookie secure/proxy tidak dipercaya | isi trusted proxies; pastikan X-Forwarded-Proto https |
| Websocket gagal | dukungan WS tidak aktif | aktifkan WebSocket di proxy |
