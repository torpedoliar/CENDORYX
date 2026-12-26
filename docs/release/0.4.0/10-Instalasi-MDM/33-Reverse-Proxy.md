# Reverse proxy dan DNS

Panduan ini terbagi menjadi dua bagian: ringkasan sederhana untuk administrator non-jaringan, serta contoh pengaturan teknis untuk **tim jaringan**. Anda memerlukan pengaturan ini agar dashboard web Cendoryx bisa dibuka dengan aman lewat alamat `https://...` (gembok hijau di peramban), sekaligus agar perangkat Android dan Windows bisa terhubung tanpa gagal keamanan.

## Bagian 1 — Penjelasan untuk pembaca awam

### Mengapa reverse proxy dibutuhkan?

Bayangkan *reverse proxy* sebagai resepsionis di pintu depan kantor perusahaan Anda. Tanpa resepsionis, semua orang harus menghafal alamat IP dan nomor pintu internal server. Dengan *reverse proxy*:
- **Jalur dashboard admin (`mdm.perusahaan.com`):** resepsionis menerima tamu lewat jalur terenkripsi HTTPS, memasang sertifikat keamanan resmi (gembok aman), lalu meneruskannya ke pintu internal server Cendoryx (`8080`, atau `8902` bila memakai Docker).
- **Jalur perangkat (`mdm-agent.perusahaan.com`):** resepsionis hanya meneruskan paket terenkripsi **apa adanya tanpa membukanya** (*TCP/L4 passthrough*) ke pintu `8443`. **Peringatan penting:** jika *reverse proxy* membuka enkripsi TLS di port `8443`, sertifikat asli milik perangkat (*mTLS*) tidak sampai ke server Cendoryx dan semua perangkat akan ditolak.

### Siapa yang mengerjakannya dan apa yang perlu Anda minta?

Pengaturan DNS, sertifikat HTTPS, router, dan *reverse proxy* biasanya dikerjakan oleh **tim jaringan atau infrastruktur**. Jika itu bukan tugas Anda, kirimkan permintaan berikut beserta data dari formulir `../00-Panduan/01-Persiapan-Server-dan-Jaringan.md`:
1. Dua nama domain (*A-record* DNS) yang keduanya diarahkan ke **IP *reverse proxy*** (bukan IP server Cendoryx): satu untuk dashboard (contoh: `mdm.perusahaan.com`) dan satu untuk perangkat (contoh: `mdm-agent.perusahaan.com`).
2. Aturan *reverse proxy* HTTP(S) untuk domain dashboard menuju `IP_SERVER:8080` (atau `8902` bila menggunakan Docker), dengan HTTPS, dukungan WebSocket (untuk fitur lihat layar), dan waktu tunggu koneksi yang panjang aktif.
3. Aturan *reverse proxy* TCP *passthrough* (L4) tanpa terminasi TLS untuk domain perangkat port `8443` menuju `IP_SERVER:8443`.
4. Minta kembali **alamat IP internal *reverse proxy*** tersebut agar bisa Anda isikan di pengaturan Cendoryx.

Setelah tim jaringan selesai, uji dari komputer Windows Anda:
1. Klik tombol Start, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator**.
2. Jalankan perintah berikut (ganti `mdm-agent.perusahaan.com` dengan domain perangkat perusahaan Anda):

```powershell
Test-NetConnection mdm-agent.perusahaan.com -Port 8443   # TcpTestSucceeded: True
```

Keluaran yang benar memuat baris `TcpTestSucceeded : True`. Jika tertulis `False`, artinya jalur port `8443` masih terblokir firewall atau salah arah; sampaikan hasilnya ke tim jaringan.

3. Buka `https://mdm.perusahaan.com` (ganti dengan domain dashboard Anda) di peramban. Halaman login atau wizard Cendoryx harus tampil tanpa peringatan sertifikat berbahaya.
4. Uji pula satu perangkat Android agar bisa mendaftar melalui `mdm-agent.perusahaan.com:8443`.

### Mengisi alamat proxy tepercaya di dashboard MDM

