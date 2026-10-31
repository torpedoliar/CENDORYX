# ADR 0008: Lisensi bertanda tangan Ed25519

**Status:** Diterima (2026-10-30)

**Keputusan:** Portal Pusat menerbitkan file lisensi bertanda tangan Ed25519 berisi: tenant/instance ID, jumlah Seat, edisi, tipe (monthly/yearly/perpetual), expiry, maintenance_until. Server memverifikasi dengan public key yang tertanam.
- Online: aktivasi & perpanjangan otomatis.
- Offline: upload file / QR, terikat ke Instance ID.
- Habis masa langganan: grace period → mode baca-saja (policy di perangkat tetap berlaku).
- Perpetual: berlaku selamanya untuk versi yang dirilis sebelum `maintenance_until`.
