# ADR 0040: Catatan implementasi mockup dan status transport

**Status:** Diterima (2026-11-02). Menggantikan catatan yang sebelumnya ditambahkan langsung ke ADR 0004, 0009, dan 0013. ADR-ADR itu sendiri tidak diubah.

## Konteks

Aturan [indeks ADR](README.md) melarang mengubah ADR yang sudah diterima. Catatan implementasi berikut sebelumnya ditambahkan ke badan ADR lama; catatan itu dipindahkan ke sini agar keputusan asli tetap immutable.

## Keputusan

- **Transport:** ADR 0004 tetap keputusan jangka panjang (NATS/MQTT). MVP saat ini memakai HTTPS + bearer credential (ADR 0031); belum ada NATS/MQTT di jalur agent. Bagian status transport ADR 0004 digantikan oleh catatan ini.
- **Login shift (mockup):** satu operator = satu perangkat; login di perangkat lain menutup sesi lama dengan event `session_closed`; operator dari site lain atau ID tak dikenal ditolak; validasi offline memakai daftar operator tersimpan dan event login/logout diantrekan; layar sukses tampil ±2,6 detik lalu masuk kiosk; End shift meminta konfirmasi dan menampilkan durasi pemakaian.
- **Peta (mockup):** memakai Natural Earth 1:50m yang tertanam; worker MapLibre di-embed sebagai Blob URL; pin berdekatan (<150 px) di-cluster; pin menampilkan nama site, online/total, dan LED status terburuk. Produksi tetap memakai PMTiles untuk detail jalan/kota.

## Konsekuensi

Keputusan asli tetap dapat dibaca tanpa perubahan. Catatan ini hanya berlaku untuk implementasi mockup dan status transport saat ini; perubahan keputusan produksi berikutnya harus menjadi ADR baru.
