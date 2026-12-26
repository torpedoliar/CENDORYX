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
