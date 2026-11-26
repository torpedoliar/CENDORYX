# Desain perbaikan temuan audit pilot

## Tujuan

Cegah pengiriman ulang perintah lintas enrollment, cegah efek samping ganda akibat ACK gagal, dan pastikan laporan pilot tidak menyatakan lulus tanpa bukti. Ruang lingkup: lima temuan audit `bd83ef3`. Tidak termasuk modul tiket umum, perubahan UI besar, atau optimasi bundle.

## Pendekatan

- **A — indikator aktivitas dan verifikasi reset manual.** Tanpa penyimpanan baru, tetapi gerbang reset tidak otomatis.
- **B — satu catatan per insiden, verifikasi cakupan periode, evaluasi gerbang otomatis.** Siap membedakan insiden bug agen dari operasional rutin dan mencegah penghitungan ganda. **Dipilih.** Gunakan ID tiket sebagai referensi jika tersedia, tanpa integrasi wajib dengan sistem tiket.

## Perintah perangkat

1. Server: akhiri kelayakan klaim perintah nonterminal saat retire atau re-enrollment dalam transaksi yang sama. Pertahankan riwayat, batas tenant, aturan transisi status, dan retry dalam enrollment yang sama. Jangan menyatakan tindakan yang sudah diterima perangkat bisa ditarik kembali. Uji bahwa perintah lama berstatus `sent` tidak dikirim ulang setelah perangkat aktif kembali, sedangkan perintah baru tetap dapat diklaim.
2. Android: simpan ID dan hasil perintah biasa secara persisten sebelum mengirim ACK. Jika ACK sementara gagal, redelivery mengirim ulang hasil, bukan mengeksekusi ulang. Pertahankan kontrak wipe dan reboot. Ini menutup celah setelah hasil tersimpan; tidak menjanjikan eksekusi tepat sekali jika proses mati antara efek platform dan penyimpanan hasil. Uji ACK gagal, restart, lalu redelivery dengan executor palsu.

## Laporan dan gerbang pilot

3. Remote: nol sampel berarti `pending`; tingkat sukses di bawah 90% tidak lulus; mulai 90% memenuhi kriteria remote. Status keseluruhan hanya lulus jika semua kriteria wajib memenuhi syarat.
4. Periode: status dan ekspor hanya tersedia untuk respons sukses yang cocok dengan periode terpilih. Nama CSV mengikuti tanggal respons. Uji perlombaan respons, gagal muat, dan pergantian tanggal.
5. Reset: operator berwenang mencatat satu insiden dengan ID stabil, perangkat, waktu kejadian, klasifikasi (`bug agen`, `bukan bug agen`, `belum diklasifikasi`), dan referensi tiket opsional. `retire` dan `reenroll` tetap menjadi jejak tindakan, bukan pengganti insiden. Bila keduanya bagian dari satu pemulihan, gunakan satu ID insiden. Waktu insiden menentukan periode dalam zona laporan. Batasi data per tenant; pembaca laporan hanya menerima agregat.

### Arti status reset

- `warn`: ada minimal satu insiden terklasifikasi sebagai reset akibat bug agen dalam periode.
- `pending`: belum ada konfirmasi bahwa periode yang dipilih telah ditinjau, atau masih ada insiden yang belum diklasifikasi. Histori tanpa pencatatan tidak otomatis dianggap lengkap.
- `pass`: periode telah ditinjau, seluruh insiden relevan telah diklasifikasi, dan jumlah reset akibat bug agen nol. Simpan konfirmasi dengan periode, lingkup, waktu, dan pemeriksa; perubahan insiden yang memengaruhi periode membuat konfirmasi lama tidak berlaku.

Pencatatan insiden dan review periode menjadi bagian SOP pilot; tidak ada klaim bahwa sistem bisa mendeteksi insiden yang tidak dicatat. Detail penyimpanan dan titik akses operator dipilih di rencana implementasi dengan mengikuti pola otorisasi dan audit yang sudah ada.

## Urutan dan verifikasi

Kerjakan server dan Android dulu, lalu gating remote dan konsistensi CSV, terakhir sumber metrik reset. Saat pencatatan belum tersedia, jangan nyatakan kriteria reset otomatis lulus. Verifikasi dengan integrasi PostgreSQL terisolasi, unit test Android (JDK 17 dan SDK), serta E2E dashboard; sertakan kasus lintas tenant, duplikasi insiden, periode belum ditinjau, dan perubahan data setelah review. Rancangan ini tidak mengubah kode atau menjalankan rollout.
