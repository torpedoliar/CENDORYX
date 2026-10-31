# ADR 0014: Token pendaftaran & model kebijakan (dari mockup)

**Status:** Diterima (2026-10-31). Keputusan ini muncul saat membuat mockup Enrollment dan Policies, dan menjadi masukan untuk desain backend.

## Enrollment token
- Satu **token** = satu grup tujuan + Wi-Fi + alamat server, dengan **masa berlaku** (1/7/30/90 hari atau tanpa batas) dan **batas jumlah perangkat** (opsional).
- Status token: **Aktif**, **Kedaluwarsa**, **Batas tercapai**, **Dicabut**. Mencabut token tidak memengaruhi perangkat yang sudah terdaftar.
- QR berisi payload provisioning Android standar (Device Owner): komponen admin agent, URL unduhan APK, checksum tanda tangan APK, Wi-Fi, dan `ADMIN_EXTRAS_BUNDLE` berisi `server` + `token`.
- Kata sandi Wi-Fi **opsional** di QR. Bila disertakan, lembar cetak diberi label rahasia.
- QR Android berlaku untuk **semua merek** (termasuk Zebra/Honeywell). Ekspor profil **StageNow** / **EZConfig** hanya untuk staging tambahan (DataWedge, tombol, setelan OEM).

## Kebijakan (Policy)
- Kebijakan ditetapkan **per grup** dan punya **versi**. Perubahan disimpan sebagai draft lalu **diterbitkan** (versi +1). Perangkat offline menerapkan versi terbaru saat terhubung kembali.
- Pembatasan dimodelkan sebagai **"diizinkan?"** (true/false) agar UI terbaca alami (Diizinkan / Diblokir).
- Setiap fitur yang butuh Android lebih baru dari minSdk 26 mencatat **API minimum**. Editor menampilkan berapa perangkat yang akan mengabaikannya (mis. pencegahan bypass Private DNS butuh Android 10).
- Editor selalu menampilkan **ringkasan kalimat biasa** yang dihasilkan dari isi kebijakan.
- Bagian kebijakan: Keamanan perangkat, Aplikasi (allowlist/blocklist), Akses web (tanpa filter / domain diizinkan / kategori), Kiosk (merujuk profil Kiosk Builder), Lokasi (interval, dengan pemberitahuan ke operator sesuai UU PDP), Pembaruan sistem (otomatis / jendela perawatan / tunda).

## Operator & shift
- Impor operator via CSV dengan kolom `employee_id, name, department, site, active, preferred_language`. Impor berjalan 2 langkah: **pilih file → tinjau per baris** (baru / diperbarui / error), baris bermasalah dilewati.
- Jadwal shift **per site** (zona waktu site). Editor memvalidasi cakupan 24 jam: **celah** memblokir simpan, **tumpang tindih** hanya diperingatkan.
- Aturan login per site: logout otomatis saat idle, pengingat sebelum shift berakhir, toleransi login sebelum shift mulai, PIN setelah scan ID (default **mati**).
