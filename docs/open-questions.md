# Pertanyaan Terbuka — Cendoryx

Hal-hal yang belum diputuskan. Hapus dari daftar setelah dibuat ADR / masuk dokumen.

## A. Keputusan pemilik produk (diputuskan 2026-10-30)
1. ~~Kanal alert~~ → Email + Telegram (ADR 0010).
2. ~~Role admin~~ → Owner, Admin, Operator Manager, Helpdesk, Viewer.
3. ~~Retensi~~ → default 5 tahun, maks 7 tahun, per kategori (ADR 0010).
4. ~~Region~~ → Cloud di Indonesia + On-Premises (ADR 0010).
5. **Perangkat uji: belum ada.** Pengembangan awal memakai Android Emulator (API 26 & 34). Perlu minimal 1 perangkat Zebra (mis. seri TC) sebelum Fase 2 (OEMConfig/StageNow).
6. ~~Legal~~ → ditangani pemilik.
7. Identitas visual → **menyusul.** Arah visual sudah final (design system v1.0); yang belum: logo final, favicon, ikon aplikasi agent.

## B. Desain teknis (akan diusulkan)
1. **Alur enrollment detail:** isi QR, cara agent menemukan server (Cloud vs LAN on-prem), re-enrollment setelah wipe.
2. **Model Policy:** pewarisan Tenant → Group → Device, resolusi konflik, versioning, status compliance.
3. **Identitas & keamanan perangkat:** sertifikat per Device (mTLS), certificate pinning, perlindungan agar agent tidak bisa di-uninstall / dimatikan.
4. **Kunci signing APK agent:** WAJIB dijaga & dibackup — jika hilang, agent Device Owner tidak bisa diupdate tanpa factory reset semua perangkat.
5. **Update agent:** self-update bertahap (staged rollout), kompatibilitas versi agent ↔ server.
6. **Perilaku offline:** antrian Command (TTL), outbox event di agent, sinkronisasi ulang.
7. **Operasional on-prem:** backup/restore, upgrade, monitoring, spesifikasi minimum.

## C. Desain (diputuskan 2026-10-30, ADR 0013)
1. ~~Peta site~~ → **peta geografis** (MapLibre; on-prem offline memakai PMTiles Indonesia).
2. ~~Kiosk launcher~~ → **grid tile besar berlabel** + header logo + status strip.
3. ~~Custody Report~~ → **pencarian "siapa pegang?" → Timeline (Gantt) → Tabel/export**.
4. ~~Bahasa agent~~ → **policy per Group** (default ikut perangkat) + preferensi bahasa per operator.
