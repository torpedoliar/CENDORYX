# Kelola policy aplikasi dari inventaris Android

## Tujuan dan pendekatan

Teknisi memilih aplikasi yang sudah terpasang (termasuk bawaan, Play Store, atau APK manual) tanpa mengetik package ID. Pilihan: salin ID manual, sambungkan inventaris ke editor grup, atau buat override per perangkat. Gunakan editor grup: satu sumber aturan dan publish eksplisit, tanpa aturan tersembunyi per perangkat.

## Perilaku

- Dari detail perangkat live, cari package ID. Tampilkan versi, penanda sistem, dan waktu laporan bila tersedia dari data inventaris; tanpa substitusi heartbeat. Bedakan belum ada laporan, gagal muat, dan daftar kosong.
- Status inventaris berasal dari policy grup **terbit**, bukan bukti Android sudah menerapkannya. Pisahkan dari status versi penerapan perangkat yang sudah ada.
- Aksi: tambah/keluarkan dari kiosk dan blokir/hapus blokir. Target hanya policy grup perangkat. Editor mempertahankan draft server dan aturan lain. Teknisi meninjau lalu menyimpan draft, dan publish tetap langkah terpisah.
- Pengguna read-only tidak mendapat aksi edit. Jika policy target tidak bisa dipastikan, jangan menebak. Konflik revisi tidak menimpa perubahan admin lain.
- Tolak tumpang tindih `kiosk.allowlist` dan `apps.blocked`. Kiosk multi-app wajib menyertakan `id.cendoryx.agent`. Jangan menambahkan atau menghapus aturan lain diam-diam.
- Sebelum publish tampilkan grup, jumlah perangkat aktif yang dapat dihitung, dan perubahan aturan aplikasi dibanding versi terbit. Perangkat offline termasuk cakupan, tetapi belum dianggap menerapkan policy.

## Di luar lingkup

Override per perangkat, redesign Kiosk Builder, deploy APK, dan sistem inventaris baru. Uji rollout pada satu perangkat Device Owner dalam grup lab terlebih dahulu.
