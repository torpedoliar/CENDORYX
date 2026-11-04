# Runbook: kunci signing rilis Android

Kunci signing APK menentukan identitas update aplikasi: **APK dengan kunci berbeda tidak bisa
menggantikan instalasi lama** — perangkat harus uninstall/wipe. Perlakuan kunci ini sama
seriusnya dengan kunci CA server (lihat [ca-backup-and-rotation.md](ca-backup-and-rotation.md)).

## Lokasi dan status saat ini

- Folder kunci: **`keys/`** di root repo — **gitignored** (`.gitignore`: `keys/`,
  `agent-android/keystore.properties`), tidak pernah ikut commit atau CI.
- Keystore rilis: `keys/cendoryx-release.jks` (PKCS12, RSA 4096, validitas 10.000 hari,
  alias `cendoryx-release`, DN `CN=Cendoryx Release, OU=Mobile Device Management,
  O=Cendoryx, C=ID`).
- Kata sandi: `keys/keystore.properties` (format yang dibaca Gradle:
  `storeFile`, `storePassword`, `keyAlias`, `keyPassword`).
- Sidik sertifikat (catat di tiket rilis):
  `SHA-256 5a239e5edbe397ae309a80cc63bed510aa07d19cf49acb9a0c6026665283af1a`.

**Pindahkan `keys/` ke tempat yang disepakati (vault/media terenkripsi) dan jangan pernah
menaruhnya di tiket, chat, atau artifact.** Salinan kedua di lokasi berbeda adalah wajib;
kehilangan kunci berarti semua perangkat harus di-wipe untuk bisa menerima update.

## Build rilis bertanda tangan

```powershell
cd agent-android
./gradlew assembleRelease
# bukti: sertifikat yang benar
& "$env:LOCALAPPDATA\Android\Sdk\build-tools\36.0.0\apksigner.bat" verify --print-certs `
    app/build/outputs/apk/release/app-release.apk
```

Bila `keys/keystore.properties` tidak ada, build rilis tetap berjalan tetapi **unsigned**
(CI memakai jalur ini); Gradle tidak pernah membaca kunci dari repo.

## Rotasi / kunci baru

1. Buat keystore baru di folder kunci dengan kata sandi baru (minimal 32 karakter acak;
   jangan pernah memakai kata sandi dev).
2. Simpan dua salinan offline; catat sidik SHA-256 baru di tiket rilis.
3. Ganti `keys/keystore.properties`; build + `apksigner verify` untuk membuktikan kunci baru.
4. Rilis dengan kunci baru tidak bisa memperbarui aplikasi lama — rencanakan uninstall/wipe
   armada, atau teruskan kunci lama sampai siklus penggantian perangkat selesai.

## Batas jujur

- Kunci baru dibuat 2026-11-04 sebagai bagian dari persiapan rilis; belum ada audit pihak
  ketiga atas kustodi fisiknya.
- Belum ada pipeline rilis otomatis yang memount kunci dari secret manager (ADR 0037);
  saat ini build rilis dijalankan manual di mesin operator.
- Checksum/QR rilis di CI (ADR 0037) masih backlog.
