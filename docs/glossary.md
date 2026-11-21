# Glosarium Domain — Cendoryx

Bahasa bersama untuk produk, kode, dan dokumentasi. Gunakan istilah ini secara konsisten.

| Istilah | Definisi |
|---|---|
| **Platform** | Instalasi Cendoryx itu sendiri (Cloud atau satu On-Prem). |
| **Portal Pusat** | Sistem milik Cendoryx untuk penjualan, billing, penerbitan lisensi, dan download. |
| **Partner** | Reseller / MSP yang mengelola beberapa Tenant. |
| **Tenant** | Satu pelanggan (perusahaan). Batas isolasi data. |
| **Site** | Lokasi fisik milik Tenant (mis. Pabrik Cikarang, Gudang Surabaya). |
| **Group** | Kumpulan perangkat dalam Tenant untuk penargetan Policy (mis. "Scanner Gudang"). |
| **Device** | Perangkat terkelola (Android atau Windows). |
| **Agent** | Aplikasi Cendoryx yang berjalan di Device dan menegakkan Policy. |
| **Enrollment** | Proses mendaftarkan Device ke Tenant (mis. via QR). |
| **Enrollment Token** | Token sekali/berulang pakai yang mengikat Device baru ke Tenant/Group. |
| **Policy** | Kumpulan aturan yang diberlakukan ke Device (keamanan, aplikasi, website, kiosk). |
| **Profile** | Bundel Policy + aplikasi + konfigurasi yang ditetapkan ke Group. |
| **Command** | Perintah satu kali ke Device (lock, wipe, reboot, install). Punya status: queued → sent → acknowledged → succeeded/failed. |
| **App Catalog** | Daftar aplikasi (APK/MSI) yang disimpan di Platform untuk didistribusikan. |
| **Allowlist / Blocklist** | Daftar aplikasi atau domain yang diizinkan / diblokir. |
| **Kiosk** | Mode di mana Device dikunci ke satu atau beberapa aplikasi. |
| **Device Mode** | **Dedicated** (fungsi tetap), **Shared – Login** (operator login per sesi), atau **Shared – Anonymous** (dipakai bergantian tanpa login). |
| **Operator** | Pekerja yang memakai Device (bukan Admin). Diidentifikasi dengan **Employee ID** (nomor ID card pegawai). |
| **Employee ID** | Nomor ID card pegawai; unik per Tenant. Diketik atau di-scan (barcode/QR) saat login. |
| **Preferred Language** | Bahasa pilihan Operator di layar agent; diterapkan setelah login (ADR 0013). |
| **Kiosk Launcher** | Layar utama agent dalam mode kiosk: grid tile aplikasi yang diizinkan, header, dan status strip. |
| **Shift** | Jadwal kerja (mis. Shift 1 07:00–15:00). |
| **Shift Session** | Periode Operator memakai Device, dari login hingga logout. Hanya ada di mode Shared – Login. |
| **Custody** | Catatan siapa (Operator) atau di mana (Site/Group) sebuah Device berada pada waktu tertentu. Dipakai untuk menelusuri Device hilang/rusak. |
| **OEM Config** | Konfigurasi khusus vendor (Zebra MX, Honeywell) yang dikirim via managed configuration. |
| **Seat** | Satu unit lisensi = satu Device terdaftar. |
| **License** | Dokumen bertanda tangan digital: jumlah Seat, edisi fitur, tipe (monthly/yearly/perpetual), tanggal kedaluwarsa, akhir maintenance. |
| **Maintenance** | Hak update & support untuk lisensi Perpetual. |
| **Admin** | Pengguna dashboard dengan Role dalam Partner/Tenant. |
| **Role** | **Owner** (penuh + billing/lisensi), **Admin** (kelola Device/Policy), **Operator Manager** (kelola Operator & laporan shift), **Helpdesk** (lihat Device + remote action), **Viewer** (baca saja). |
| **Audit Log** | Catatan tak dapat diubah atas setiap aksi Admin. |

## Matriks peran → kapabilitas

| Kapabilitas | Owner | Admin | Operator Manager | Helpdesk | Viewer |
|---|---|---|---|---|---|
| `devices.read` | ✅ | ✅ | ✅ | ✅ | ✅ |
| `devices.manage` | ✅ | ✅ | — | ✅ | — |
| `policies.write` | ✅ | ✅ | — | — | — |
| `people.manage` | ✅ | ✅ | ✅ | — | — |
| `settings.write` | ✅ | — | — | — | — |
| `reports.read` | ✅ | ✅ | ✅ | ✅ | ✅ |
| `custody.read` | ✅ | ✅ | ✅ | — | — |
| `alerts.read` | ✅ | ✅ | ✅ | ✅ | ✅ |
| `alerts.acknowledge` | ✅ | ✅ | ✅ | ✅ | — |
| `audit.read` | ✅ | ✅ | — | — | — |
| `devices.command` | ✅ | ✅ | — | ✅ | — |
| `policies.publish` | ✅ | ✅ | — | — | — |
| `enrollment.issue` | ✅ | ✅ | — | — | — |
| `devices.retire` | ✅ | ✅ | — | — | — |
| `org.manage` (site, grup) | ✅ | ✅ | — | — | — |
| `admins.manage` (admin, reset kata sandi) | ✅ | — | — | — | — |

`server/internal/auth/rbac.go` adalah satu-satunya sumber implementasi matriks ini; fasilitas tidak dikenal ditolak (fail closed).
