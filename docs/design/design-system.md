# Design System — Cendoryx "Clean Industrial"

**Status:** ✅ **v1.0 — DISETUJUI sebagai patokan desain** (2026-10-30)

| Sumber kebenaran | Lokasi |
|---|---|
| Referensi visual (beku) | [`reference/style-tile-v1.0.html`](reference/style-tile-v1.0.html) — buka dengan double-click |
| Referensi hidup (kode) | `web/src/styletile/StyleTile.tsx` |
| Token warna, font, motion | `web/src/styles/index.css`, `web/src/lib/motion.ts` |
| Komponen dasar | `web/src/components/ui.tsx` |

**Aturan patokan:** semua layar baru wajib memakai token & komponen di atas. Dilarang menulis warna hex,
durasi animasi, atau font langsung di layar. Perubahan pada patokan = naikkan versi (v1.1, v2.0), catat di
§10 *Changelog*, dan bila mendasar buat ADR baru.

## 1. Pengguna & konteks
| Pengguna | Perangkat | Kebutuhan desain |
|---|---|---|
| Admin IT | PC kantor | Padat, cepat, tabel + filter + aksi massal |
| Supervisor / Operator Manager | PC / tablet | Laporan shift, custody, perangkat hilang |
| Operator pabrik | Layar agent di Zebra/Honeywell | Target sentuh besar (≥ 56 px), kontras tinggi, bisa dengan sarung tangan |

## 2. Prinsip
1. **90% tenang, 10% industrial.** Aksen industrial hanya di tempat yang punya arti.
2. **Warna = makna.** Status mengikuti rambu keselamatan **ISO 3864**.
3. **Kuning bukan untuk teks di atas putih.** Kuning hanya untuk isian (fill); teks memakai amber gelap.
4. **Status selalu terlihat**, tanpa membuka detail.
5. **Aksi berbahaya punya zona hazard**, konfirmasi ketik, dan jendela undo.
6. **Offline-first assets:** font di-bundle (tanpa CDN) agar on-prem tertutup tetap jalan.

## 3. Warna
| Token | Light | Dark | Pemakaian |
|---|---|---|---|
| paper | #F6F5F2 | #111315 | Latar aplikasi (putih hangat) |
| surface | #FFFFFF | #181B1E | Kartu, tabel, panel |
| sunken | #EFEEEA | #1F2327 | Header tabel, input, segmented |
| line / line-strong | #E8E6E0 / #D3D0C7 | #2A2E33 / #3A3F45 | Pembatas |
| ink / ink-2 / ink-3 | #1A1C1E / #4D5156 / #62666C | #ECEAE5 / #B4B8BD / #8A8F95 | Teks |
| graphite | #1F2328 | #ECEAE5 | **Tombol utama** |
| safety | #FFC20E | #FFC20E | Aksen: nav aktif, seleksi, tombol aksi pabrik, LED peringatan |
| safety-ink | #8A5A00 | #FFC20E | Teks amber / peringatan |
| ok | #27702B | #5CBF61 | Aman, online, patuh |
| danger | #C62828 | #F0605D | Bahaya, wipe, hilang |
| info | #1565C0 | #6AAEF0 | Informasi |
| idle | #9A9EA4 | #6B7076 | Offline / tidak aktif |

Semua pasangan teks lolos **WCAG AA (≥ 4.5:1)**. Aksen dapat di-override per Tenant/Partner (white-label).

## 4. Tipografi (di-bundle via @fontsource)
| Peran | Font | Ukuran |
|---|---|---|
| Display / angka besar | **Barlow Condensed** 600 | 48 / 40 / 32 |
| Judul halaman (huruf biasa, `title-page`) | Barlow 700 | 24 |
| Judul kartu / dialog | Barlow 700 | 16 / 17 |
| Body | Barlow 400–500 | 15 (default), 13 kecil |
| Label & kepala kolom (`label-mech`, huruf biasa) | Barlow 600 | 13 |
| Data (serial, IMEI, log, waktu) | **JetBrains Mono** 400–500 | 13 |

Angka memakai `tabular-nums`.

## 5. Bentuk & ruang
- Radius lewat token: **8 px** (ubin ikon, lencana), **10 px** (kontrol), **14 px** (kartu), **18 px** (dialog, panel); 10 px (tombol besar agent).
- Bayangan hanya untuk tab aktif (`--shadow-raised`) dan lapisan melayang (`--shadow-pop`); selebihnya garis halus & latar.
- Grid 4 px. Tombol dan isian 40 px. Tinggi baris tabel: **56–64 px** (Comfortable) / **40 px** (Compact).
- Focus ring: 2 px ink + 2 px safety (terlihat di semua latar).

