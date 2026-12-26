# ADR 0053: Wipe jarak jauh tanpa konfirmasi operator

**Status:** Diterima (2026-11-21, keputusan pemilik produk). Menggantikan ADR 0028 §4
("wipe wajib dikonfirmasi di perangkat").

## Konteks

Konfirmasi dua dialog di perangkat membuat perangkat yang hilang atau dicuri tidak pernah bisa
di-wipe: tidak ada operator yang menekan tombolnya. Keputusan wipe sudah dijaga di sisi admin.

## Keputusan

1. Keputusan wipe ada di dashboard: admin mengetik nomor seri atau ID perangkat (dicek server
   terhadap baris perangkat), lalu ada jeda 5 detik dengan Undo sebelum perintah diantre, dan
   aksi dispatch masuk audit.
2. Agent menjalankan wipe tanpa interaksi pengguna, dengan urutan **ack dulu, wipe kemudian**:
   reset pabrik menghapus agent, jadi ack setelahnya tidak akan pernah terkirim.
   - Sebelum ack, agent memeriksa apakah wipe bisa dijalankan (Device Owner, layanan DPM). Kalau
     tidak, ack `failed` dengan alasan dan tidak ada yang dihapus.
   - Agent hanya memanggil `wipeData` setelah ack `succeeded` diterima server. Kalau ack tidak
     sampai (offline), tidak ada wipe di pass itu; perintah dikirim ulang di pass berikutnya.
   - Perintah setelah wipe dalam batch yang sama tidak dijalankan.
3. Layar konfirmasi wipe di agent tetap ada hanya untuk penanda lama dari agent versi sebelumnya.
4. Agent Windows tetap meng-ack wipe sebagai tidak didukung.

## Konsekuensi

- Risiko sisa: `wipeData` ditolak platform setelah ack `succeeded` terkirim. Kejadiannya dicatat
  di log perangkat, dan kredensial perangkat tetap dicabut lewat fallback 24 jam (ADR 0032).
- Wipe belum diuji di TC22 pemilik (merusak data); diuji di level JVM. Uji fisik memakai
  `dev/e2e-device-wipe.ps1` dengan `-ConfirmWipe <serial>` dan hanya atas izin eksplisit.

## Tambahan: reset yang gagal (temuan 4-25)

`succeeded` hanya berarti HP menerima perintah. Wipe menjadi `failed` dan alert kritis `device.wipe_failed`
muncul bila agent melaporkan `failed` sesudah `succeeded` (ditandai belum pasti, karena reset masih bisa jalan),
atau HP menghubungi server lagi dengan pendaftaran yang sama lebih dari 1 menit sesudah ack (pasti gagal).
Perangkat tidak dilepas otomatis; admin boleh melepasnya. Masa tunggu pelepasan otomatis menjadi 45 menit supaya
HP yang gagal reset sempat melapor. Daftar ulang sesudah reset yang berhasil tidak dihitung.

Batas: HP yang diam lebih dari 45 menit (Doze, tanpa jaringan) dilepas tanpa ketahuan.
