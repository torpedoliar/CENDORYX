# Daftar agen Android (MDM Docker)

Panduan ini disusun untuk teknisi atau petugas IT yang memegang langsung ponsel atau handheld Android yang akan didaftarkan ke server MDM Cendoryx. Anda akan mengunggah aplikasi agen (APK) ke dashboard satu kali per rilis, menerbitkan kode QR pendaftaran, lalu memindainya dari perangkat yang baru direset ke setelan pabrik agar agen otomatis menjadi pengelola penuh perangkat (*Device Owner*).

## 1. Prasyarat

- Khusus **Docker**, pastikan pada berkas `.env` port perangkat sudah dipublikasikan: variabel `CENDORYX_AGENT_BIND` dan `CENDORYX_AGENT_PORT` (bawaan `127.0.0.1:8443`). Jika perangkat harus menghubungi server secara langsung tanpa *reverse proxy*, ubah menjadi `CENDORYX_AGENT_BIND=0.0.0.0` (atau IP LAN server) lalu batasi dengan firewall, kemudian jalankan ulang `docker compose --env-file .env -f compose.prod.yml up -d api`. Variabel `CENDORYX_AGENT_PUBLIC_URL` dan `CENDORYX_AGENT_SPKI_PINS` juga harus terisi (dipakai untuk membuat QR dan token). APK tersimpan di volume `cendoryx_apk` sehingga tidak hilang saat pembaruan.
- Berkas `cendoryx-agent-0.3.0.apk` (dari folder `01-INSTALLER/Agent/Android/`, `versionCode 21`) sudah siap untuk diunggah ke dashboard: menu **Pengaturan**, bagian **Pengaturan instalasi**, lalu **APK Agent**.
- Perangkat Android dapat menjangkau server pada **port perangkat `8443`** (baik langsung maupun lewat *reverse proxy* L4 *passthrough*). Jika Anda tidak mengelola jaringan, minta tim jaringan memastikan port `8443` terbuka menuju server.
- Alamat perangkat (`host:8443`) dan *SPKI pin* (pengunci identitas sertifikat server) sudah diisi di menu **Pengaturan**, lalu **Jaringan** (bagian *pin di QR baru*).
- Perangkat menjalankan **Android 8 atau lebih baru**, sudah direset ke setelan pabrik, dan belum ditambahkan akun Google maupun akun kerja mana pun.
- Grup tujuan perangkat sudah dibuat di dashboard MDM.

## 2. Mengunggah APK agen (cukup satu kali per rilis)

1. Di dashboard MDM, buka menu **Pengaturan**, pilih **Pengaturan instalasi**, lalu **APK Agent**.
2. Unggah berkas `cendoryx-agent-0.3.0.apk` (`versionCode 21`).
3. Pilih opsi penawaran rilis: **Ya, di kanal stable**, **Hanya kanal pilot**, atau **Tidak, hanya untuk QR baru**.
4. Simpan perubahan. APK yang otomatis diunduh saat memindai QR baru adalah APK terbaru yang sudah diunggah.

## 3. Menerbitkan token dan kode QR di dashboard

1. Buka halaman **Pendaftaran**, lalu pilih tab perangkat Android.
2. Pilih **Grup tujuan**, masa berlaku token, dan jumlah maksimum perangkat yang boleh memakai token tersebut.
3. *(Opsional)* Isi pengaturan **Wi-Fi** (nama jaringan SSID, jenis keamanan, dan kata sandi) agar perangkat yang baru direset bisa tersambung ke Wi-Fi secara otomatis sebelum mengunduh agen.
4. Klik **Terbitkan token**. Kode QR pendaftaran akan muncul di layar. Token mentah hanya tampil satu kali, jadi jangan memuat ulang halaman sebelum seluruh perangkat yang disiapkan selesai memindai.

## 4. Mendaftarkan perangkat dari tangan Anda

