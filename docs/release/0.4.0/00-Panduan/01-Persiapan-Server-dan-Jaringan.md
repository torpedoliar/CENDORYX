# Persiapan server dan jaringan

Panduan ini disusun untuk administrator IT maupun penanggung jawab non-jaringan yang akan memasang Cendoryx versi 0.4.0. Setelah mengisinya, Anda memiliki satu daftar data lengkap untuk dimasukkan ke wizard pemasangan dan permintaan yang jelas untuk tim jaringan. Siapkan formulir ini sebelum membuka berkas installer agar tidak terjadi salah ketik saat proses berjalan.

## 1. Formulir data instalasi

Isi tabel berikut lalu simpan di tempat aman. Jangan menuliskan kata sandi, kode 2FA, atau kunci rahasia di sini. Jika Anda belum mengetahui nilai DNS, IP *reverse proxy*, atau SMTP, mintalah datanya dari tim jaringan atau penyedia email perusahaan.

| No | Data | Contoh | Isian Anda |
|---|---|---|---|
| 1 | IP server Cendoryx | 10.0.0.10 | |
| 2 | Sistem operasi server | Windows Server 2022 / Ubuntu 24.04 / Docker | |
| 3 | IP *reverse proxy* | 10.0.0.2 | |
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
| 14 | Server SMTP (opsional, untuk email notifikasi) | smtp.perusahaan.com:587 | |
| 15 | Lokasi backup di luar server | NAS \\nas01\backup-mdm | |
| 16 | Kunci otoritas `k1` milik License Server vendor | fingerprint `53e39545...`; Paket Pemulihan disimpan offline (lihat `Memahami-Kunci.md`) | |
| 17 | Port License Server (bila Anda memasang License Server sendiri) | 18800 | |
| 18 | Alamat HTTPS License Server (dipakai di Kode Koneksi) | https://lisensi.perusahaan.com | |

Angka `8080`, `8443`, dan `18800` adalah nilai bawaan. Anda boleh memilih angka lain selama port tersebut belum dipakai program lain.

## 2. Kebutuhan server

| Komponen | Minimum | Keterangan |
|---|---|---|
| Sistem operasi | Windows Server x64, Ubuntu 22.04/24.04, Debian 12, atau host Docker | Untuk Linux keluarga RHEL, skrip installer bersifat *best effort*. |
| CPU, RAM, dan disk | 4 vCPU, 8 GB RAM, SSD 100 GB | Perkiraan untuk sekitar 1.000 perangkat terdaftar. |
| Alamat IP | Statis (tetap) | Jangan pakai DHCP (IP otomatis yang bisa berubah-ubah), karena perubahan IP memutus alamat tujuan *reverse proxy*. |
| Hak akses akun | **Administrator** (Windows) atau `sudo` (Linux) | Installer membutuhkan hak penuh untuk mendaftarkan layanan dan aturan firewall. |

Anda tidak perlu memasang database PostgreSQL secara terpisah. Installer Windows (MSI) dan Linux sudah menyertakan PostgreSQL bawaan, sedangkan Docker menjalankan image `postgres:16`.

## 3. Memahami port dan memeriksa bentrokan

Port dapat dibayangkan sebagai nomor pintu koneksi pada sebuah server. Setiap layanan Cendoryx memakai port sendiri:

| Port | Layanan | Pihak yang boleh menghubungi |
|---|---|---|
| `8080` (bawaan) | Dashboard web MDM dan API admin (HTTP tanpa enkripsi) | Hanya *reverse proxy* (server perantara HTTPS di depan MDM) atau akses lokal dari server itu sendiri (*loopback*). |
| `8443` (bawaan) | Jalur koneksi agen perangkat (TLS dengan sertifikat perangkat *mTLS* dan pin SPKI) | Perangkat langsung, atau *reverse proxy* dalam mode *passthrough* L4 (meneruskan trafik terenkripsi apa adanya). |
| `18800` (bawaan) | License Server (khusus operator penerbit lisensi) | Hanya *reverse proxy* atau operator berwenang. |
| `54329` / `54330` | Database PostgreSQL lokal MDM / License Server | Hanya server itu sendiri (*loopback*), diatur otomatis oleh installer. |

Aturan keamanan utama:
- Jangan membuka port `8080` langsung ke internet. Dashboard wajib diakses melalui HTTPS di *reverse proxy*.
- Jangan membiarkan *reverse proxy* HTTP membuka dan memutus enkripsi TLS pada port `8443`, karena perangkat perlu mengirimkan sertifikat keamanannya langsung ke MDM.

