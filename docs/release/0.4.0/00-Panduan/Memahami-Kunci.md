# Memahami kunci: r1, k1, dan m1

Panduan ini disusun untuk administrator IT dan operator lisensi yang ingin memahami tiga jenis kunci keamanan di dalam Cendoryx 0.4.0. Anda tidak perlu menghafal kriptografi, cukup mengetahui fungsi setiap kunci dan cara memeriksa kecocokannya tanpa membocorkan rahasia. Mencampur ketiga kunci ini adalah penyebab paling sering munculnya kesalahan "lisensi ditolak".

| Jenis kunci | ID | Fungsi utama | Pemegang kunci privat |
|---|---|---|---|
| Rilis | `r1` | Menandatangani daftar isi paket rilis (*manifest*) agar keaslian berkas installer bisa diperiksa | Vendor |
| Otoritas lisensi | `k1` | Menandatangani lisensi pelanggan | License Server (beserta Paket Pemulihan) |
| Peta | `m1` | Menandatangani paket peta Indonesia | Vendor (kunci privat tidak pernah dikirim) |

Sebagai gambaran sederhana, kunci privat adalah stempel asli yang tidak boleh dibagikan, sedangkan kunci publik dan *fingerprint* (sidik jari berupa deretan huruf dan angka hasil perhitungan SHA-256) adalah contoh cap yang dipakai program untuk memeriksa keaslian stempel tersebut.

## 1. Kunci `k1` pada paket standar 0.4.0

Program MDM menanamkan kunci publik `k1` langsung saat dibuat melalui variabel build `CENDORYX_EMBEDDED_LICENSE_KEYS`. Pada paket standar 0.4.0 ini, hanya ada **satu** kunci yang tertanam, yaitu kunci otoritas `k1` milik License Server vendor (`https://license-cendoryx.santos.co.id`).

Sidik jari (*fingerprint*) yang tertanam adalah:
`53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152` (awalan `53e39545...`).

Nilai ini berasal dari perhitungan SHA-256 atas teks `k1:<kunci publik>`, dan dapat dilihat di `GET /v1/authority/info` pada License Server atau di **Pengaturan**, **Keamanan**, bagian **Sidik jari server lisensi**. **Kode Koneksi** juga membawanya, sehingga Anda tidak perlu mengetiknya. Server MDM hanya menerima lisensi yang ditandatangani oleh License Server dengan kunci otoritas yang sama persis.

## 2. Aturan wajib untuk menjaga kunci `k1`

1. **Segera simpan Paket Pemulihan setelah setup selesai.** License Server baru akan membuat kunci acak saat pertama kali menyala di database kosong. Karena MDM hanya mempercayai kunci yang tertanam saat program dibuat, kunci itu tidak dapat diganti dari sisi MDM. Segera setelah wizard setup License Server selesai, unduh **Paket Pemulihan Terenkripsi**. Di wizard awal, tombolnya **Unduh paket pemulihan** pada **Langkah 2**. Sesudah setup, buka **Pengaturan**, **Keamanan**, lalu kartu **Paket Pemulihan Terenkripsi** dan tekan **Unduh Paket Pemulihan**. Simpan berkasnya di luar server (*offline*) dan simpan frasa sandinya di tempat terpisah. **Peringatan: kehilangan kunci ini berarti semua server MDM yang sudah terpasang harus dibangun ulang dengan kunci baru dan disebar ulang. Tidak ada jalan pintas lain.**
2. **Pulihkan paket lama untuk server cadangan atau pengganti.** Jika server License Server rusak, pindah mesin, atau Anda menyiapkan pemulihan bencana (DR), pasang License Server baru lalu pada wizard setup awal, di **Langkah 2**, buka **Sudah punya paket pemulihan lama? Pulihkan di sini**. Tempel isi paket, isi frasa sandinya, lalu tekan **Pulihkan kunci**. **Ini hanya bisa dilakukan sebelum setup selesai.** Setelah selesai, kunci tidak dapat diganti dengan memulihkan paket. Jangan menekan **Unduh paket pemulihan** sebagai gantinya pada server pengganti karena itu akan membuat kunci baru yang tidak dikenali MDM lama.
3. **Jangan menghapus bersih (*wipe* atau *purge*) License Server produksi.** Jangan menjalankan penghapusan dengan `PURGE=1` pada uninstall Windows MSI, jangan memakai `-Purge`, jangan menghapus volume Docker, dan jangan menjalankan `DROP` atau mengosongkan database. Database kosong membuat License Server menghasilkan kunci acak baru sehingga semua MDM terpasang tidak cocok lagi. Cadangan database saja tanpa Paket Pemulihan tidak menggantikan aturan nomor 1. Jangan pula menjalankan rotasi kunci atau *rekey* sebelum memahami akibatnya pada MDM yang sudah aktif.
4. **Pastikan MDM dan License Server berasal dari paket resmi yang sama.** Kunci publik di atas adalah milik License Server vendor, bukan kunci milik MDM.
5. **Jangan mengandalkan `CENDORYX_LICENSE_PUBLIC_KEY`.** Pengaturan `CENDORYX_LICENSE_PUBLIC_KEY` di `cendoryx.conf` sengaja diabaikan oleh program rilis (di MDM, halaman **Pengaturan**, **Lisensi** lalu menampilkan peringatan bahwa baris itu diabaikan), sehingga tidak bisa dipakai untuk mengganti kunci.

