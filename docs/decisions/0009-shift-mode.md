# ADR 0009: Shift Mode & Custody

**Status:** Diterima (2026-10-30)

## Konteks
Perangkat di pabrik umumnya dipakai bergantian antar shift. Pelanggan butuh tahu **siapa memegang perangkat apa dan kapan** (penelusuran perangkat hilang/rusak), tapi tidak semua pelanggan mau operator login.

## Keputusan
Tiga Device Mode, dipilih per Group:

| Mode | Login | Custody tercatat sebagai |
|---|---|---|
| **Dedicated** | Tidak | Device ditetapkan ke satu Operator/fungsi oleh Admin |
| **Shared – Login** | Ya, dengan **Employee ID** | Operator per Shift Session |
| **Shared – Anonymous** | Tidak | Site/Group + jadwal Shift saja (tanpa nama Operator) |

### Login operator (Shared – Login)
- Operator memasukkan **Employee ID** — diketik, atau di-scan dari barcode/QR ID card memakai scanner perangkat (Zebra DataWedge / Honeywell scanner / kamera).
- Opsional per Tenant: PIN tambahan (default **mati**).
- Data Operator: input manual di dashboard **dan** impor CSV/Excel (kolom: employee_id, nama, departemen, site, status aktif).
- Validasi login bisa **offline**: agent menyimpan cache daftar Operator yang diizinkan untuk Group-nya (di-hash), disinkronkan berkala.
- Logout: manual oleh Operator, atau otomatis saat layar terkunci/idle lebih dari N menit (opsional).

### Saat ganti shift
- **Hanya laporan pemakaian** (sesuai keputusan): tidak ada wipe data aplikasi atau kewajiban docking.
- Shift didefinisikan per Site (nama, jam mulai–selesai, zona waktu).

### Laporan (fitur penting)
- **Custody history:** timeline per Device dan per Operator.
- **Usage report:** durasi pemakaian per Operator / per Shift / per Device.
- **Last holder:** untuk Device offline/hilang, tampilkan Operator terakhir, lokasi terakhir, dan baterai terakhir.
- Export CSV/Excel.

## Konsekuensi
- Mode Anonymous tidak bisa menjawab "siapa", hanya "di mana & kapan" — dashboard harus menjelaskan hal ini kepada Admin.
- Event Shift Session disimpan meskipun agent offline, lalu dikirim saat terhubung kembali (outbox lokal).

## Perilaku login (dari mockup, 2026-10-31)
- **Satu operator = satu perangkat.** Jika operator login di perangkat B saat masih tercatat memegang perangkat A, sesi di A **ditutup otomatis** (event `session_closed`) dan operator diberi tahu di layar sukses.
- **Operator dari site lain ditolak** dengan pesan yang menyebut site asal operator dan site perangkat.
- **ID tidak dikenal ditolak** dan diarahkan untuk menghubungi supervisor.
- **Offline:** login divalidasi dari daftar operator tersimpan. Event `login` / `logout` diberi status *antre* dan dikirim saat perangkat terhubung kembali.
- Layar sukses tampil ±2,6 detik lalu otomatis masuk ke kiosk launcher. Bahasa berganti ke bahasa pilihan operator (ADR 0013 §4) dan kembali ke default Group saat End shift.
- **End shift** selalu meminta konfirmasi dan menampilkan lama pemakaian.
