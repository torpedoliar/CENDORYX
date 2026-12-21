# Update APK agent Android ke Cendoryx 0.3.0 (versionCode 21)

Untuk memperbarui `id.cendoryx.agent` di perangkat yang sudah terdaftar. Sumber:
`agent-android/app/build.gradle.kts`, `agent-android/README.md`, `server/internal/httpapi/agent_apk.go`,
`server/internal/httpapi/agent_loop.go`, `server/internal/httpapi/updates.go`,
`docs/runbooks/release-android.md`, `deploy/build-signed-release.ps1`.

> **Belum diuji:** pembaruan APK 0.3.0 (dari 0.2.9) di perangkat nyata. Self-update APK diuji di
> emulator pada pekerjaan sebelumnya.
>
> **APK 0.3.0:** `versionCode = 21`, `versionName = "0.3.0"` (bawaan build; `-PcdxVersionCode`/
> `-PcdxVersionName` bisa menimpa saat build). Hash lengkap ada di `SHA256SUMS.txt` setelah build.
> APK ditandatangani sertifikat rilis yang sama dengan 0.2.9 (sertifikat
> `CN=Cendoryx Release, OU=Mobile Device Management, O=Cendoryx, C=ID`, SHA-256 `5a239e5e...`),
> sehingga bisa memperbarui APK 0.2.9 yang sudah terpasang.

## 1. Prasyarat `[Terverifikasi]`

- APK baru ditandatangani sertifikat yang sama (jika beda: `INSTALL_FAILED_UPDATE_INCOMPATIBLE`;
  perangkat Device Owner tidak bisa di-uninstall biasa).
- `versionCode` baru lebih besar (21 > 20).
- Perangkat ter-enroll, kredensial valid, ada koneksi ke server.
- Admin instansi login. APK rilis bertanda tangan v2/v3 (unsigned/v1 ditolak server).

## 2. Cek versi saat ini `[Terverifikasi]`

```powershell
adb shell dumpsys package id.cendoryx.agent | Select-String 'versionCode|versionName'
```

Dashboard: **Pengaturan instalasi → APK Agent** menampilkan versi yang ditawarkan untuk QR dan katalog.

## 3. Cocokkan berkas `[Terverifikasi]`

```powershell
Get-FileHash -Algorithm SHA256 .\cendoryx-agent-0.3.0.apk
```

Bandingkan dengan `SHA256SUMS.txt` dan, bila ada, manifest r1 di `50-Manifest/`
(`android.version_code`, `android.version_name`, `android.signature_checksum`).

## 4. Backup

APK tidak menyimpan data server. Konfigurasi perangkat (server + kredensial) tetap saat update (paket
dan tanda tangan sama). Yang perlu di-backup adalah server (backup MDM mencakup katalog APK dan CA).
Untuk kembali ke APK lama secara total, siapkan APK lama bertanda tangan sama atau rencana reset perangkat.

## 5. Langkah update

### 5a. Unggah APK ke server `[Dari skrip]`

1. Dashboard → **Pengaturan instalasi → APK Agent**.
2. Pilih `cendoryx-agent-0.3.0.apk`.
3. **Tawarkan juga ke perangkat terdaftar**: **Ya, di kanal stable** / **Hanya kanal pilot** /
   **Tidak, hanya untuk QR baru**.
4. **Unggah**. Server membaca package, versionCode, versionName, sertifikat; menolak package lain,
   tanpa v2/v3, atau > 100 MiB.
5. Atur **Distribusi bertahap agent APK** (kanal + persentase) di tab **Pembaruan**; mulai kecil lalu naikkan.

### 5b. Perangkat memperbarui diri `[Dari skrip]`

1. Saat heartbeat (15 menit atau Sinkron sekarang), server menjawab `agent_update_required` bila
   versionCode katalog > perangkat dan perangkat masuk rollout.
2. Agent mengunduh APK lewat `/v1/agent/apps/{id}/apk` (kredensial perangkat), memverifikasi SHA-256,
   lalu memasang lewat `PackageInstaller` sebagai Device Owner. Proses agent mati saat commit;
   bukti sukses = heartbeat berikutnya melaporkan versionCode baru.
3. Guard: maksimal 3 percobaan per versionCode, jarak 30 menit.

### 5c. Provisioning ulang (QR/USB) `[Dari skrip]`

Perangkat baru atau setelah reset: QR dari dashboard menyajikan APK terbaru yang diunggah.

### 5d. Sideload manual (lab/darurat) `[Terverifikasi]`

```powershell
adb install -r .\cendoryx-agent-0.3.0.apk
adb shell dumpsys package id.cendoryx.agent | Select-String 'versionCode'
```

## 6. Verifikasi berhasil `[Dari skrip]`

- `versionCode=21`, `versionName=0.3.0` di perangkat.
- Dashboard perangkat: versi agent 0.3.0, heartbeat < 20 menit.
- Riwayat rilis APK menampilkan 0.3.0 di kanal yang dipilih.

## 7. Rollback / pemulihan `[Dari skrip]`

- Server: turunkan rollout ke 0% atau ubah kanal. Perangkat yang sudah ter-update tidak turun otomatis
  (Android menolak downgrade in-place).
- Perangkat: reset lalu provisioning ulang dengan APK yang diinginkan, atau build pemulihan versionCode lebih tinggi.
- `401/403` macet: kredensial dihapus, perangkat perlu daftar ulang.

## 8. Masalah umum

| Gejala | Penyebab | Solusi |
|---|---|---|
| `INSTALL_FAILED_UPDATE_INCOMPATIBLE` | sertifikat beda | pakai APK dari keystore rilis yang sama; jangan uninstall (Device Owner) |
| `INSTALL_FAILED_VERSION_DOWNGRADE` | versionCode <= terpasang | pakai versionCode lebih tinggi |
| Server menolak: `not signed with APK Signature Scheme v2 or v3` | APK unsigned/v1 | build rilis bertanda tangan |
| Server menolak: `not the Cendoryx agent` | package lain | unggah `id.cendoryx.agent` |
| Server menolak: `apk must be at most 100 MiB` | terlalu besar | build normal ±4 MB |
| Tidak pernah ditawari update | rollout 0%, kanal tidak cocok, versionCode katalog tidak lebih besar | naikkan persen, cocokkan kanal |
| Update gagal berulang | guard 3x/30 menit habis | perbaiki penyebab, terbitkan versionCode lebih tinggi |
| `401/403` | kredensial tidak valid | daftar ulang |
