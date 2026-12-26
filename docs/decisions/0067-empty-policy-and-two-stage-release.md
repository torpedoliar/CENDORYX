# ADR 0067: Kebijakan kosong dan pelepasan HP dua tahap

- Status: Diterapkan di cabang `fix/sim-server-040` (server). Web dan APK menyusul.

## Konteks

HP yang dipindah ke grup tanpa kebijakan terbit menerima 204 dan menyimpan aturan lama. HP yang dilepas
kredensialnya dicabut saat itu juga, sehingga tidak pernah mendengar bahwa aturannya harus dicabut.

## Keputusan 1: tanpa kebijakan = kebijakan kosong

- `GET /v1/agent/policy` tanpa versi terbit menjawab 200 dengan `rules:{}` dan versi penanda `2147483647`
  (agent 0.3.0/0.4.0 menolak versi 0). Server menyimpan penanda sebagai `0`.
- Hanya grup yang benar-benar terbaca di tenant perangkat dan tidak punya versi terbit yang mendapat
  jawaban itu. Kesalahan baca, grup tidak sah, atau grup tak terlihat (tenant salah) menjadi 500.

## Konsekuensi

- HP yang **sudah** berada di grup tanpa kebijakan terbit akan mencabut aturan lamanya begitu server naik.
  Tulis di catatan rilis.
- Rollback server mengembalikan 204; HP menyimpan aturan terakhir yang diterimanya (kosong).

## Keputusan 2: pelepasan dua tahap, diputuskan server

1. Admin melepas: `retired_at` terisi seketika (jatah bebas, perintah batal, shift tutup). HP Android dengan
   kredensial hidup tidak dicabut; `release_requested_at` diisi dan bel dibunyikan.
2. Kredensial itu hanya boleh ke policy, heartbeat, signal, dan commands; sisanya 409.
3. Heartbeat yang melaporkan kebijakan kosong `applied` mengisi `released_at` dan mencabut kredensial.
4. Windows, HP tanpa kredensial hidup, dan retire otomatis sesudah wipe tetap mencabut seketika.
5. Daftar ulang di tengah pelepasan mencabut kredensial lama dan mengosongkan kedua kolom.

Admin: `DELETE` menjawab `release_state` `pending|done`; `GET /v1/devices/{id}` memberi `release_state` dan
`release_deadline` hanya untuk pelepasan dua tahap; `GET /v1/devices?releasing=true` mendaftar yang menunggu.

### Batas

- Aturan dicabut hanya oleh jawaban 200 dari server yang di-pin; 401, 204, sertifikat habis, tanpa jaringan,
  dan waktu lama tidak mencabut apa pun. Tidak ada jalan memicu pelepasan dari HP.
- HP offline menyelesaikannya saat tersambung lagi selama kredensial belum kedaluwarsa (sertifikat 30 hari,
  tidak diperpanjang selama pelepasan). Lewat itu perlu USB `-Reprovision` atau reset.
- Rollback server saat ada pelepasan berjalan: HP mendapat 401 dan daftar ulang gagal di indeks
  `device_credential_one_live`. Selesaikan atau cabut kredensialnya dulu.

## Keputusan 3: jendela online 20 menit untuk semua platform

Android melapor tiap 15 menit, jadi jendela 5 menit menampilkan HP sehat sebagai Offline. Satu konstanta
(`store.onlineWindow`, 20 menit) dipakai status perangkat, preflight kiosk, dan lantai ambang offline tenant.
`POST /v1/agent/signal` ikut memperbarui `last_seen_at`, paling sering sekali per menit. Konsekuensi: perangkat
yang benar-benar mati baru tampil Offline sesudah 20 menit.
