# Catatan rilis dan temuan update 0.6.0 (MDM dan License Server)

Catatan ini dibuat pada 2026-12-30 untuk perubahan sejak rilis 0.5.0. Pembacanya adalah admin IT, operator License Server, staf penjualan, dan pengelola layanan yang menyiapkan rilis 0.6.0.

Untuk panduan pelanggan non-IT, buka [Memperbarui server lewat dashboard](63-Update-dari-Web.md). Untuk panduan harian License Server, buka [Panduan operasional lisensi](../00-Panduan/Operasional-Lisensi.md). Catatan versi sebelumnya ada di [Temuan update 0.5.0](../../0.5.0/40-Update/Temuan-Update-0.5.0.md).

> **Status paket 0.6.0:** paket rilis 0.6.0 **sudah dibangun** (APK `versionCode` 30, MSI agen `0.6.0.0`, manifest `r1` 15 dan 9 artefak terverifikasi, `SHA256SUMS.txt` tiap folder lulus). Ukuran dan hash SHA-256 tiap berkas ada di `01-INSTALLER/RINGKASAN-ARTEFAK.md` dan `SHA256SUMS.txt`; pemasangan dan pembaruan memakai paket akhir ini belum diuji.

## Yang baru di 0.6.0

- **Pembaruan dipandu empat langkah di dashboard.** Admin server cukup membuka **Pengaturan**, **Server**, tab **Pembaruan** lalu mengikuti langkah **Periksa**, **Pilih waktu**, **Berjalan**, dan **Selesai** tanpa membuka terminal.
- **Pilihan waktu dan hapus pasang otomatis tiap malam.** Pengaturan pasang otomatis tiap malam (`updates_window_enabled` / `updates_window_time`) dihapus agar setiap versi selalu memerlukan persetujuan admin. Pilihan **Malam ini** memakai **Jam pembaruan** (`central_maintenance_window`, bawaan 01.00–04.00 zona waktu lokal, misalnya WIB).
- **Pembaruan lebih aman saat gagal atau listrik padam (mulai mesin pembaru 0.6.0).**
  - Catatan langkah ditulis ke disk sebelum tiap tahap dimulai (`BinDir/updater-journal.json`).
  - Di Linux, server dihentikan dulu sebelum cadangan database diambil agar data yang masuk tidak hilang saat pemulihan.
  - Penggantian biner yang gagal di tengah (misalnya disk penuh) kini mengembalikan biner lama.
  - Pembaru hanya mencatat `rolled_back` setelah memastikan versi lama sungguh sehat (`/readyz` siap dan `/v1/version` cocok).
  - Penggantian diri pembaru tidak lagi menyisakan celah tanpa berkas biner, dan pemulihan sesudah listrik padam menyelesaikan penggantian pembaru.
