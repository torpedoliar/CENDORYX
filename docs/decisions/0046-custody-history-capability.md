# ADR 0046: Kapabilitas baca riwayat custody (`custody.read`)

**Status:** Diterima (2026-11-04)

## Konteks
`GET /v1/custody/sessions` mengembalikan riwayat shift session: ID pegawai dan nama operator
yang memegang perangkat, kapan, dan alasan penutupan. Ini data pribadi operator (glosarium
"Custody"), lebih sensitif daripada daftar perangkat biasa. Awalnya endpoint memakai
`devices.read`, sehingga peran `viewer` (baca saja) ikut bisa melihat ID pegawai dan nama
operator.

`reports.read` juga tidak cukup: kedua kapabilitas itu saat ini diberikan ke kelima peran,
jadi memindahkan endpoint ke `reports.read` tidak benar-benar membatasi siapa pun.

## Keputusan
Tambahkan kapabilitas khusus `custody.read` dan berikan ke peran yang memang memiliki data
operator dan laporan shift: **Owner**, **Admin**, dan **Operator Manager**. `viewer` dan
`helpdesk` tetap memegang `devices.read` untuk inventaris perangkat, tetapi tidak mendapat
akses ke riwayat pribadi pemegang perangkat.

`GET /v1/custody/sessions` memeriksa `custody.read` (bukan `devices.read`). RLS tetap
mematok tenant dari sesi; `tenant_id` dari request tidak pernah dipercaya.

## Konsekuensi
- `viewer` dan `helpdesk` yang perlu melihat riwayat custody harus diberi peran lain, atau
  kapabilitasnya diperluas lewat matriks di `server/internal/auth/rbac.go` bila kebutuhan
  itu muncul.
- Matriks peran (docs/glossary.md) dan daftar endpoint (server/README.md) ikut diperbarui.