## 6. Komponen khas
- **Kepala kartu** (`card-head`) — ubin ikon, judul tebal 16 px, tombol di kanan.
- **Ubin ikon** (`IconTile`) — ikon di kotak membulat berwarna lembut sesuai nada.
- **Lencana** (`Badge`) — chip bergaris; status tetap lampu + kata.
- **Tab segmen** (`tabListCls`/`tabCls`) — pil putih di atas latar sunken; dipakai tab halaman, detail HP, dan grup.
- **LED** — titik status; berkedip sekali saat berubah lalu stabil. LED "live" punya cincin halus.
- **Asset Tag** — plat logam dengan rivet, mono: `ZBR-TC52-00417`.
- **Battery Gauge** — 10 segmen; merah ≤ 15%, kuning ≤ 35%.
- **Segmented Progress** — bar bersegmen untuk perintah massal (berhasil / gagal / berjalan / antre).
- **Command Timeline** — Queued → Sent → Acknowledged → Succeeded, dengan timestamp mono.
- **Hazard Zone** — strip kuning-hitam **hanya** untuk aksi destruktif; konfirmasi ketik + undo 5 detik.
- **Bulk Action Bar** — muncul dari bawah saat ada seleksi.

## 7. Motion — "mekanis & presisi"
| Token | Durasi | Easing | Pemakaian |
|---|---|---|---|
| instant | 120 ms | snap | hover, press, warna |
| quick | 160 ms | snap | toggle, LED, toast, bulk bar |
| base | 200 ms | snap | drawer, panel, halaman |
| counter | 360 ms | snap | angka bergulir (rolling counter) |
| signal | 900 ms (sekali) | linear | LED blink-on |

`snap = cubic-bezier(0.2, 0, 0, 1)` — cepat di awal, berhenti presisi.
Aturan: **tanpa bounce, tanpa parallax, tanpa animasi dekoratif berulang.** Hormati `prefers-reduced-motion` + toggle "Reduced" di aplikasi.

## 8. Agent (layar operator)
- Latar terang, kontras ≥ 7:1, target ≥ 56 px, tombol utama kuning besar.
- Umpan balik tiga lapis: **warna + getar + bunyi**.
- Login: scan ID card (tombol samping scanner atau tombol layar) atau ketik Employee ID dengan keypad besar.

## 9. Pola UX wajib
| Pola | Aturan |
|---|---|
| **Pencarian global** | `Ctrl K` dari halaman mana pun: serial, IMEI, nama device, Employee ID, nama operator. |
| **Aksi massal** | Seleksi baris → *Bulk Action Bar* grafit muncul dari bawah (160 ms). Baris terpilih: latar safety-soft + strip kuning 3 px di kiri. |
| **Aksi destruktif** | Wipe / factory reset / hapus: Hazard Zone + ketik nama/serial + undo 5 detik. Tidak pernah dari menu konteks tanpa konfirmasi. |
| **Pelacakan perintah** | Setiap Command tampil sebagai *Command Timeline*; perintah massal sebagai *Segmented Progress*. |
| **Status selalu terlihat** | LED + teks (tidak boleh warna saja — buta warna). |
| **Ringkasan policy** | Editor policy selalu menampilkan ringkasan kalimat biasa ("Kamera mati · 3 aplikasi diizinkan · Kiosk aktif"). |
| **Empty state** | Selalu memberi langkah berikut (mis. QR enrollment), bukan sekadar "Tidak ada data". |
| **Detail perangkat** | Panel/drawer dari kanan (200 ms) agar daftar tetap terlihat; URL tetap bisa dibagikan. |
| **Offline/agent tertunda** | Tampilkan "akan diterapkan saat perangkat online" — jangan tampil seolah gagal. |

## 10. Bahasa (i18n)
- English default, Bahasa Indonesia kedua. Semua teks via kunci terjemahan — tidak ada teks hard-coded di layar produksi.
- Desain memberi ruang **+30%** untuk teks Indonesia (umumnya lebih panjang).
- Format waktu 24 jam + zona (`22:41:07 WIB`); angka memakai pemisah sesuai locale.

## 11. Aksesibilitas
- Kontras WCAG AA (dashboard) / ≥ 7:1 (layar operator).
- Semua kontrol bisa dioperasikan keyboard; focus ring ink + safety terlihat di semua tema.
- Hormati `prefers-reduced-motion` + toggle "Reduced" di aplikasi.

## 12. Inventaris layar
| # | Layar | Prioritas mockup |
|---|---|---|
| 1 | Login + 2FA | 2 |
| 2 | **Overview** | **1** |
| 3 | **Devices + detail** | **1** |
| 4 | Enrollment (QR / StageNow) | 2 |
| 5 | Policies & Profiles | 2 |
| 6 | Apps (catalog, allow/block) | 2 |
| 7 | Web Filter | 3 |
| 8 | **Kiosk Builder** | **1** |
| 9 | Operators & Shifts (+ impor CSV) | 2 |
| 10 | **Custody Report** | **1** |
| 11 | Alerts & Reports | 2 |
| 12 | Audit Log | 3 |
| 13 | Settings (perusahaan, admin & role, notifikasi, retensi, lisensi) | 2 |
| 14 | Partner Console | 3 |
| 15 | Agent: proses enrollment | 3 |
| 16 | **Agent: Shift Login** — ✅ mockup (Agent simulator) | **1** |
| 17 | Agent: Kiosk launcher | 2 |
| 18 | Agent: aplikasi/website diblokir | 2 |
| 19 | Agent: izin remote view | 3 |