Untuk memeriksa apakah port tersebut sudah dipakai program lain sebelum instalasi:

1. **Di Windows:** klik tombol Start, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator**. Jalankan perintah berikut:

```powershell
netsh int ipv4 show excludedportrange protocol=tcp
```

Periksa kolom `Start Port` dan `End Port`. Jika `8080`, `8443`, atau `18800` berada di dalam rentang yang tampil, Windows sedang mencadangkan port tersebut dan Anda perlu memilih port lain saat instalasi. Jika tidak berada di rentang mana pun, port aman dicoba.

2. **Di Linux:** masuk ke server lewat SSH (program terminal, misalnya `ssh user@alamat-server`; ganti `user` dan `alamat-server` dengan akun serta IP server Anda), lalu jalankan:

```bash
ss -ltnp | grep -E ':8080|:8443|:18800'
```

Jika tidak ada teks yang muncul setelah perintah selesai, ketiga port tersebut kosong. Jika muncul baris yang memuat salah satu port itu, artinya ada program lain yang sudah memakainya (namanya terlihat di kolom paling kanan).

## 4. Domain, DNS, dan bantuan tim jaringan

Jika Anda tidak mengelola router, DNS (layanan yang menerjemahkan nama domain ke alamat IP), sertifikat HTTPS, atau *reverse proxy*, kirimkan permintaan ini kepada tim jaringan perusahaan Anda:

1. Buat dua *A-record* DNS yang keduanya mengarah ke **IP *reverse proxy*** (bukan IP server Cendoryx):
   - `mdm.perusahaan.com` diteruskan oleh proxy HTTP(S) ke `IP_SERVER:8080` (ganti nama domain dan `IP_SERVER` sesuai isian formulir nomor 1 dan 4).
   - `mdm-agent.perusahaan.com` diteruskan oleh proxy TCP *passthrough* (L4) tanpa memutus TLS ke `IP_SERVER:8443` (ganti sesuai isian formulir nomor 1 dan 5).
2. Pasang sertifikat TLS yang valid pada `mdm.perusahaan.com` di *reverse proxy* dan aktifkan dukungan WebSocket (dibutuhkan fitur lihat layar).
3. Minta kembali alamat IP internal *reverse proxy* tersebut untuk diisikan ke kolom `Proxy address` saat memasang Cendoryx.

Setelah tim jaringan mengonfirmasi selesai, uji dari terminal komputer Anda (ganti nama domain dengan milik perusahaan Anda):

```bash
nslookup mdm.perusahaan.com
nslookup mdm-agent.perusahaan.com
```

Keluaran yang benar menampilkan alamat IP *reverse proxy* perusahaan Anda. Jika muncul pesan tidak ditemukan atau IP yang salah, sampaikan tangkapan layar hasil itu kepada tim jaringan untuk diperbaiki.

## 5. Alat yang perlu disiapkan di laptop IT

- PowerShell (bawaan Windows) dan peramban Chrome atau Edge.
- WinSCP atau perintah `scp` jika server Anda memakai Linux, untuk menyalin berkas installer ke server.
- Program `adb` (Android SDK Platform-Tools) dan kabel USB data jika Anda akan mendaftarkan perangkat Android.
- Aplikasi autentikator di ponsel (seperti Google Authenticator atau Microsoft Authenticator) untuk autentikasi dua faktor (2FA).
- **Kode Koneksi** dari penjual lisensi. Mintalah saat akan menyambungkan, karena kode itu hanya berlaku 30 menit.

## 6. Perangkat uji

- Minimal satu ponsel atau perangkat handheld Android yang boleh direset ke setelan pabrik.
- Satu komputer Windows jika Anda juga akan memakai agen Windows.

## 7. Berkas yang tidak boleh disimpan di formulir atau folder rilis

Jangan membuka, menyalin, atau menyimpan kunci privat, berkas *keystore*, frasa sandi (*passphrase*), Paket Pemulihan (*recovery pack*), atau token pendaftaran di dalam formulir ini maupun di dalam folder paket rilis. Berkas tersebut hanya boleh dipegang oleh operator berwenang di penyimpanan terpisah yang aman.

Jika perangkat uji nantinya belum bisa menghubungi server, periksa bersama tim jaringan apakah perangkat berada di jaringan Wi-Fi/LAN yang diizinkan firewall, dan pastikan alamat agen diarahkan ke port `8443` (bukan `8080`).
