# Enrollment massal (Task 20)

Dokumen ini mencatat apa yang sudah jalan, apa yang belum, dan batas yang jujur untuk pilot.

## Yang sudah berjalan

- Satu token batch melayani grup, kuota, kedaluwarsa, dan Wi-Fi; kuota dihitung per perangkat berhasil, bukan per percobaan. Retry identitas yang sama sebelum heartbeat mengembalikan perangkat yang sama tanpa memakai kuota tambahan.
- Dashboard menerbitkan batch, menampilkan QR, dan menyediakan tombol **Print enrollment QR sheet** hanya selama token aktif dan APK agent tersedia. Lembar cetak berisi QR, grup, kuota, dan kedaluwarsa; dialog peringatan menyebut token dan kata sandi Wi-Fi mungkin ada di lembar. Setelah lembar ditutup atau halaman dimuat ulang, rahasia hilang; server tidak bisa mencetak ulang. Jika lembar hilang, cabut token lalu terbitkan batch baru.
- **Batch progress** pada baris token menampilkan status, pemakaian/kuota, dan perangkat yang masih terdaftar lewat batch itu (30/50 per halaman). Kuota terpakai dan jumlah perangkat aktif sengaja ditampilkan terpisah: perangkat yang di-retire menurunkan jumlah aktif tanpa mengembalikan kuota.
- Onboarding non-Zebra: layar status agent menampilkan petunjuk dan tombol **Open Accessibility settings**. Membuka pengaturan tidak memberi izin; pengguna tetap menyetujui sendiri. Perangkat Zebra tidak menampilkan bagian ini.

## Batas dan risiko

- Lembar cetak adalah rahasia setara kata sandi: siapa pun yang memindainya bisa mendaftarkan perangkat selama kuota dan masa berlaku tersisa. Jangan simpan PDF di folder bersama.
- QR lama tidak bisa dipakai ulang di perangkat yang sudah terdaftar; pindah batch berarti **retire perangkat lewat UI**, lalu daftarkan ulang dengan token batch baru. Ini sengaja mencegah replay QR curian memindahkan identitas perangkat.
- Halaman progres hanya untuk peran `enrollment.issue` dan tenant sesi; token mentah, hash, kata sandi Wi-Fi, dan payload QR tidak pernah muncul di sana.

## Zebra StageNow / MX — di luar lingkup pilot

**Keputusan pengguna (2026-11-24): StageNow tidak dipakai.** Wi-Fi dan izin perangkat disiapkan operator/admin langsung di perangkat. Karena itu ekspor profil StageNow dan pengujian MX bukan lagi bagian dari Task 20.

Alasan teknis yang dicatat untuk sesi mendatang, bila keputusan berubah:

- Paket `com.symbol.tool.stagenow` 13.0.0.0 dan `com.symbol.mxmf` 13.3.0.0 sudah terpasang di TC22.
- StageNow Studio terpasang di `C:\Program Files (x86)\Symbol Technologies\Staging_Solution`, tetapi harus dijalankan dengan working directory folder tersebut: jika tidak, aplikasi mencari `MxCatalog\DSD_MX_CATALOG.xml` relatif terhadap direktori kerja dan keluar tanpa jendela.
- Database awal `%APPDATA%\StageNow\AST\StageNow.vdb5` harus dibuat oleh Studio sendiri; menyalin template dari folder instalasi menghasilkan "Invalid encryption key". Pada start pertama Studio meminta password FTP; password itu dipakai barcode untuk transfer ke perangkat.
- Format XML/barcode StageNow proprieter dan hanya sah bila dibuat lewat Studio, jadi tidak dibuat dengan tangan.

## Verifikasi

- Go: suite `internal/store` dan tes HTTP batch lulus; `TestEnrollmentBatchProgressTenantScopeAndQuota` mencakup kuota, retry, isolasi tenant, dan pagination; `TestEnrollmentBatchProgressReturnsMetadataWithoutSecrets` mencakup 401/403/404 dan tidak adanya rahasia.
- Web: `tsc`, paritas i18n, kedua build, demo gate, dan `web/dev/e2e-batch-enrollment.cjs` lulus (QR + cetak hanya saat APK ada, lembar cetak hanya QR, reload membuang lembar, progres tanpa rahasia).
- Lab: DB terpisah `t20_lab`, batch kuota 51 berisi 50 agent simulasi (`cmd/loadagent`) + TC22. Progres 51/51 aktif dengan status `exhausted`; registrasi berikutnya memakai token baru dan berjalan normal.
- Regresi TC22 penuh setelah perubahan agent: 33/33, `failures: 0`.