1. Pastikan perangkat Android dalam keadaan baru direset pabrik (menampilkan layar sambutan pertama atau *Welcome*).
2. Di layar sambutan tersebut, ketuk area kosong yang sama beberapa kali (biasanya 6 kali beruntun) sampai kamera pembaca kode QR Android terbuka. Sambungkan ke Wi-Fi jika diminta (tidak perlu jika Wi-Fi sudah disematkan di QR).
3. Arahkan kamera perangkat ke kode QR yang tampil di layar dashboard komputer Anda.
4. Perangkat akan mengunduh aplikasi Cendoryx Agent secara otomatis, memeriksa keaslian tanda tangan APK, menjadikan agen sebagai *Device Owner* (pengelola penuh perangkat), dan melakukan pendaftaran aman (*mTLS*).
5. Biarkan layar menyala dan **jangan mematikan atau mengunci paksa perangkat** sampai di layar muncul pesan **Perangkat siap**.

## 5. Cara memastikan berhasil

- Pada perangkat Android, muncul notifikasi status **Cendoryx Agent active** dan aplikasi agen menampilkan status terdaftar.
- Di dashboard MDM menu **Perangkat**, perangkat baru tersebut muncul di dalam **Grup tujuan** yang dipilih dengan status terhubung dan waktu *heartbeat* (laporan hidup berkala) terbaru.
- Jika grup tersebut sudah memiliki kebijakan (*kiosk* atau aturan aplikasi), aturan mulai diterapkan ke perangkat.
- Dari folder Docker server (tempat `.env` dan `compose.prod.yml` berada), `docker compose --env-file .env -f compose.prod.yml logs --tail 50 api` tidak menampilkan galat pendaftaran.

## 6. Pembatalan token dan pemulihan

- **Token terlanjur salah terbit:** klik **Cabut** pada token terkait di halaman **Pendaftaran**. Perangkat yang sudah telanjur terdaftar tidak akan terputus dan tetap terkelola.
- **Perangkat gagal mendaftar di tengah jalan:** lakukan reset pabrik kembali pada perangkat, lalu ulangi langkah 4 dengan kode QR baru.
- **Jangan menghapus aplikasi agen secara manual** pada perangkat *Device Owner*. Jika perangkat memang ingin dilepas dari pengelolaan MDM, lepaskan kepemilikannya dari dashboard terlebih dahulu.

## 7. Jika mengalami kegagalan

| Gejala | Penyebab umum | Tindakan |
|---|---|---|
| Perangkat tidak dapat menghubungi port `8443` | Layanan masih mengikat ke *loopback* (`127.0.0.1`) | Periksa `CENDORYX_AGENT_BIND` dan `CENDORYX_AGENT_PORT` di `.env`, buka firewall, lalu jalankan ulang `docker compose --env-file .env -f compose.prod.yml up -d api`. |
| Kode QR tidak terbaca oleh perangkat | Kecerahan layar kurang, kamera buram, atau QR sudah kedaluwarsa | Perbesar tampilan kode QR di layar komputer, atau terbitkan token baru bila masa berlakunya habis. |
| Aplikasi agen gagal diunduh | APK belum diunggah atau alamat server keliru | Pastikan APK 0.3.0 sudah diunggah dan periksa URL perangkat di menu **Pengaturan**, lalu **Jaringan**. |
| Sertifikat ditolak saat mengunduh | *Pin* atau sertifikat CA tidak cocok, atau *reverse proxy* memutus TLS | Minta tim jaringan memastikan port `8443` memakai *passthrough* L4 tanpa terminasi TLS. |
| Muncul `401` atau `403` setelah pendaftaran | Kredensial perangkat sudah dicabut | Reset perangkat dan daftarkan ulang memakai token baru. |
| Perangkat tidak dapat direset lewat pengaturan biasa | *Device Owner* masih aktif melindungi perangkat | Kirim perintah pelepasan kepemilikan dari dashboard sebelum mereset perangkat. |
