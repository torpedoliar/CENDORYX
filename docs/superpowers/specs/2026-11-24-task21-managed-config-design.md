# Task 21 — Managed Config bertingkat

Admin pilot bisa mengatur aplikasi yang mendeklarasikan Android Managed Configurations dari dashboard, tanpa form khusus per vendor. OEMConfig Zebra adalah target pembuktian pertama, bukan dependensi produk.

## Pendekatan disetujui

Pertahankan `oem_config` datar tanpa perubahan format; tambah `managed_config` bertingkat. Memperluas rule lama ditolak karena agent lama hanya memahami nilai datar. Parser lama dapat mengabaikan rule baru; status agent lama tidak boleh dianggap bukti penerapan.

## Kontrak

- Skema dari `RestrictionsManager.getManifestRestrictions` pada aplikasi terpasang. Laporkan metadata saja: kunci, judul, tipe, pilihan dan struktur; jangan laporkan nilai konfigurasi perangkat atau nilai default yang mungkin rahasia. Snapshot terbatas, melalui identitas mTLS agent, terisolasi per tenant/perangkat.
- Admin memilih perangkat referensi dari grup policy, lalu paket dan field berdasarkan skema, termasuk `bundle` dan `bundle_array`. Gunakan form policy serta alur draft/publish yang ada. Jangan diam-diam mengganti paket tujuan atau menghapus rule lama.
- Server validasi tipe, pilihan, batas ukuran/kedalaman dan versi skema sebelum menyimpan dan menerbitkan. Android validasi terhadap skema lokal sebelum membuat `Bundle`/`Bundle[]`; skema berbeda, paket tidak ada, atau tipe tidak didukung dilaporkan per rule. Jangan mengubah paket bila validasi gagal. Tolak dua rule yang menulis paket sama.
- Pakai API Device Owner resmi. Status penerapan berarti Android menyimpan konfigurasi yang sama saat dibaca balik, bukan bukti efek OEMConfig. Bukti fisik butuh observasi pengaturan vendor dan pemulihan nilai sebelumnya.
- Android 9+, UI en/id. Tanpa StageNow, bypass izin OS, perubahan Wi-Fi, reset, atau wipe. Gunakan pengaturan lab yang bisa dibalik dan persetujuan terpisah untuk perubahan perangkat yang sulit dibatalkan.

## Bukti selesai

Tes kontrak Go dan isolasi PostgreSQL, round-trip Kotlin, editor Chrome, dan regresi TC22. Demo: ubah satu pengaturan bertingkat Zebra dari dashboard, amati efek nyata, pulihkan nilai awal. TC22 terdeteksi dengan MX, tetapi paket OEMConfig belum terdeteksi saat preflight; gunakan aplikasi resmi dan jangan klaim demo bila belum terpasang atau efek belum teramati.
