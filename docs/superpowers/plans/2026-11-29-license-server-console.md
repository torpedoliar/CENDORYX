# License Server Console Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make the first license easy to issue and align the whole signed-in console with Cendoryx MDM.

**Architecture:** Keep the Go-embedded HTML/CSS/JS console and its existing API contracts. Build a shared signed-in layout and a single licensing entry point over the existing online/offline handlers.

**Tech Stack:** HTML, CSS, JavaScript, Go embed, browser test fixtures.

**Spec:** `docs/superpowers/specs/2026-11-29-license-server-console-design.md`

## Global Constraints

- API, database, aturan penerbitan, batas hak akses, dan kunci yang sudah terpasang tetap sama.
- Wizard setup dan login tidak dirombak pada tahap ini.
- Pakai aset font lokal, bukan CDN. Pertahankan CSP dan perilaku tanpa internet.
- Gunakan data uji, bukan instalasi pengguna. Jangan commit, rebuild installer, atau deploy tanpa permintaan.

## Review Focus

- Viewer tidak mendapat jalan pintas untuk menerbitkan lisensi; aksi owner tetap terbatas.
- Gagal memuat pelanggan tidak ditampilkan sebagai daftar pelanggan kosong.
- File permintaan rusak tidak mengirim request; penolakan API tidak memunculkan status sukses.
- Kode sekali pakai tidak tersisa di riwayat, dan tidak muncul kembali setelah berganti sesi.
- Halaman sempit dan keyboard tetap dapat mengakses menu, formulir, dan hasil.

### Task 1: Shell, ringkasan, dan halaman pendukung

**Files:** `server/internal/licenseserver/ui/index.html`, `style.css`, `app.js`; `server/internal/licenseserver/ui_test.go`.

**Consumes:** `loadAll()`, `enterConsole(op)`, `data-tab`, role classes, and existing page renderers.

**Produces:** the signed-in navigation, the Ringkasan page, and the `data-tab="licenses"` entry point used by Task 2.

- [ ] Tambahkan tes penyajian HTML yang memeriksa Ringkasan, grup Operasional/Administrasi, dan tautan masuk ke Lisensi. Jalankan tes target; pastikan gagal sebelum perubahan.
- [ ] Ganti tab mendatar dengan sidebar responsif. Gunakan token dari `DESIGN.md`, aset lokal, dan pola heading/tabel/status yang konsisten. Batasi perubahan CSS agar login dan setup tetap sama.
- [ ] Jadikan Ringkasan halaman awal. Gunakan hasil API untuk membedakan masih memuat, gagal muat, tidak ada pelanggan, dan tidak ada instalasi. Tampilkan aksi relevan menurut role; jangan hardcode angka.
- [ ] Selaraskan Pelanggan, Instalasi, Operator, Kunci Otoritas, Rilis, Pengaturan, dan Audit. Pertahankan konfirmasi aksi berisiko. Verifikasi di fixture owner/operator/viewer bahwa menu sesuai izin dan perpindahan halaman dapat dilakukan via keyboard di viewport desktop dan sempit.
- [ ] Jalankan kembali `go test ./internal/licenseserver` dari folder `server` dan pastikan tes penyajian serta CSP lulus.

### Task 2: Terbitkan Lisensi

**Files:** `server/internal/licenseserver/ui/index.html`, `style.css`, `app.js`; pemeriksaan browser lokal untuk alur lisensi.

**Consumes:** `data-tab="licenses"` dari Task 1; form kode dan `offline-form`, helper `api()` serta `triggerDownload()` yang sudah ada.

**Produces:** alur pilih metode, isi detail, dan ambil hasil, dengan riwayat kode tetap tersedia.

- [ ] Siapkan fixture browser dengan API lokal/intercept yang mencakup pelanggan kosong, dua jalur sukses, file JSON rusak, dan respons penolakan. Jalankan pemeriksaan tombol dan pilihan metode; konfirmasi gagal pada UI lama.
- [ ] Dari satu aksi Terbitkan Lisensi, tampilkan pilihan Kode aktivasi atau File offline. Gunakan form dan endpoint lama. Bedakan masa berlaku kode dari masa lisensi. Tambahkan input file JSON terbatas ukuran; pakai parser dan validasi yang sama untuk input tempel.
- [ ] Tampilkan aksi Salin kode atau Unduh lisensi hanya setelah respons sukses. Berikan instruksi pelanggan sesuai metode. Bersihkan kode saat meninggalkan alur atau mengakhiri sesi; jangan simpan kode mentah di riwayat atau penyimpanan browser.
- [ ] Ulangi fixture: kedua respons sukses menampilkan hasil yang tepat; JSON rusak tidak mengirim request; respons gagal tidak menampilkan sukses; viewer tidak mendapat CTA; pindah sesi tidak memulihkan kode.
- [ ] Jalankan `node --check ui/app.js` dari `server/internal/licenseserver`, tes Go terkait, pemeriksaan browser desktop/sempit, dan detector Impeccable sesuai instruksi skill. Setelah perubahan kode, jalankan `graphify update .`.
