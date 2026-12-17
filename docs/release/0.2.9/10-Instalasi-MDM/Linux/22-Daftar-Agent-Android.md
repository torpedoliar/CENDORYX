# Daftar agent Android (MDM Linux/Windows/Docker)

Perangkat Android didaftarkan dengan memindai **QR pendaftaran** dari dashboard setelah APK agent
dipasang dan dijadikan Device Owner. Sumber: halaman **Pendaftaran** di dashboard
(`web/src/pages/enrollment/`), `web/src/i18n/id.ts` (`enrollLive.*`), `agent-android/README.md`.

## 1. Prasyarat

- APK agent 0.2.9 sudah diunggah ke dashboard: **Pengaturan → Pengaturan instalasi → APK Agent**
  (APK ada di `01-INSTALLER/Agent/Android/`).
- Server perangkat bisa dijangkau perangkat di port 8443 (reverse proxy L4 atau langsung).
- Alamat perangkat (`host:8443`) dan SPKI pin diisi di **Pengaturan → Jaringan**
  ("pin di QR baru").
- Perangkat Android 8+ (beberapa fitur butuh versi lebih baru), di-reset pabrik dan belum punya akun.
- Grup tujuan sudah ada.

## 2. Siapkan APK (sekali per rilis)

1. Dashboard -> **Pengaturan -> Pengaturan instalasi -> APK Agent**.
2. Unggah `cendoryx-agent-0.2.9.apk` (versionCode 20).
3. Pilih penawaran: **Ya, di kanal stable**, **Hanya kanal pilot**, atau **Tidak, hanya untuk QR baru**.
4. Simpan. APK yang dilayani ke QR baru adalah APK terbaru yang diunggah.

## 3. Terbitkan token dan QR

1. Halaman **Pendaftaran** -> tab perangkat Android.
2. Pilih **Grup tujuan**, masa berlaku token, jumlah maksimum perangkat.
3. Opsional: isi **Wi-Fi** (SSID, keamanan, kata sandi) agar perangkat yang baru di-reset tersambung dulu sebelum mengunduh agent.
4. Klik **Terbitkan token**. QR pendaftaran muncul. Token mentah ditampilkan sekali; jangan muat ulang halaman sebelum dipakai.

## 4. Daftarkan perangkat

1. Reset pabrik perangkat.
2. Di layar sambutan (Welcome), ketuk area yang sama beberapa kali untuk membuka pembaca QR (pola Android setup wizard), sambungkan Wi-Fi bila diminta.
3. Pindai QR dari dashboard.
4. Wizard mengunduh agent, memverifikasi sertifikat tanda tangan, menjadikan agent Device Owner, dan mendaftar mTLS.
5. Tunggu pesan **Perangkat siap**. Jangan matikan perangkat.

## 5. Verifikasi berhasil

- Perangkat muncul di dashboard **Perangkat** dengan grup yang dipilih, status terhubung, heartbeat terbaru.
- Di perangkat, aplikasi agent menampilkan status terdaftar.
- Kiosk/policy grup diterapkan (bila grup punya kebijakan).

## 6. Rollback / pemulihan

- Token salah terbit: **Cabut** token di halaman Pendaftaran; perangkat yang sudah terdaftar tetap terkelola.
- Perangkat gagal mendaftar: reset pabrik lalu ulangi dengan QR baru.
- Jangan meng-uninstall agent pada perangkat Device Owner; lepaskan kepemilikan dari dashboard dulu bila memang perlu.

## 7. Kalau gagal

| Gejala | Penyebab | Solusi |
|---|---|---|
| QR tidak dibaca perangkat | layar/kamera, atau QR kedaluwarsa | perbesar QR, terbitkan token baru |
| Agent tidak terunduh | APK belum diunggah atau alamat server salah | unggah APK; cek URL perangkat di Pengaturan → Jaringan |
| Sertifikat ditolak saat unduh | pin/CA tidak cocok (proxy memutus TLS) | pastikan proxy passthrough L4 di 8443 |
| `401/403` setelah enroll | kredensial dicabut | daftar ulang perangkat dengan token baru |
| Perangkat tidak bisa di-reset lagi | Device Owner terpasang | gunakan perintah pelepasan dari dashboard/agent sebelum reset |
