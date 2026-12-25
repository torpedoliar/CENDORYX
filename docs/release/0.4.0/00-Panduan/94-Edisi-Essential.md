# Yang berubah untuk pelanggan edisi Essential

Sebelumnya beberapa fitur Professional masih bisa dipakai dengan lisensi Essential. Sekarang server menolaknya, dan layar menuliskan **Tersedia di edisi Professional**. Pelanggan Professional, Enterprise, masa coba, dan pemasangan tanpa lisensi tidak terpengaruh.

Status uji: penguncian di layar dan di server, serta terbukanya lagi sesudah naik ke Professional, sudah dicoba di Docker dengan program MDM uji (bukan program rilis).

## Yang tetap jalan

- Semua ponsel dan komputer yang sudah terdaftar tetap terkelola, termasuk PC Windows.
- Kebijakan yang sudah terpasang tetap berlaku. Kiosk tidak lepas sendiri.
- Perubahan lain pada kebijakan itu (misalnya mematikan kamera) tetap bisa disimpan dan diterbitkan.
- Mematikan, mengurangi, menghapus, dan melepas selalu boleh.
- Tidak ada data yang dihapus. Data yang disembunyikan muncul lagi bila edisi dinaikkan.

## Yang tidak bisa lagi di Essential

| Fitur | Yang terasa |
|---|---|
| Kiosk banyak aplikasi | Tidak bisa dibuat, ditambah aplikasinya, atau diubah tampilannya. Kiosk satu aplikasi tetap bisa. |
| Katalog aplikasi | Tidak bisa mengunggah atau memasang aplikasi, juga tidak bisa menambah prasyarat kiosk. |
| Kontrol website | Tidak bisa dinyalakan atau ditambah alamatnya. |
| Shift Mode | Tidak bisa menambah operator atau grup bersama. Laporan serah terima dan pemakaian tidak ditampilkan. |
| OEMConfig Zebra/Honeywell | Tidak bisa ditambah atau diubah. |
| Lokasi GPS | Tidak bisa dinyalakan. Riwayat lokasi tidak ditampilkan. |
| Ekspor | Tombol unduh CSV laporan dikunci. |
| Agen Windows | PC baru ditolak saat mendaftar. Penolakan ini tidak muncul di daftar "Penolakan terbaru"; hanya tercatat di log server. |

Kirim file, tampilan jarak jauh, dan geofence sudah terkunci sejak sebelumnya.

Satu hal perlu diperhatikan: kebijakan yang dikurangi tidak bisa ditambah lagi. Bila pelanggan mematikan kontrol website atau mengeluarkan aplikasi dari kiosk, lalu menerbitkannya, bagian itu baru bisa dipasang kembali setelah naik ke Professional.

## Wipe (hapus isi HP)

Berlaku di semua edisi: hanya pemilik dan admin yang bisa menghapus isi HP. Helpdesk tetap bisa mengunci, menyalakan ulang, dan mengirim pesan.

## Setelah edisi dinaikkan

Fitur terbuka seketika di server. Muat ulang halaman dashboard agar keterangan kuncinya hilang.
