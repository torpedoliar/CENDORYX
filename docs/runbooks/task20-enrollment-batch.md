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

## Zebra StageNow / MX

Paket `com.symbol.tool.stagenow` 13.0.0.0 dan `com.symbol.mxmf` 13.3.0.0 terpasang di TC22, tetapi **profil StageNow belum dibuat atau diuji**:

- StageNow Studio (alat pembuat profil XML/barcode resmi) tidak ada di mesin build ini.
- Format XML/barcode StageNow bersifat proprieter vendor; membuatnya dengan tangan di luar Studio akan menghasilkan berkas yang tidak bisa diimpor, jadi tidak dilakukan.
- Izin yang bergantung pada MX (mis. aksesibilitas/media projection setelah QR DO) juga belum diuji karena tidak ada profil resmi yang menjalankannya.

Langkah sebelum fitur ini dipakai di pilot: pasang StageNow Studio resmi di mesin build, buat profil Wi-Fi + pemasangan agent, impor dan jalankan di TC22, catat izin mana yang benar-benar diberikan tanpa menyentuh pengguna, lalu simpan profil yang terbukti di repositori dokumen (bukan token atau kata sandi). Sampai itu selesai, ekspor StageNow **tidak** diklaim sebagai fitur.

## Verifikasi

- Go: suite `internal/store` dan tes HTTP batch lulus; `TestEnrollmentBatchProgressTenantScopeAndQuota` mencakup kuota, retry, isolasi tenant, dan pagination; `TestEnrollmentBatchProgressReturnsMetadataWithoutSecrets` mencakup 401/403/404 dan tidak adanya rahasia.
- Web: `tsc`, paritas i18n, kedua build, demo gate, dan `web/dev/e2e-batch-enrollment.cjs` lulus (QR + cetak hanya saat APK ada, lembar cetak hanya QR, reload membuang lembar, progres tanpa rahasia).
- Lab: DB terpisah `t20_lab`, batch kuota 51 berisi 50 agent simulasi (`cmd/loadagent`) + TC22. Progres 51/51 aktif dengan status `exhausted`; registrasi berikutnya memakai token baru dan berjalan normal.
- Regresi TC22 penuh setelah perubahan agent: 33/33, `failures: 0`.
