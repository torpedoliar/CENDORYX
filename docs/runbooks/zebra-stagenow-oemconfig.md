# Runbook: staging Zebra (StageNow + OEMConfig) untuk Cendoryx

Panduan menaruh agent Cendoryx di perangkat Zebra (TC22, Android 13/14) **tanpa seam debug
adb**: install APK rilis, jadikan Device Owner, lalu kelola setting MX. Isinya memisahkan
fakta yang terbaca dari dokumentasi resmi Zebra (2026-11-04) dari langkah yang harus
diverifikasi pada versi StageNow/OEMConfig yang benar-benar dipakai saat staging.

## 1. Fakta terverifikasi (dari dokumentasi Zebra)

- **StageNow 5.22** adalah tool Windows yang membuat *Profile* berisi setting & instalasi
  aplikasi, lalu mengeluarkan **barcode/QR atau file .bin** yang dikonsumsi aplikasi
  StageNow di perangkat saat staging. Alur: pilih MX version → Configure → Deployment →
  Review; wizard "Configure a Device" mencakup locale, security, aplikasi, **MDM
  enrollment**, dan jaringan.
  <https://techdocs.zebra.com/stagenow/5-22/stagingprofiles/> ·
  <https://techdocs.zebra.com/stagenow/5-22/ProfileWizards/>
- **Zebra OEMConfig** adalah aplikasi OEM yang mengekspos fungsi Zebra lewat **Android
  Managed Configurations**; syaratnya perangkat **fully managed (Device Owner)** dan
  **MX 9.1+**. Dua varian:
  - *Legacy* `com.zebra.oemconfig.common` — **tidak kompatibel dengan Android 13+**;
  - **Zebra OEMConfig Powered by MX** (15.x) — Android 11+; inilah yang dipakai TC22.
  <https://techdocs.zebra.com/oemconfig/15-3/about/> ·
  <https://techdocs.zebra.com/oemconfig/15-3/setup/> ·
  <https://techdocs.zebra.com/oemconfig/15-3/faq/>
- OEMConfig didesain untuk dikendalikan **EMM/UEM** melalui managed configurations; tanpa
  EMM, jalur yang terdokumentasi adalah StageNow/MX (setting types).

## 2. Yang dibutuhkan Cendoryx dari staging

Agent menerima provisioning lewat **admin extras bundle** Android standar (dibaca
`Provisioning.accept`):

| Key | Isi |
|---|---|
| `server` | URL API, mis. `https://mdm.example` (harus https + pin) |
| `token` | token enrollment sekali pakai |
| `server_spki_pins` | SPKI SHA-256 CA server (base64), lihat runbook CA |

Device Owner component: `id.cendoryx.agent/.admin.CendoryxAdminReceiver` (di manifest;
`GetProvisioningModeActivity` menangani wizard Android 10+).

## 3. Resep staging TC22 (dua jalur)

### Jalur A — StageNow (disarankan untuk staging massal tanpa EMM)

1. Build APK rilis bertanda tangan (`./gradlew assembleRelease`, lihat
   [release-keys.md](release-keys.md)); catat SHA-256 APK.
2. Di StageNow: **Create New Profile** → pilih MX version perangkat (TC22 Android 13 →
   MX 13+; cek `MX Feature Matrix` di techdocs) → wizard **Configure a Device**:
   - **Applications**: install APK Cendoryx (bisa dari file lokal atau URL), aktifkan
     verifikasi checksum bila tersedia;
   - **MDM enrollment**: arahkan ke DPC Cendoryx dengan extras di atas (server, token,
     pins). Pada build StageNow yang dipakai, verifikasi label wizardnya — dokumentasi
     versi spesifik tidak berhasil diambil otomatis; catat langkah aktualnya di tiket.
3. Generate barcode/QR (atau .bin), staging perangkat dari kondisi factory reset.
4. **Bukti**: perangkat muncul di dashboard (enrolled), `device_credential` = `mtls-cert`,
   attestation `trusted_environment`, heartbeat mTLS. Untuk perangkat yang sudah terpasang
   agent, jalankan harness `dev/e2e-emulator-mtls.ps1 -Serial <sn> -DeviceServer
   https://<host-lan>:18782` (jalur WiFi, tanpa adb reverse).

### Jalur B — EMM/managed configurations (untuk MX pasca-enroll)

1. Daftarkan **Zebra OEMConfig Powered by MX** ke EMM (Play managed config) dan tandai
   sebagai aplikasi wajib.
2. Kirim managed configuration (schema OEMConfig) untuk setting MX yang dibutuhkan
   (contoh: mematikan GMS/Play services yang tidak dipakai, mengatur launcher kiosk,
   waktu, jaringan).
3. **Batas jujur**: dashboard Cendoryx **belum** menjadi EMM yang mengirim managed
   configuration ke OEMConfig. Saat ini jalur B memerlukan EMM pihak ketiga; menjadikan
   server kita pengirim MC (lewat `DevicePolicyManager.setApplicationRestrictions` pada
   paket OEMConfig) adalah spike terpisah yang belum diverifikasi terhadap skema OEMConfig.

## 4. Setting MX yang relevan untuk Cendoryx (Fase 1)

- **Kiosk**: allowlist lock-task dari policy Cendoryx + aplikasi kiosk yang memanggil
  `startLockTask()` sendiri (pola yang dipakai agent; lihat runbook agent-loop). MX dapat
  menambahkan penguncian launcher sebagai lapisan kedua.
- **GMS**: TC22 uji memakai GMS; untuk perangkat non-GMS, OEMConfig 15.x menargetkan
  keduanya — verifikasi ketersediaan attestation (RKP vs factory key) saat staging.
- **Jaringan**: staging bisa menanam WiFi pabrik; jalur data Cendoryx tetap mTLS ke server
  (bukan bergantung pada WiFi tertentu). Uji dengan `-DeviceServer` di jaringan nyata.

## 5. Verifikasi pasca-staging (wajib)

```powershell
# 1. Perangkat terdaftar sebagai mtls-cert + attestation terverifikasi (DB server)
#    SELECT kind, key_security_level, attestation FROM device_credential WHERE device_id = ...

# 2. Harness penuh (attestation, doorbell, kiosk, rekey, revocation) di jaringan nyata
pwsh -File server/dev/e2e-emulator-mtls.ps1 -Serial <serial> -DeviceServer https://<lan-ip>:18782
```

## 6. Yang belum diverifikasi / backlog

- Layar wizard StageNow untuk DO dengan DPC pihak ketiga (versi 5.22) — verifikasi manual
  saat staging pertama; dokumentasi terperinci tidak dapat diambil otomatis.
- Pengiriman managed configuration OEMConfig dari dashboard kita (butuh EMM) — spike.
- Profil StageNow contoh untuk TC22 (barcode siap pakai) — dibuat setelah langkah manual
  pertama terbukti.
