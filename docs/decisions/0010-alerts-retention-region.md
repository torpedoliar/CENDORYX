# ADR 0010: Alert, Retensi Data, Region

**Status:** Diterima (2026-10-30)

## Kanal alert
- **Email** (SMTP — on-prem memakai SMTP server milik pelanggan) dan **Telegram** (bot per Tenant; Admin menghubungkan chat/grup via kode verifikasi).
- Dirancang sebagai interface `Notifier` agar kanal lain (WhatsApp, webhook) mudah ditambah nanti.
- On-prem tanpa internet: Telegram tidak tersedia, email via SMTP lokal.

## Retensi data
- Default **5 tahun**, dapat diatur per Tenant hingga **maksimum 7 tahun**, per kategori data:
  audit log, custody / shift session, riwayat lokasi, riwayat inventaris, riwayat command.
- Data dihapus otomatis setelah masa retensi (job harian). Sesuai prinsip UU PDP, admin bisa memilih retensi lebih pendek, khususnya untuk **lokasi**.
- **Implikasi teknis:** data time-series (lokasi, heartbeat, custody) disimpan di tabel **partisi bulanan** PostgreSQL. Partisi lama bisa di-*detach*/diarsipkan dan dihapus murah tanpa `DELETE` besar.
- Estimasi kasar 1.000 Device: lokasi tiap 5 menit ≈ 105 juta baris/tahun. Karena itu interval lokasi dapat diatur per Policy, dan heartbeat tidak disimpan sebagai riwayat penuh (hanya ringkasan harian).

## Region & deployment
- **Cendoryx Cloud** dihosting di **Indonesia** (data residency dalam negeri), mis. region Jakarta.
- **Cendoryx On-Premises** tetap tersedia penuh sebagai produk setara (lihat ADR 0002, 0008).
