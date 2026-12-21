# Update dari web (dashboard) dari 0.2.9 ke Cendoryx 0.3.0

Dashboard: **Pengaturan instalasi → tab Pembaruan**. Sumber: `web/src/pages/settings/UpdatesPanel.tsx`,
`server/internal/httpapi/updates.go`, `server/internal/updater/updater.go`,
`server/internal/updater/config.go`, `server/internal/release/entitlement.go`,
`server/internal/licenseserver/updates.go`.

> **Belum diuji:** alur update dashboard **0.2.9 -> 0.3.0** belum dijalankan di mesin nyata / VM. Logika dibaca dari kode dan
> tes unit repo. **Pastikan License Server sudah diperbarui ke 0.3.0 terlebih dahulu** sebelum memperbarui MDM dari dashboard.

> **Prasyarat lisensi (0.3.0):** sebelum menaikkan MDM, baca [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md).
> Check-in pertama MDM 0.3.0 mengonversi lisensi v2 ke v3 dan **menghanguskan sisa masa tenggang v2**:
> lisensi yang sudah lewat `expires_at` (walau masih dalam 14 hari) langsung `expired` dan dashboard hanya-baca.
> Periksa instalasi berstatus *Masa tenggang* di License Server, lalu perpanjang atau tunda sesuai bagian 2 dokumen itu.

## 1. Prasyarat `[Dari skrip]`

- Layanan updater berjalan:
  - Windows: `CendoryxUpdater` (loopback `127.0.0.1:18910`, `%ProgramData%\Cendoryx\updater.conf`)
  - Linux: `cendoryx-updater.service` (`127.0.0.1:18910`, `/etc/cendoryx/updater.conf`)
  - Docker: hanya bila stack punya layanan updater dengan mode `docker` (compose bawaan tidak).
- License Server sudah versi **0.3.0** (dengan kunci otoritas `k1` tetap, fingerprint `53e39545...`).
- MDM terhubung ke License Server, lisensi aktif, masa pemeliharaan mencakup tanggal rilis 0.3.0.
- Kunci rilis updater cocok dengan bundle (`CENDORYX_RELEASE_PUBLIC_KEYS` atau kunci tertanam).
- Login sebagai admin instansi. Tidak ada update lain berjalan.

## 2. Cek versi saat ini `[Terverifikasi]`

Kartu atas tab **Pembaruan** menampilkan versi terpasang, badge updater (**Updater aktif** /
**Updater tidak menjawab** / **Updater belum dikonfigurasi**), masa lisensi, daftar rilis, dan riwayat.
Terminal: `curl -fsS http://127.0.0.1:8080/v1/version`.

## 3. Pemeriksaan berlapis `[Dari skrip + tes unit]`

1. License Server: kunci rilis terkonfigurasi, manifest Ed25519 valid, lisensi aktif, `CheckEntitlement`.
2. MDM sebelum menampilkan daftar: status lisensi tidak `revoked`/`invalid`/`expired`/`unavailable`.
3. MDM saat **Update sekarang**: admin instansi, License Server + identitas, Release ID valid, bundle diunduh.
4. Updater sebelum menyentuh apa pun: tanda tangan bundle + SHA-256 tiap artifact, produk sama,
   `CheckEntitlement` (versi target lebih baru, `min_from_version`, lisensi), disk >= 128 MiB,
   ping DB, dan di Windows tidak ada `msiexec` lain.

| Pesan | Arti | Tindakan |
|---|---|---|
| `release: target version is not newer than current version` | bundle bukan versi lebih baru | pakai rilis lebih baru |
| `release: current version is below min_from_version` | lompatan terlalu jauh | update bertahap |
| `release: license maintenance window does not cover this release` | masa pemeliharaan tidak mencakup | perpanjang lisensi |
| `license is expired` / `license is required` | lisensi | aktifkan lisensi |
| `release signature verification failed` / `checksum` | bundle rusak | unduh ulang bundle resmi |
| `insufficient disk space` | < 128 MiB | kosongkan disk |
| `another update is already running` | update ganda | tunggu |
| `license key_id is not trusted by this binary` | kunci License Server != k1 tertanam di MDM | bandingkan fingerprint (`53e39545...`) via `/v1/authority/info`; lihat `00-Panduan/Memahami-Kunci.md` aturan 4 |

