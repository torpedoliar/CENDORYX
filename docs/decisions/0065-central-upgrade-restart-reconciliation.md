# ADR 0065: Rekonsiliasi pasca-restart tugas upgrade konsol pusat

- Status: Accepted
- Tanggal: 2026-12-15
- Konteks: Item 258 (Konsol Pusat), Task 14

## Konteks

Tugas `upgrade_official` dieksekusi asinkron: `cendoryx-updater` menerima bundle, lalu
melakukan swap/restart di latar belakang sementara MDM mencatat `public.update_run` dan baris
`public.remote_task_execution` berstatus `executing`. Bila MDM (atau seluruh host) restart di
tengah proses, status akhir bisa tidak diketahui: baris tugas tetap `executing`, sedangkan
updater mungkin sudah selesai, sudah rollback, atau sudah memigrasi database lalu berhenti.

Tanpa rekonsiliasi, tiga kegagalan berbeda tersembunyi di balik satu status: upgrade yang
berhasil terlihat "macet", rollback pasca-migrasi bisa tergoda untuk "di-downgrade" MSI otomatis
(database sudah maju, biner lama tidak cocok), dan hasil tak pasti bisa memicu eksekusi ulang.

## Keputusan

Saat startup, `TaskRunner.ReconcileStartup` membaca `update_run` yang tertaut ke tiap tugas
upgrade yang masih `executing` (via `update_run_id` di meta tugas, fallback `triggered_by =
central:<task id>`) lalu mengklasifikasikan hasilnya:

| status `update_run` | migrasi/restore tercatat | status tugas |
|---|---|---|
| `succeeded` | — | `succeeded` |
| `rolled_back` / `failed` | ya | `manual_recovery_required` + `backup_ref` (basename dump pra-upgrade) |
| `rolled_back` / `failed` | tidak | `failed` |
| `running` atau tak terbaca | — | `manual_check_required` |

- Upgrade **tidak pernah** diulang otomatis; rekonsiliasi hanya mengubah status dan melaporkan.
- `backup_ref` disimpan sebagai basename saja (kolom additive `backup_ref` di
  `remote_task_execution`); direktori dump tetap di data dir updater.
- Bukti migrasi (`migrations_applied`, `db_restored`) dipersistensikan dari record updater ke
  `update_run` (kolom additive) saat rekonsiliasi menutup run, sehingga keputusan recovery
  tidak bergantung pada tebakan.
- Tidak ada tombol downgrade MSI otomatis. UI hanya menampilkan status `Perlu Pemulihan Manual`
  / `Perlu Pemeriksaan Manual` beserta referensi backup; pemulihan mengikuti runbook manual yang
  didukung.

## Alternatif yang ditolak

- **Menjalankan ulang upgrade**: berbahaya setelah migrasi; bisa menerapkan paket dua kali.
- **Downgrade MSI otomatis saat rollback pasca-migrasi**: database sudah dimigrasi; MSI lama
  tidak dapat dipasangkan dengan aman. Runbook manual adalah satu-satunya jalur yang didukung.
- **Menandai semua baris `executing` sebagai `manual_check_required`**: membuang informasi
  yang tersedia lokal dan membuat upgrade sukses terlihat macet.

## Konsekuensi

- Baris `executing` milik tugas non-upgrade tetap menjadi `manual_check_required` seperti
  sebelumnya.
- `update_run` yang `running` saat restart dianggap ambigu (manual check), bukan kegagalan.
- Semua perubahan skema bersifat expand-only; biner N-1 tetap berjalan.
