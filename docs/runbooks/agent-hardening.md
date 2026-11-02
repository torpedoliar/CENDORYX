# Pengerasan agent sebelum pilot — prosedur

Dokumen ini menutup tiga butir rekomendasi yang **tidak bisa diselesaikan tanpa perangkat fisik atau keputusan pemilik**: pengecualian Doze di Zebra (R1), kunci signing rilis (R2), dan pengukuran latensi perintah (R3).

## R1 — Bisakah agent dikecualikan dari Doze di Zebra/Honeywell?

**Kenapa ini penting:** bila OEMConfig bisa mengecualikan agent dari Doze, long-poll persisten menjadi layak dan latensi perintah turun ke detik tanpa FCM — artinya ADR 0031 tidak perlu naik ke MQTT.

**Yang harus dibuktikan (bukan diasumsikan):**
1. Pasang agent sebagai Device Owner di satu perangkat Zebra (TC-series) dan satu Honeywell.
2. Lewat OEMConfig/MX (Power Manager) atau Honeywell Enterprise Settings, masukkan paket `id.cendoryx.agent` ke daftar pengecualian Doze/battery optimization.
3. Jalankan uji berikut, layar mati, tidak di-charge, diam 30 menit: `adb shell dumpsys deviceidle force-idle` untuk memaksa Doze; kirim perintah `message` dari dashboard; ukur waktu sampai agent menerima; ulangi 10 kali dan catat p50/p95.
4. Pembanding: ulangi pada perangkat yang **tidak** dikecualikan.

**Kriteria keputusan:**

| p95 (dikecualikan) | Tindakan |
|---|---|
| < 10 detik | long-poll persisten cukup; MQTT tidak perlu |
| 10–60 detik | long-poll + sinkron periodik; pertimbangkan FCM |
| > 60 detik | ADR 0031 memicu jalur MQTT/NATS |

**Catatan:** Doze tidak aktif saat perangkat di-charge. Perangkat shift yang duduk di dock praktis tidak terkena; uji ini mengukur kasus terburuk (perangkat tak terpakai di rak).

## R2 — Kunci signing rilis APK

**Kenapa ini penting:** QR provisioning Android menyertakan `PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM`. Tanpa kunci rilis dan checksum itu, QR bisa dipakai mem-provision DPC tiruan (lookalike) — jalur serangan yang nyata di lapangan.

**Yang harus diputuskan pemilik:**
1. Siapa pemegang kunci (individu + cadangan organisasi)? Kehilangan kunci = tidak bisa memperbarui agent yang sudah terpasang, dan pada skenario terburuk factory reset massal.
2. Di mana disimpan: HSM/cloud KMS (disarankan) vs file terenkripsi + salinan offline.
3. Prosedur rotasi dan siapa yang menandatangani build rilis.

**Setelah diputuskan (pekerjaan teknis ±½ hari):** buat keystore rilis di luar repo (`.gitignore` sudah menutup `*.jks`/`*.keystore`), hitung checksum SHA-256 sertifikat signing, masukkan ke payload QR provisioning, dan tambahkan langkah CI yang menolak build rilis bila checksum tidak cocok. Langkah build, tanda tangan, dan perhitungan checksum yang bisa diikuti sekarang: [release-android.md](release-android.md).

## R3 — Instrumen latensi perintah

**Kenapa ini penting:** keputusan transport harus berbasis data pilot, bukan perasaan. Skema sudah menyimpan waktunya; yang belum ada hanya cara membacanya.

Kolom yang dipakai (migrasi 0006): `created_at`, `sent_at`, `acked_at`, `status`.

```sql
-- Latensi kirim->ack per jenis perintah, 7 hari terakhir.
SELECT type,
       count(*) AS n,
       percentile_cont(0.5) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (acked_at - created_at))) AS p50_s,
       percentile_cont(0.95) WITHIN GROUP (ORDER BY EXTRACT(EPOCH FROM (acked_at - created_at))) AS p95_s
  FROM command
 WHERE acked_at IS NOT NULL AND created_at > now() - interval '7 days'
 GROUP BY type ORDER BY p95_s DESC;
```

Jalankan kueri ini sebagai role istimewa dengan `app.tenant_id` diset (RLS), atau lewat akun migrator.

**Rencana pemakaian:** ambil angka ini di akhir pilot 2 minggu; bila p95 > 60 detik, buka kembali ADR 0031 butir MQTT dengan data tersebut terlampir.

## Ringkasan status

| Butir | Status | Penghalang |
|---|---|---|
| R1 Doze | prosedur siap, belum dijalankan | butuh perangkat Zebra/Honeywell |
| R2 Kunci signing | prosedur siap, belum dijalankan | keputusan pemilik (kustodi kunci) |
| R3 Latensi | kueri siap, belum dijalankan | butuh agent yang mengirim `acked_at` (Gelombang 2) |
