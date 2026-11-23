# ADR 0060: Siklus lisensi dari dashboard

**Status:** Diterapkan, verifikasi pilot masih berjalan (2026-11-23, Task 14).

`instance_license` tetap read-only bagi `cendoryx_app` sebagaimana ADR 0059. Aktivasi dashboard menyimpan berkas lisensi bertanda tangan di `instance_settings`, bukan kolom seat/edisi yang dipercaya langsung. Pembacaan lisensi dashboard dan penghitungan seat memverifikasi berkas dengan keyring dan identitas instalasi sebelum memakai isinya. Lisensi CLI lama tetap dibaca jika belum ada berkas dashboard.

Check-in memakai permintaan bertanda tangan dengan nonce acak. Otoritas menandatangani respons, termasuk status pencabutan, dan mengikatnya ke permintaan tersebut. Ganti server hanya menyimpan URL baru setelah respons sah; koneksi yang gagal mempertahankan lisensi dan tenggang 14 hari. URL produksi wajib HTTPS; HTTP hanya untuk loopback selama pengembangan. Redirect tidak diikuti.

Dashboard dan API pemulihan dibatasi ke instance admin, dengan pengecekan origin untuk perubahan. Kode aktivasi tidak disimpan. Jadwal mencoba check-in tiap 24 jam sejak keberhasilan terakhir, dengan pemeriksaan dan retry per jam. Kegagalan dalam 30 hari sebelum habis memicu banner dan antrean notifikasi dari konfigurasi yang sudah ada.

Paket pemulihan mengembalikan kunci otoritas saja; untuk pindah server tanpa kode baru, Server B juga harus punya registrasi instalasi dan lisensi, lewat restore database atau penerbitan ulang dari permintaan offline.
