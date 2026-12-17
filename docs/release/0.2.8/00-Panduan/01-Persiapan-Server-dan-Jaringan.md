# Persiapan server dan jaringan

Lakukan sebelum menyentuh installer. Satu formulir terisi menghemat banyak salah ketik nanti.

## 1. Formulir data instalasi

Isi dulu, simpan di tempat aman. **Jangan tulis kata sandi di sini.**

| No | Data | Contoh | Isian Anda |
|---|---|---|---|
| 1 | IP server Cendoryx | 10.0.0.10 | |
| 2 | Sistem operasi server | Windows Server 2022 / Ubuntu 24.04 / Docker | |
| 3 | IP reverse proxy | 10.0.0.2 | |
| 4 | Domain dashboard | mdm.perusahaan.com | |
| 5 | Domain perangkat | mdm-agent.perusahaan.com | |
| 6 | Port dashboard | 8080 | |
| 7 | Port perangkat | 8443 | |
| 8 | Nama organisasi | PT Contoh | |
| 9 | Nama site pertama | Pabrik Sidoarjo | |
| 10 | Zona waktu | Asia/Jakarta | |
| 11 | Grup perangkat pertama | Scanner Gudang | |
| 12 | Nama admin pertama | Budi Santoso | |
| 13 | Email admin pertama | it@perusahaan.com | |
| 14 | Server SMTP (opsional) | smtp.perusahaan.com:587 | |
| 15 | Lokasi backup di luar server | NAS \\nas01\backup-mdm | |
| 16 | Kunci otoritas k1 milik License Server vendor (catatan) | fingerprint 53e39545...; Paket Pemulihan disimpan offline (lihat Memahami-Kunci.md) | |
| 17 | Port License Server (bila ada) | 18800 | |

Nilai 8080/8443/18800 adalah bawaan; port lain boleh selama bebas.

## 2. Server

| Hal | Minimum | Catatan |
|---|---|---|
| OS | Windows Server x64, Ubuntu 22.04/24.04, Debian 12, atau host Docker | Keluarga RHEL best effort di installer Linux |
| CPU/RAM/disk | 4 vCPU, 8 GB RAM, SSD 100 GB | untuk sekitar 1.000 perangkat |
| IP | statis | jangan DHCP |
| Akun | Administrator / `sudo` | installer butuh hak penuh |

PostgreSQL **disertakan** installer (Windows MSI dan Linux) atau image `postgres:16` di Docker:
tidak perlu memasang database sendiri.

## 3. Jaringan dan port

| Port | Layanan | Siapa yang boleh menghubungi |
|---|---|---|
| 8080 (bawaan) | dashboard MDM / API admin (HTTP polos) | hanya reverse proxy (atau loopback) |
| 8443 (bawaan) | jalur agen perangkat (TLS + mTLS + SPKI pin) | perangkat, atau reverse proxy L4 passthrough |
| 18800 (bawaan) | License Server (khusus vendor) | hanya reverse proxy/operator |
| 54329 / 54330 | PostgreSQL lokal MDM / License Server | loopback saja, otomatis |

- Jangan membuka 8080 ke internet. Dashboard harus lewat HTTPS reverse proxy.
- Port 8443 **tidak** boleh diterminasi TLS oleh proxy HTTP; proxy harus passthrough L4.
- Cek port bentrok: Windows `netsh int ipv4 show excludedportrange protocol=tcp`; Linux
  `ss -ltnp | grep -E ':8080|:8443|:18800'`.

## 4. Domain dan DNS

Dua A-record mengarah ke **IP reverse proxy**, bukan server Cendoryx:

- `mdm.perusahaan.com` -> proxy HTTP(S) -> `IP_SERVER:8080`
- `mdm-agent.perusahaan.com` -> proxy TCP passthrough -> `IP_SERVER:8443`

Uji: `nslookup mdm.perusahaan.com` dan `nslookup mdm-agent.perusahaan.com`.

## 5. Yang harus disiapkan di laptop IT

- [ ] PowerShell (Windows) dan browser Chrome/Edge.
- [ ] WinSCP/`scp` bila server Linux.
- [ ] `adb` (Android SDK Platform-Tools) untuk perangkat Android.
- [ ] Kabel USB data.
- [ ] Aplikasi authenticator (Google/Microsoft Authenticator) untuk 2FA.
- [ ] Kode aktivasi lisensi dari vendor (boleh menyusul).

## 6. Perangkat uji

- [ ] Minimal 1 handheld Android yang boleh di-reset pabrik.
- [ ] Satu PC Windows bila memakai agen Windows.

## 7. Informasi yang TIDAK boleh disiapkan di sini

Jangan membuka, menyalin, atau menyimpan kunci privat, keystore, passphrase, recovery pack, atau
token di formulir atau folder rilis. Itu hanya dipegang operator berwenang di tempat terpisah.

Kalau gagal: server belum bisa dijangkau perangkat -> periksa subnet Wi-Fi/lan, firewall, dan apakah
device memang diarahkan ke port 8443, bukan 8080.