## 12b. Pola layar khusus (ADR 0013)
- **Peta:** MapLibre dengan gaya Clean Industrial. Marker = jumlah perangkat + LED status terburuk; cluster saat zoom jauh; fallback daftar site.
- **Kiosk launcher:** grid tile ≥ 96 px berlabel, 2 kolom (handheld) / 3–4 (tablet), header logo, status strip tetap, keluar via logo 5× + PIN.
- **Custody:** pencarian "siapa pegang?" → kartu jawaban → Timeline Gantt per hari → Tabel + export.
- **Bahasa agent:** per Group (default ikut perangkat), toggle EN/ID opsional di Shift Login, preferensi operator setelah login.

## 13. Changelog
| Versi | Tanggal | Perubahan |
|---|---|---|
| v1.1 | 2026-12-28 | Gaya membulat mengikuti panel notifikasi: token radius/bayangan baru, ubin ikon, lencana bergaris, tab segmen, judul halaman huruf biasa, label 13 px, tombol/isian 40 px, halaman muncul 200 ms. Beranda memakai baris kelompok notifikasi. Semua menu memakai kepala kartu bersama; huruf mesin hanya untuk data mesin. |
| v1.0.13 | 2026-10-31 | Pola “sumber data”: sakelar Sample/Live di header, panel Live read API dengan badge mode, skeleton loading, error state, pagination, dan catatan kolom yang belum tersedia di backend. Sampel ditandai eksplisit agar tidak disangka produksi. |
| v1.0.12 | 2026-10-31 | Layar Reports (KPI + delta, grafik batang ketersediaan, tren kepatuhan SVG, tabel masalah, pustaka laporan terjadwal, ekspor CSV) dan Audit log (banner integritas + rantai hash contoh, filter, tabel virtual, panel detail dengan request id, idempotency key, dan diff sebelum/sesudah). |
| v1.0.11 | 2026-10-31 | Layar Web filter: strip KPI, tabel aturan domain (mode + cakupan tenant/grup) dengan baris dua tingkat, panel kategori + perlindungan bypass, daftar domain paling sering diblokir. Aturan contoh ditandai jelas tidak ditegakkan. |
| v1.0.10 | 2026-10-31 | Audit konsistensi: token `--on-danger` dan `--accent-on-graphite` menggantikan hex mentah; istilah mode `shared_anonymous` diselaraskan dengan kontrak; header tabel perintah memakai kunci terjemahan; sisa `void` discard dihapus. |
| v1.0.9 | 2026-10-31 | Login dua tahap dan 2FA demo; Alerts dengan status, filter, acknowledgement/snooze lokal; Settings untuk tenant, lima role, Email/Telegram, retensi dan lisensi. Seluruh aksi tetap mockup. |
| v1.0.8 | 2026-10-31 | Rilis APK: form upload, fingerprint SHA-256, riwayat versi, kanal Pilot/Stabil, pengaturan update dan progres simulasi; unduhan manual dan prasyarat di Enrollment. Status contoh/mockup tampil eksplisit. |
| v1.0.7 | 2026-10-31 | Komponen Modal + FormRow, QrCode (SVG offline). Pola editor kebijakan: baris Diizinkan/Diblokir, penanda kuning di kiri baris yang berubah, catatan kompatibilitas Android lama, ringkasan kalimat biasa yang ikut berubah. Pola impor CSV 2 langkah (pilih → tinjau per baris dengan error spesifik). Validasi cakupan shift 24 jam (celah = pola hazard). |
| v1.0.6 | 2026-10-31 | Layar agent: Login (scan/keypad, toggle EN/ID, banner offline), Sukses (hijau + auto-lanjut 2,6 dtk), Gagal (merah + getar), lembar End shift, layar Shift selesai. Bingkai perangkat dipakai bersama (`DeviceFrame`) dengan tombol scan samping kuning. |
| v1.0.5 | 2026-10-31 | Pola Kiosk Builder: editor 3 kolom (aplikasi · pengaturan · pratinjau langsung), daftar yang bisa diseret, status draft/terbit + versi, pratinjau perangkat memakai warna tetap (tidak ikut tema dashboard), tile mengisi layar per baris lalu berlanjut ke halaman berikutnya. |
| v1.0.4 | 2026-10-31 | Pola Custody: kartu jawaban "siapa pegang?", timeline Gantt per hari dengan pita shift, garis "sekarang", tanda sesi aktif (cincin kuning) dan tidak logout (garis putus merah). |
| v1.0.3 | 2026-10-31 | Komponen SiteMap (MapLibre, pin site + cluster, gaya peta light/dark). |
| v1.0.2 | 2026-10-31 | Token warna shift (`--shift-1/2/3`) dan `--scrim`. Komponen baru: Checkbox (mixed), FilterSelect, KV, SignalBars, PageHeader, Toast, Command Palette. |
| v1.0.1 | 2026-10-30 | Tambah pola layar khusus: peta, kiosk, custody, bahasa agent (ADR 0013). |
| v1.0 | 2026-10-30 | Style tile disetujui pemilik produk sebagai patokan desain. Logo masih placeholder. |