## 3. Jika registrasi atau lisensi ditolak ("kunci otoritas tidak dipercaya")

Jika muncul pesan `license key_id is not trusted by this binary`, lakukan pemeriksaan berurutan:

1. Periksa sidik jari License Server melalui peramban atau terminal di alamat `GET https://license-cendoryx.santos.co.id/v1/authority/info` (atau buka **Pengaturan**, **Keamanan** di License Server).
2. Bandingkan dengan sidik jari paket standar ini: `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`.
3. Bila server MDM berjalan di Linux, masuk lewat SSH (misalnya `ssh user@alamat-server`; ganti sesuai akun dan IP server Anda), pindah ke folder biner MDM (biasanya `/opt/cendoryx/bin`), lalu periksa kunci yang tertanam dengan perintah:

```bash
strings cendoryx | grep -o 'k1:[A-Za-z0-9+/=]*'
```

Keluaran yang benar adalah tepat satu baris bertuliskan `k1:39SvOY3/BPNT4wW/Sv1wRk+R+d93yc7E/VEMaL4zBuc=`.

4. **Arti hasil:**
   - Jika keduanya sama persis, masalahnya bukan di kunci. Periksa jam sistem server atau apakah masa berlaku lisensi sudah habis.
   - Jika berbeda, License Server sedang memakai kunci yang lain. Pulihkan Paket Pemulihan yang benar (aturan nomor 2), atau hubungi vendor bila semua MDM harus dibangun ulang mengikuti kunci License Server saat ini.

## 4. Cara memeriksa kunci tanpa membocorkan rahasia

- **Di MDM:** buka **Pengaturan**, **Lisensi**. Status **Aktif** berarti lisensi lolos diperiksa dengan kunci yang tertanam di MDM. Peringatan `CENDORYX_LICENSE_PUBLIC_KEY diabaikan` berarti baris lama itu masih ada di `cendoryx.conf`.
- **Di License Server:** buka **Pengaturan**, **Keamanan**. Cocokkan beberapa huruf awal **Sidik jari server lisensi**. Rincian kunci ada di **Lanjutan: kunci tanda tangan lisensi**; jangan mengubah apa pun di sana tanpa arahan vendor.
- Jangan pernah menyalin kunci publik penuh secara sembarangan, apalagi kunci privat, ke dalam tiket dukungan, pesan obrolan, atau dokumen umum.

## 5. Kunci peta (`m1`) dan kunci rilis (`r1`)

- Kunci publik peta `m1` dibawa oleh installer dan ditulis ke `CENDORYX_MAP_PUBLIC_KEY` hanya jika nilainya belum ada. Kunci ini tidak pernah diambil dari folder paket peta agar peta palsu tidak bisa lolos.
- Daftar isi paket rilis (*manifest*) diverifikasi memakai berkas `release-signing.pub` di folder `50-Manifest/`. Penjelasan lengkapnya tersedia pada `50-Manifest/70-Memahami-Manifest-dan-Tanda-Tangan.md`.