- **Lima hasil pembaruan yang jelas.** `ok` (berhasil), `not_started` (belum ada yang diubah; tombol **Periksa lagi**), `restored` (kembali ke versi lama dan pemeriksaan sistem menyatakan data kembali atau tidak berubah), `check` (kembali, tetapi data belum terbukti kembali penuh — layar tidak menulis "Data aman", melainkan waktu cadangan pra-pembaruan, kontak penyedia, nomor pemasangan, dan tombol **Buat cadangan sekarang**), dan `help` (belum pulih, hubungi penyedia layanan dengan kontak dan nomor pemasangan).
- **Unggah berkas tanpa internet diperiksa dulu.** Berkas diverifikasi tanda tangan, keutuhan, produk, platform, dan versinya oleh server sebelum disimpan sementara; tidak langsung dipasang dan tidak memanggil pembaru.
- **Hapus cadangan lama dari layar.** Menyimpan 3 cadangan terbaru, arsip `pre-upgrade` terbaru, dump `pre-update-*` terbaru, dan dump milik pembaruan gagal selama belum ada pembaruan yang berhasil sesudahnya.
- **Laporan kegagalan yang aman.** Hanya berisi kolom teknis terdaftar (tanpa teks galat PostgreSQL mentah, nomor seri HP, nama perusahaan, email admin, alamat, atau jumlah HP). Dikirim ke License Server 0.6.0 dan dapat diunduh sebagai berkas teks.
- **Perbaikan bug cadangan Windows (0.2.6–0.5.0).** Bila sandi peran database cadangan berisi garis miring (`/`), cadangan dari layar dan terjadwal di Windows 0.2.6 sampai 0.5.0 gagal (`invalid database DSN format for pg_dump`). Cadangan sebelum pembaruan tidak terdampak; Linux, Docker, dan License Server tidak terdampak. Mulai 0.6.0, URL cadangan dienkode ulang otomatis saat pemasangan atau naik versi tanpa mengganti sandinya dan tanpa langkah admin.
- **Tombol Rollback Windows (`Rollback ke v<versi>`).** Saat naik versi dari 0.4.0/0.5.0 lewat MSI baru, paket MSI versi lama disalin dari cache Windows Installer (`LocalPackage`) ke `data\updater-cache\` selama folder aman (bukan *junction*). Tombol tetap hanya muncul sesudah pembaruan dari dashboard.
- **Verifikasi kode 2FA di awal wizard.** Kode 6 angka diperiksa langsung pada langkah Admin; bila kode kedaluwarsa saat menyelesaikan wizard, hanya isian kode yang diminta ulang.
- **Kontak bantuan per pelanggan dan catatan rilis terstruktur.** License Server menyediakan isian **Kontak bantuan: nama** dan **Kontak bantuan: telepon**, pencarian nomor pemasangan `CDX-XXXX-XXXX`, penanda `[security]`, dan catatan rilis `[id]`/`[en]` format `Judul | Teks` lewat `cmd/release sign -notes-file -security`.
- **Pengingat pembaruan di lonceng Notifikasi.** Khusus admin server (`update.available`, `update.overdue_30`, `update.overdue_60`, `update.security`, `update.unsupported`, `update.not_started`). Menggantikan email Inggris "[Cendoryx] Update available".
- **Unduhan daring lebih kecil.** Server MDM meminta berkas sesuai platform (`?target=`), sehingga tidak mengunduh arsip semua platform.
- **Docker:** layar dashboard menampilkan versi terpasang, versi baru, daftar perubahan, dan kontak penyedia layanan (**Pembaruan server ini**), tanpa langkah Periksa/Pilih waktu, unggah berkas, atau Rollback.

## Migrasi database baru

- **MDM `0073_update_approval.sql`** (hanya menambah): tabel `update_approval` dan kolom bukti hasil di `update_run` (`data_unchanged`, `recovered`, `reason_code`, `step`, `detail`, `report_sent_at`, `report_attempts`).
- **License Server `0017_support_and_update_reports.sql`** (hanya menambah): `license_customer.support_name`, `support_phone`, dan tabel `license_update_report`.
- **Urutan rilis wajib:** License Server **0.6.0** dulu, lalu MDM **0.6.0**.
- **Lompatan dari 0.5.0 atau 0.4.0 ke 0.6.0:** yang memasang masih pembaru lama; wajib cadangan penuh dan ruang disk kosong minimal **5 GB**, serta jangan matikan server.

## Hasil uji pembaruan Linux (API dan peramban Chrome nyata)

Uji mesin pembaru dilakukan pada 30 Desember 2026 di kontainer systemd `--network none` (Ubuntu 24.04 dan Debian 12) memakai paket uji bertanda tangan uji (jalur berkas lewat API):

| Skenario | Hasil | Catatan |
|---|---|---|
| 0.5.0 → 0.6.0-uji → 0.6.1-uji (Ubuntu 24.04 & Debian 12, kecil & 1.069 MB) | LULUS | Data identik, HP 3/3. Dashboard mati terukur 0,6–7,6 dtk **di NVMe PC pengembang (bukan janji waktu)**. |
| Sengaja gagal di migrasi dan gagal `/readyz` (dari 0.5.0 dan 0.6.0) | LULUS | Pada kasus uji Linux ini kembali ke versi lama, data identik, HP 3/3, cadangan sesudahnya berhasil. |
| Listrik mati di `verify`, `backup`, `install`, `migrate`, `check`, dan `restore` (mesin 0.6.0) | LULUS | Pulih otomatis dalam 13–60 dtk di lab; tidak ada data hilang. |
| Listrik mati saat pembaru mengganti dirinya (uji ulang `127c1ec`) | LULUS | Sebelum diperbaiki sempat gagal (`203/EXEC`); sesudah perbaikan pulih otomatis dalam 13–15 dtk. |
| Hasil lama tampil sesaat sesudah berhasil (uji ulang `127c1ec`) | LULUS | Sebelum diperbaiki tampil ±3,4 dtk; sesudah perbaikan `last_result=null` lalu `ok`. |
| Berkas palsu/rusak/salah platform/salah produk/lebih lama | LULUS | Semua ditolak `422` tanpa mengubah versi maupun data. |
| Jadwal "malam ini" (tepat waktu, dibatalkan, lewat saat mati, nyala masih di jendela) | LULUS | Semua sesuai kontrak. |
| Rollback dashboard (0.6.1→0.6.0 dan 0.6.0→0.5.0) lalu Backup sekarang | LULUS | Data identik, HP 3/3, backup `succeeded`. |
| Laporan gagal ke License Server uji (isi + LS 0.6.0 + LS 0.5.0, **`127c1ec`**) | LULUS | Uji dengan galat PostgreSQL berisi serial uji (`gagalserial-061`): isi terkirim persis kolom terdaftar + tanda tangan, 0 teks galat mentah/serial/nama/email. Diterima LS 0.6.0 (`{status: ok, report_id}`, `license_update_report`, `customer_update_failed`, `report.status=sent`, kontak & `install_code` tampil). LS 0.5.0 mengembalikan `405` tanpa merusak unduhan/check-in. **Hasil lama `127c1ec`:** percobaan kirim pertama tertunda 1 jam (baru terkirim setelah restart). Koreksi **`038eeae`** mengubah pengiriman agar tidak menunda 1 jam sebelum kirim pertama gagal, **belum diukur ulang menyeluruh**. |
| **Listrik mati pada lompatan pembaru 0.5.0 → 0.6.0 (`3b`)** | **`127c1ec`: GAGAL / `038eeae`: LULUS (uji ulang khusus `3b`)** | Pada **`127c1ec`**, sisa run `running` dari `0.5.0` membuat `0.6.0` menolak pembaruan berikutnya (`409 update_running`). Pada biner koreksi **`038eeae`**, uji ulang khusus kasus **`3b`** di lab Linux (`0.5.0` terputus → `0.6.0` → `0.6.1`) **berhasil** (riwayat `running` yatim ditutup saat menyala, `detail.superseded`). **Catatan:** seluruh rangkaian K10 **tidak** diulang pada `038eeae`. Listrik mati tepat saat migrasi `0.5.0` tetap butuh terminal penyedia. |

### Hasil uji layar dashboard 0.6.0 di peramban Chrome nyata (Linux offline, Ubuntu 24.04)

| Skenario | Hasil | Bukti utama |
|---|---|---|
| 0.5.0 → 0.6.0-uji dari dashboard 0.5.0 (Unggah & Terapkan) | LULUS | `/v1/version=0.6.0-uji`, migrasi 70→71 (`0073`), HP 3/3, dashboard mati 0,6 dtk di lab. Tampilan JS 0.5.0 tetap tampil sampai halaman dimuat ulang. |
| Alur sukses 0.6.0 → 0.6.1 lewat layar empat langkah + muat ulang penuh | LULUS | Cek 5 baris, **Berjalan** → **Server sedang dipasang ulang** → muat ulang penuh → **Berhasil. Versi 0.6.1-uji sudah terpasang**, HP 3/3, dashboard mati 1,7 dtk di lab. |
| Gagal migrasi (`0074`) lewat layar + tombol **Buat cadangan sekarang** + **Unduh laporan** | LULUS | Versi/biner kembali `0.6.0-uji`, `db_restored=true`, `data_unchanged=false` → layar menampilkan bentuk **`check`** (**Ada 1 hal yang perlu dicek**, tanpa "Data aman"). Klik **Buat cadangan sekarang** menampilkan **Cadangan berhasil dibuat** (bukan bukti data kembali penuh). Unduhan laporan hanya berisi kolom terdaftar tanpa teks galat mentah. |
| Lanjut memperbarui dari hasil lama (K9 `cd43f31`, tanpa ubah DB) | LULUS | Kartu **Pasang dari berkas lain** / **Ada versi lebih baru** muncul untuk hasil aman (`ok`, `not_started`, `restored`, `check`), tidak muncul untuk `help`/aktif/terjadwal; gagal migrasi lalu lanjut unggah paket benar ke `0.6.1-uji-fix` lulus, HP 3/3, dashboard mati 1,0 dtk di lab. |
| Tes unit, paritas i18n (`3974` kunci), dan e2e layar `1280`/`390` ID/EN (`cd43f31` & `de1e25e`) | LULUS | Semua fase `new`, `check`, `time`, `run`, `result`, `next`, `help`, `upload`, `docker`, `banner`, `access` lulus. |
| Kontak penyedia + nomor pemasangan & **Periksa lagi** di `not_started` (Putaran 3, `de1e25e`) | LULUS (e2e + server) | `Kontak: <nama>, <telepon>` (kosong = tanpa baris kontak) dan `Nomor pemasangan: CDX-XXXX-XXXX` tampil di hasil `help`/`check`, layar **Periksa** (lisensi, layanan pembaru, cadangan gagal), halaman menunggu > 30 menit, laporan `stopped`, riwayat `manual_recovery_required`, dan spanduk `help` — tetap dikirim server meski LS mati (`TestGuidedUpdatePage`). Tombol **Periksa lagi** pada `not_started` membuka **Periksa sebelum mulai** (tawaran daring) atau **Pasang dari satu berkas** (asal unggah/tanpa tawaran). Lab Chrome Linux nyata tidak diulang pada Putaran 3 (hanya perubahan `web/`). |

## Hasil uji pembaruan Windows (VM Windows 11, jalur API)

Uji dilakukan pada 30 Desember 2026 di VM Windows 11 (`fitur/pembaruan-060`, MSI `0.5.0` dan `0.4.0` resmi + paket uji bertanda tangan uji, 3 HP simulasi, jalur API tanpa layar K9):

| Skenario | Hasil | Catatan |
|---|---|---|
| `0.5.0 → 0.6.0-uji`, `0.6.0-uji → 0.6.1-uji`, `0.4.0 → 0.6.0-uji` | LULUS | Data identik, HP 3/3, **Rollback** tersedia; bug sandi cadangan `/` pada `0.4.0` ikut terperbaiki sesudah naik. Dashboard mati terukur 17,7–22,3 dtk **di VM pengembang (bukan janji waktu)**. |
| Gagal migrasi (`0074`, `gagalmigrasi`) | LULUS | `rolled_back`/`migration_failed`, `kind=check`, `recovered=true`, installer `1603`, data identik (44 tabel), HP 3/3, cadangan sesudahnya berhasil. |
| **Gagal sehat sesudah mulai (`gagalsehat`, `/readyz` 503)** | **LULUS (diperbaiki `0ce4bf2`, `0515df4`)** | Sebelumnya layanan `0.6.1` tetap melayani `503` karena layanan yang masih hidup tidak di-restart. Sesudah `0ce4bf2` (`RunRollbackStop` sebelum restore, `RunRollbackStart` memverifikasi `/readyz` dan `/v1/version`, `REINSTALLMODE=amus`) dan `0515df4` (gagal `WaitReady` sesudah migrasi dicatat `not_healthy`, bukan `migration_failed`; `data_unchanged=true` hanya dengan bukti positif log), di VM pulih sendiri tanpa intervensi (`rolled_back`, `recovered=true`, `kind=check` karena data tidak terbukti kembali), dashboard mati 129,8 dtk, HP 3/3. |
| Listrik mati saat `backup` dan `verify` | LULUS | `not_started`/`rolled_back` (`interrupted`), `data_unchanged=true`, `recovered=true`, kembali ke `0.6.0-uji`; boot kedua `idle`. |
| Listrik mati saat `migrate` (`psql` lambat) | LULUS dengan catatan | Sesudah menyala, MSI meneruskan `setup.ps1 -Mode install` sampai selesai di `0.6.1-uji` (bukan kembali ke `0.6.0`). |
| **Listrik mati saat `install` (MSI menyalin), `RunSetup`, `check`, atau sesudah `approve`** | **LULUS (diperbaiki)** | Catatan status/konfigurasi ditulis tahan padam (`updater-state.json`, `updater.conf.valid`) dan tugas boot `SYSTEM` (`recovery.ps1`) memulihkan sendiri. Lulus di VM: `verify`, `backup`, `install`, `migrate`, `check`, dan `RunSetup` (perbaikan `/fa` paling banyak sekali per run dari salinan `Windows\Installer` tepercaya yang lolos identitas, atau rollback ke versi lama sehat 216 dtk), reboot kedua nyata `idle` tanpa repair ganda. `0.5.0` belum punya pemulih ini; perlindungan hanya aktif sesudah pembaru `0.6.0` terpasang. |
| **Cache palsu / paket salah identitas / repair ganda (`A`, `B`, `D`, `E`)** | **LULUS (`f40a7f9`, `e6ca032`, `6447725`)** | `updater-cache` palsu diabaikan; berkas non-MSI di luar `Windows\Installer`, paket salah identitas (`Test-MsiIdentity` mengembalikan satu `[bool]`), dan run yang sudah direpair ditolak dengan layar `help` tanpa repair. `Find-CachedCopy` (`e6ca032`, `6447725`) memakai tepat satu salinan sah di `Windows\Installer` bila paket terdaftar rusak (211 cek lulus di uji statis PS 5.1/7; `0` atau `>1` kandidat atau tanpa salinan sah = layar `help`). |
| **Disk penuh di tengah pemasangan (`InstallValidate`)** | **LULUS** | Volume `C:` penuh saat `InstallValidate` ditolak bersih `1603` sebelum berkas disalin, kembali ke `0.6.0-uji`, 44 tabel sama, HP 3/3. *(Disk penuh tepat saat `pg_dump` Windows belum tercapai/belum diuji.)* |
| Disk penuh ditolak sebelum mulai (`409 checks_failed` / `507`) | LULUS | Tidak ada run, data dan HP `0.6.0-uji` tidak berubah. |
| Berkas palsu/rusak/Linux/LS/lebih lama, unggah saat `updater-cache` terkunci | LULUS | Semua berkas tidak sah ditolak `422`; unggah saat cache terkunci tetap berhasil. |
| Jadwal "malam ini" (`ontime`, `cancel`, `missed`, `late`) | LULUS | Semua sesuai kontrak. |
| Rollback dashboard + cadangan lalu naik lagi | LULUS | Data identik, HP 3/3, cadangan `succeeded`. |
| Pembaruan daring dari License Server `0.6.0-uji` (`offer`, `now`, versi ditarik) | LULUS | Unduhan daring, pasang ke `0.6.1-uji` (dashboard mati 15,5 dtk di VM), dan rilis ditarik ditolak `blocked`/`release_withdrawn`. |

## Hasil uji kapasitas (simulasi 10.000 HP pada 0.5.0, 4 vCPU / 8 GB)

Pengukuran dilakukan pada kode 0.5.0 dengan server 4 vCPU / 8 GB (PC pengembang, proxy tiruan, 10.000 HP simulasi):

| Keadaan | Hasil terukur (4 vCPU / 8 GB) |
|---|---|
| Pendaftaran 10.000 HP | 77 detik (130 HP/detik), gagal 0. |
| Pemakaian sehari-hari (10 menit) | Lancar: dashboard ≤ 0,27 dtk, perintah 11–14 ms, CPU `api` ~0,14 inti. |
| Kebijakan ke semua 10.000 HP (antrean 200/detik) | Lancar: dashboard ≤ 0,26 dtk, sampai ke semua HP dalam ±50 dtk. |
| Restart `api` | Putus ±5–7 dtk, semua HP tersambung kembali dalam 10,7–11,7 dtk. |
| Lonjakan ekstrem: semua 10.000 HP check-in serentak | **Tidak lancar:** dashboard macet 1,5–1,9 dtk, perintah 5–13 dtk, 503 sementara; semua HP pulih. |
| Lonjakan ekstrem + hasil perintah semua 10.000 HP serentak | **Tidak lancar:** dashboard macet 0,8–8 dtk, perintah 8–29 dtk, 503 sementara; semua HP pulih. |

- **Saran kapasitas:** **5.000 HP per server 4 vCPU / 8 GB** (terukur pada uji sebelumnya: serentak ≤ 0,26 dtk; serentak + hasil perintah 0,42–1,11 dtk).
- **Untuk 10.000 HP:** yang sudah terukur hanya **dua server 4 vCPU / 8 GB** (masing-masing ≤ 5.000 HP). Satu server 8 vCPU / 16 GB masih perkiraan wajar, **belum terbukti** secara sah (PC pengembang menjadi pembatas saat pengujian).
- **Dugaan pembatas utama:** CPU (puncak 94–98% pada lonjakan 4 vCPU); memori dan disk tulis bukan masalah utama.

## Masalah yang diketahui

- **Sisa run `running` dari pembaru 0.5.0 yang terputus (`127c1ec` vs `038eeae`):** pada `127c1ec`, hal ini membuat 0.6.0 menolak pembaruan berikutnya dengan `409 update_running`. Koreksi `038eeae` menutup riwayat `running` yatim saat menyala (`detail.superseded`), dan uji ulang khusus kasus `3b` (`0.5.0` terputus → `0.6.0` → `0.6.1`) lulus di lab Linux (rangkaian K10 penuh tidak diulang). Listrik mati tepat saat migrasi oleh pembaru 0.5.0 tetap perlu perbaikan penyedia lewat terminal (lihat bagian penyedia di [63-Update-dari-Web.md](63-Update-dari-Web.md)).
- **Batas pemulihan otomatis Windows (pasca-perbaikan):**
  - Masalah layanan tidak sehat sesudah mulai (`503`) dan listrik padam saat `install`, `RunSetup`, `check`, atau sesudah `approve` **sudah diperbaiki** (`0ce4bf2`, `0515df4`, `30b3d38`, `f40a7f9`, `e6ca032`, `6447725`) dan lulus uji ulang di VM dengan pemulih boot `SYSTEM`.
  - **Batas yang tetap berlaku:** bila paket di `Windows\Installer` salah identitas atau rusak tanpa satu salinan sah, layar menampilkan **`help`** (hubungi penyedia layanan), bukan pulih otomatis. Perlindungan ini hanya berlaku untuk pembaruan yang **dijalankan pembaru 0.6.0** (memasang 0.6.0 dari 0.5.0 masih memakai pembaru 0.5.0). Pada kasus gagal sehat sesudah migrasi, `kind=check` ditampilkan karena data belum terbukti kembali penuh.
- **Docker:** dashboard hanya menampilkan info (**Pembaruan server ini**), tanpa langkah Periksa/Pilih waktu, unggah berkas, atau Rollback.
- **Folder `updater-backups`:** masih berada di dalam folder data (hak akses grup baca; pemindahan ke folder milik root ditunda sesudah 0.6.0).
- **Volume PostgreSQL terpisah:** belum dihitung pemeriksaan ruang disk (`disk`).
- **Lama dashboard mati:** pada Linux mulai 0.6.0, dashboard berhenti sejak tahap **Menyimpan cadangan** (bukan baru saat pemasangan) agar data tidak hilang bila pemulihan diperlukan; lamanya bergantung ukuran database dan kecepatan disk server. **Jangan menjanjikan angka waktu**.
- **Teks layar tahap berhenti di Linux:** teks di layar tahap 3 masih menyebut dashboard mulai berhenti di tahap 3, padahal pada Linux 0.6.0 dashboard sudah berhenti sejak tahap 2 (**Menyimpan cadangan**).
- **Perbedaan kalimat Riwayat vs banner hasil gagal (`check`):** saat `db_restored=true` dan `data_unchanged=false`, layar utama dengan tepat memakai bentuk `check` (tanpa "Data aman"), tetapi baris keterangan di **Riwayat pembaruan** teramati masih menulis "Program dan data sudah kembali ke versi sebelumnya. Tidak perlu tindakan."
- **Beranda mendahulukan hasil terakhir:** sesudah `result` ada, spanduk **Beranda** tetap menampilkan hasil terakhir di atas tawaran baru; admin membuka **Pengaturan**, **Server**, **Pembaruan** untuk memakai kartu langkah berikutnya (`cd43f31`).
- **Layar 0.5.0 tidak memuat ulang sendiri:** sesudah naik dari 0.5.0 ke 0.6.0 lewat dashboard 0.5.0, peramban perlu dimuat ulang agar tampilan 0.6.0 muncul.
- **Pesan lokasi disk penuh (`127c1ec` vs `038eeae`):** pada `038eeae` dan K9 `cd43f31`, pesan sudah menyebut jenis disk (**Disk tempat data**, **Disk tempat program**, **Disk tempat berkas sementara**, **Disk database**) dan `disk_free_bytes` dibaca dari volume yang penuh (di `127c1ec` sebelumnya masih terbaca dari volume data). Perilaku volume terpisah pasca-`038eeae` belum diulang menyeluruh di lab.
- **Laporan gagal pertama tertunda 1 jam (`127c1ec` vs `038eeae`):** pada uji lama `127c1ec`, percobaan kirim pertama menandai waktu coba sebelum run ditutup sehingga baru terkirim 1 jam kemudian (atau setelah restart server). Koreksi `038eeae` mengirim laporan pada tick sesudah run selesai dan hanya menunda 1 jam sesudah pengiriman yang gagal; **belum diukur ulang menyeluruh**.
- **Syarat ruang `/tmp` Linux (`127c1ec` vs `038eeae`):** pada `127c1ec`, rumus 4B + 1 GiB sekitar 3× lebih ketat daripada puncak pemakaian nyata (612 MB untuk berkas 214 MB). Pada `038eeae`, cadangan volume khusus folder sementara diturunkan menjadi `256 MiB` (belum diulang menyeluruh di lab).
- **Masalah `customer_update_failed` di License Server:** sudah tampil di lonceng **Notifikasi**, tetapi belum tampil di ringkasan **Beranda**.

## Yang belum diuji (dan penanda paket)

- **Paket akhir 0.6.0:** sudah dibangun: installer Windows/Linux/Docker (`cendoryx-server-0.6.0-x64.msi` 42.882.609 byte, `cendoryx-license-server-0.6.0-x64.msi` 37.286.600 byte, `cendoryx-agent-0.6.0-x64.msi` 2.392.064 byte, `cendoryx-agent-0.6.0.apk` 3.744.743 byte), `SHA256SUMS.txt` per folder, manifest `r1` terverifikasi (15 dan 9 artefak), `versionCode` APK 30, MSI agen 0.6.0.0. Pengujian pasang baru/pembaruan/rollback memakai paket akhir ini masih menunggu.
- **Belum diuji:** pengulangan menyeluruh rangkaian K10 Linux pada `038eeae` (termasuk waktu kirim pertama laporan gagal, `disk_free_bytes` volume terpisah, dan batas `256 MiB` volume sementara — yang diulang hanya kasus `3b`), disk penuh tepat saat `pg_dump` Windows, layar K9 langsung di Windows nyata (baru diuji di Chrome Linux + jalur API Windows), laporan ke License Server dari Windows nyata (baru diuji ke License Server uji di VM untuk kasus `gagalmigrasi`), Putaran 3 (`de1e25e`) di lab Chrome Linux nyata (baru e2e ID/EN 1280/390 dan tes server), klik tombol **Rollback** lewat layar dashboard 0.6.0, jadwal/batal lewat layar (baru e2e API palsu dan tes API), 390 px dan bahasa Inggris di lab Chrome Linux nyata (baru e2e API palsu), **HP fisik**, **pendaftaran QR**, **Windows Server**, **lisensi resmi**, `arm64`, paket Linux `online`, reboot server nyata, beban biasa 1 jam pada 10.000 HP, dan server 8 vCPU / 16 GB yang sah.
