# Task 20 — Enrollment massal

Admin pilot perlu menerbitkan satu batch untuk banyak perangkat, mencetak QR, dan memantau hasil tanpa mencatat token di luar alur penerbitan kecuali pada lembar yang sengaja disimpan.

## Pendekatan

- Disetujui: gunakan token yang sudah punya grup, batas penggunaan, kedaluwarsa, dan Wi-Fi. Tampilkan lembar saat penerbitan dan gunakan dialog cetak browser untuk PDF. Progres tetap dapat dibuka tanpa rahasia.
- Ditolak: cetak ulang dari dashboard. Itu memerlukan penyimpanan token aktif yang bisa dipulihkan. Jika lembar hilang, cabut token lalu terbitkan batch baru.

## Kontrak

- QR Android berlaku untuk semua merek; cetak hanya dari hasil penerbitan yang masih terbuka. Token, Wi-Fi password, dan QR tidak masuk URL dashboard, penyimpanan browser, log, atau respons progres. PDF adalah rahasia; beri peringatan sebelum cetak. Tidak ada dependensi PDF baru.
- Progres dibatasi `enrollment.issue` dan tenant sesi. Tampilkan status, penggunaan/kuota, dan daftar perangkat saat ini melalui `enrolled_via_token_id`; kuota terpakai bukan sinonim jumlah perangkat karena retry dan perpindahan dapat mengubah hasil.
- Zebra: spike StageNow/MX di TC22 dengan alat resmi. Hanya sebut profil XML/barcode kompatibel setelah impor dan uji nyata; jangan meniru format proprieter dengan QR biasa. Izin hanya melalui mekanisme vendor yang didukung untuk perangkat milik organisasi.
- Non-Zebra: checklist dengan tombol membuka Pengaturan Aksesibilitas; persetujuan tetap pada pengguna perangkat. Checklist tidak mengaktifkan layanan sendiri dan tidak mengklaim izin yang belum ada.
- Android 9+ pilot, en/id, tanpa reset atau wipe tanpa izin terpisah. Demo: cetak lembar dan tampilkan 50 perangkat simulasi serta satu TC22. Task tetap `[~]` bila gerbang vendor atau demo belum terverifikasi.