## 4. Backup `[Dari skrip]`

Updater membuat backup otomatis sebagai langkah pertama: Windows dump DB di `updater-backups\` + MSI N/N-1
di `updater-cache\`; Linux dump di `/var/lib/cendoryx/updater-backups/` + binary `*.old`; Docker `prev-images.env`.
Backup manual tetap disarankan (dokumen platform). Peta tidak ikut backup.

## 5. Langkah update

### 5a. Online (1-klik) `[Dari skrip]`

1. Pastikan badge **Updater aktif**.
2. Di **Rilis tersedia**, cari baris `0.3.0` (kanal sesuai **Kanal rilis server**).
3. Klik **Update sekarang**.
4. Tunggu pesan mulai ("Pembaruan ke 0.3.0 dimulai...") dan hasilnya (halaman memantau sampai 90 detik).

### 5b. Offline (bundle bertanda tangan) `[Dari skrip]`

1. Dari License Server tab **Rilis** -> pilih target (`windows-x64`, `linux-amd64`, `linux-arm64`,
   `docker-amd64`, `docker-arm64`) -> **Bundle offline** (maks 1 GiB).
2. Di **Unggah bundle pembaruan offline**, pilih berkas lalu **Unggah & Terapkan**.

### 5c. Jendela update terjadwal `[Dari skrip + tes unit]`

1. Centang **Aktifkan pembaruan otomatis saat maintenance window**, isi jam (HH:MM), pilih kanal, simpan.
2. Server memeriksa tiap 30 detik dan menerapkan rilis terbaru yang layak sekali per hari.

Catatan: jendela pembaruan terjadwal (update server) berbeda dengan jendela maintenance konsol pusat
(tugas dari License Server) dan rollout persen APK agent.

## 6. Verifikasi berhasil `[Terverifikasi]`

```bash
curl -fsS http://127.0.0.1:8080/readyz
curl -fsS http://127.0.0.1:8080/v1/version    # 0.3.0
```

Windows: `Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater`; Linux: `systemctl status cendoryx cendoryx-updater`.
Di dashboard: riwayat pembaruan `0.2.9 -> 0.3.0` status `succeeded`, login berhasil, buka **Pengaturan → Lisensi** lalu klik **Periksa sekarang**, pastikan peta selesai diverifikasi di latar belakang (butuh ≥ 2,4 GB ruang kosong di drive data untuk `maps-cache`; paket peta tidak perlu dipasang ulang), satu perangkat heartbeat, dan log tanpa error baru.

Setelah check-in pertama, `GET /v1/license` harus menampilkan `format_version: 3` dan `set_sequence >= 1` dengan seat/edisi yang sama (bila v2 masih berlaku). Bila `state` menjadi `expired` dengan notice konversi, itu akibat konversi (bagian 2 Migrasi-Lisensi-0.3.0.md): perpanjang paket `base` di License Server, lalu **Periksa sekarang**.

## 7. Bila gagal `[Dari skrip + tes unit]`

- Verifikasi gagal: tidak ada yang diubah; status `failed` + alasan.
- Gagal setelah swap (health `/readyz`/versi tidak sesuai dalam 45 detik): Windows kembali ke versi lama -> `rolled_back`;
  jika tidak bisa dipastikan -> `failed` ("Perlu pemulihan manual"). Linux/Docker mengembalikan binary/image lama
  dan DB dari dump bila migrasi sudah jalan.
- Rollback DB gagal: pesan `also DB restore failed`; restore manual dari dump.
- Tidak ada downgrade otomatis setelah migrasi: pemulihan penuh = restore backup pra-update.

## 8. Rollback manual `[Dari skrip]`

Tombol **Rollback ke v<versi>** muncul bila update terakhir sukses dan versi aktif sama dengan versi itu
(Windows memakai MSI N-1, Linux `*.old`, Docker `prev-images.env`). Migrasi database tidak dikembalikan.
