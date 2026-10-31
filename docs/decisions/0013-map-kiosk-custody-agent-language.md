# ADR 0013: Peta geo, Kiosk launcher, Custody Report, bahasa agent

**Status:** Diterima (2026-10-30)
Pemilik produk memilih **peta geografis** untuk no. 1. Untuk no. 2–4 pemilik meminta "sesuai best practice". Keputusan di bawah mengikuti praktik umum MDM rugged (SOTI, Zebra Enterprise Home Screen, Honeywell Launcher).

## 1. Peta site — peta geografis
- Library: **MapLibre GL JS** (open-source, vector tiles).
- Gaya peta kustom **Clean Industrial**: latar kertas pucat, jalan abu-abu tipis, tanpa POI berwarna. Marker site menampilkan jumlah perangkat + LED status terburuk di site tersebut. Cluster saat zoom jauh.
- Peta yang sama dipakai untuk **lokasi GPS perangkat** dan **geofence** (Fase 4).
- **Sumber tile:**
  - Cloud: tile vector dari penyedia (mis. MapTiler / Protomaps hosted), dikonfigurasi lewat env.
  - **On-prem offline: file PMTiles wilayah Indonesia** (Protomaps) disajikan langsung oleh server Cendoryx. Tidak butuh internet. Ukuran akan diukur saat implementasi; tersedia opsi ekstrak per provinsi untuk menghemat disk.
  - Fallback bila tile tidak tersedia: daftar site + koordinat (peta disembunyikan, bukan error).
- Koordinat site diisi admin (pilih di peta / ketik lat-long).

## 2. Kiosk launcher — grid tile besar
- **Grid tile berlabel** (ikon + nama aplikasi). Default 2 kolom di handheld 4–6", 3–4 kolom di tablet. Tile minimal 96 × 96 px, bisa dipakai dengan sarung tangan.
- Maksimal ±8 tile per halaman; lebih dari itu menjadi halaman yang bisa digeser. Satu aplikasi = mode **single-app** (langsung terbuka, tanpa launcher).
- **Header:** logo pelanggan (opsional) + nama perangkat / Group.
- **Status strip tetap:** operator & shift (bila Shared – Login), baterai, Wi-Fi, jam, tombol **End shift**.
- Urutan tile, ukuran grid, wallpaper, dan logo diatur di **Kiosk Builder** dengan preview perangkat langsung.
- **Keluar mode kiosk untuk teknisi:** gestur tersembunyi (ketuk logo 5×) + PIN admin. Setiap kali dipakai dicatat ke Audit Log.

## 3. Custody Report — cari dulu, lalu timeline, lalu tabel
Laporan disusun dari pertanyaan yang paling sering diajukan: *"Siapa memegang perangkat X pada waktu T?"*
1. **Kotak pencarian di atas:** perangkat **atau** Employee ID + tanggal/jam. Jawabannya berupa kartu: operator, shift, waktu login–logout, lokasi & baterai terakhir.
2. **Tampilan utama: Timeline (Gantt) per hari.** Satu baris per perangkat, batang per Shift Session diberi warna per shift, kolom shift sebagai latar. Celah (perangkat tidak dipegang siapa pun) dan sesi yang tidak di-logout langsung terlihat.
3. **Tab Tabel** untuk audit dan **export CSV/Excel** (filter site, group, shift, operator, rentang tanggal).
- Detail perangkat dan profil operator memakai komponen timeline yang sama (riwayat per perangkat / per orang).
- Mode **Shared – Anonymous** hanya menampilkan site/group + shift, dengan keterangan bahwa nama operator tidak dicatat.

## 4. Bahasa layar agent — policy per Group, bisa disesuaikan per operator
- Setelan Group: **Ikuti bahasa perangkat** (default) | **English** | **Bahasa Indonesia**.
- Opsi policy "**Operator boleh ganti bahasa**": tombol EN/ID kecil di layar Shift Login.
- **Bahasa preferensi operator** (kolom `preferred_language` di data Operator / impor CSV) diterapkan otomatis setelah login dan kembali ke default Group saat logout.
- Alasan: perangkat pabrik sering dikunci di English oleh vendor, sementara operator lebih nyaman berbahasa Indonesia. Pesan keselamatan dan pemblokiran harus dipahami operator.

## Catatan implementasi (2026-10-31)
- Mockup memakai peta dasar **Natural Earth 1:50m** (Indonesia + negara tetangga, ±160 KB GeoJSON) yang tertanam di aplikasi, jadi berfungsi tanpa internet. Produksi tetap memakai PMTiles agar detail jalan dan kota tersedia.
- Worker MapLibre di-embed sebagai Blob URL (classic worker), sehingga tidak ada file worker terpisah yang harus diambil. Ini penting untuk on-prem tertutup.
- Pin site yang berdekatan di layar (< 150 px) digabung menjadi satu **cluster pin**. Klik untuk zoom; pin akan terpisah.
- Pin menampilkan nama site, *online / total*, dan LED status terburuk yang berkedip bila ada masalah.
