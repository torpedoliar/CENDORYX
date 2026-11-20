# ADR 0052: Blocklist aplikasi lewat suspend, dan perintah ring

**Status:** Diterima (2026-11-20). Menutup dua celah vision §5: "allowlist / blocklist aplikasi"
(di luar kiosk) dan "bunyikan alarm".

## Keputusan

1. **Rule `apps`**: `{"blocked": ["com.example.game", ...]}`, maks 100 paket. Agent memakai
   `DevicePolicyManager.setPackagesSuspended` (API 24+), bukan uninstall atau `setApplicationHidden`:
   - aplikasi tetap terpasang (data operator aman), ikon menjadi abu-abu, dan membukanya
     memunculkan pemberitahuan sistem "diblokir oleh admin" — itulah layar #18 untuk aplikasi,
     tanpa activity buatan sendiri;
   - paket yang dikeluarkan dari daftar (atau rule yang dihapus) **dilepas eksplisit** dari set
     yang dicatat agent pada apply sebelumnya, karena Android tidak melepas suspend sendiri;
   - paket agent, `android` dan `com.android.systemui` tidak pernah di-suspend: server menolak
     saat validasi, agent menolak lagi dan melaporkan `failed`;
   - paket yang belum terpasang tidak bisa di-suspend saat ini; re-assert periodik menangkapnya
     setelah terpasang.
2. **Perintah `ring`** (migrasi 0036): tanpa payload. Android memutar suara alarm di stream
   `ALARM` dengan volume maksimum selama 30 detik, lalu mengembalikan volume semula. `succeeded`
   berarti suara mulai diputar. Agent Windows meng-ack `failed` (tidak didukung).

## Alternatif yang ditolak

- `setApplicationHidden`: aplikasi hilang dari launcher tanpa penjelasan ke operator.
- Uninstall: merusak data dan tidak bisa dibalik dari dashboard.

## Konsekuensi

- Layar #18 untuk **situs** tetap belum ada: filter DNS hanya bisa menjawab NXDOMAIN, browser
  menampilkan halaman error-nya sendiri.
- Kedua fitur baru teruji di level JVM/Go/DB; belum diuji di perangkat fisik.