Setelah proxy aktif dan Anda masuk ke dashboard MDM, buka menu **Pengaturan**, pilih **Server**, lalu **Jaringan**, lalu isi kolom proxy tepercaya (**Proxy tepercaya (IP atau CIDR)**) dengan alamat IP internal *reverse proxy* (misalnya `127.0.0.1/32` jika proxy satu mesin dengan MDM, atau `10.0.0.2`), dan tekan **Simpan**. Tanpa pengaturan ini, *cookie* HTTPS dan alamat IP asli pengguna tidak dipercaya sehingga pembatas percobaan login bisa menganggap semua admin berasal dari satu alamat IP yang sama.

---

## Bagian 2 — Contoh konfigurasi untuk tim jaringan

Bagian ini ditujukan bagi tim jaringan yang mengelola DNS dan *reverse proxy*. Ganti semua contoh alamat IP (`10.0.0.2` sebagai IP proxy, `10.0.0.10` sebagai IP server Cendoryx) dan nama domain sesuai data perusahaan.

| Domain | Jenis proxy | Tujuan | Perlakuan TLS |
|---|---|---|---|
| `mdm.perusahaan.com` | HTTP(S) proxy | `IP_SERVER:8080` (dashboard dan API admin) | Diterminasi di proxy (HTTPS publik) |
| `mdm-agent.perusahaan.com` | TCP/L4 *passthrough* | `IP_SERVER:8443` (jalur agen) | **Tidak** diterminasi di proxy |

Catatan khusus **Docker**: port web dashboard yang benar adalah `8902` (nginx bawaan yang juga meneruskan `/v1`), bukan `8080`, kecuali Anda memang sengaja mengakses API secara langsung.

Bila proxy di depan port `8443` memutus koneksi yang diam, setel batas waktunya minimal **300 detik**. Bila lebih pendek, perintah ke HP bisa terlambat.

<!-- MENUNGGU-UJI-AKHIR: batas waktu proxy -->

### 1. DNS

Buat dua *A-record* yang mengarah ke **IP *reverse proxy***, bukan IP server Cendoryx:

```text
mdm.perusahaan.com        A  10.0.0.2
mdm-agent.perusahaan.com  A  10.0.0.2
```

Uji propagasi DNS dengan `nslookup mdm.perusahaan.com` dan `nslookup mdm-agent.perusahaan.com`. Keduanya harus mengembalikan IP *reverse proxy*.

### 2. Zoraxy

1. **HTTP Proxy**, lalu **Add Proxy Rule**: arahkan domain `mdm.perusahaan.com` ke target `10.0.0.10:8080` (atau `:8902` untuk Docker). Aktifkan TLS/HTTPS, WebSocket, dan opsi *Refresh timeout on activity*.
2. **Stream Proxy** (TCP): dengarkan port `:8443` dan teruskan ke `10.0.0.10:8443` dalam mode *passthrough* (TLS **tidak** diputus).

### 3. Nginx Proxy Manager

1. **Proxy Hosts**, lalu **Add**: isi domain `mdm.perusahaan.com`, skema `http`, host `10.0.0.10`, port `8080` (atau `8902` untuk Docker). Centang **Websockets Support**, pasang sertifikat SSL, lalu pada tab **Advanced** tambahkan `proxy_read_timeout 3600s;`.
2. **Streams**, lalu **Add**: isi port masuk `8443`, teruskan ke host `10.0.0.10`, port `8443`, dengan protokol **TCP**.

### 4. Caddy

Arahkan dashboard dengan `reverse_proxy 127.0.0.1:8080` (atau `:8902` untuk Docker). Biarkan port `8443` diteruskan langsung (*passthrough*), misalnya memakai modul `caddy-l4` tanpa blok `tls`.

## Bagian 3 — Jika mengalami kendala

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| Dashboard menampilkan kode `502` | Proxy mengarah ke port yang salah | Arahkan ke `8080` (Windows/Linux) atau `8902` (Docker web). |
| Perangkat gagal terhubung (galat TLS) | Proxy membuka dan memutus enkripsi TLS di port `8443` | Ubah aturan port `8443` menjadi TCP *passthrough* tanpa terminasi TLS. |
| Admin terus keluar (*logout*) otomatis saat login | *Cookie* aman atau header proxy tidak dipercaya | Isi daftar proxy tepercaya di **Pengaturan**, **Server**, **Jaringan**, dan pastikan proxy mengirim header `X-Forwarded-Proto: https`. |
| Fitur lihat layar (WebSocket) gagal | Dukungan WebSocket belum aktif | Aktifkan dukungan WebSocket pada aturan HTTP proxy dashboard. |
