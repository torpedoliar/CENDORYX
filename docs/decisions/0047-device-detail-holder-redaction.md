# ADR 0047: Identitas pemegang pada detail perangkat butuh `custody.read`

**Status:** Diterima (2026-11-04)

## Konteks
ADR 0046 membatasi `GET /v1/custody/sessions` ke `custody.read`, tetapi endpoint perangkat
masih membocorkan identitas operator yang sama: `GET /v1/devices/{id}` dan `GET /v1/devices`
menyertakan `current_shift` (employee ID dan nama operator) untuk semua peran yang memegang
`devices.read` — termasuk `viewer` dan `helpdesk`. Prinsip yang sama berlaku: identitas
pemegang perangkat adalah data pribadi operator.

## Keputusan
1. DTO perangkat selalu membawa `holder_present` (boolean): benar saat ada `shift_session`
   terbuka, tanpa identitas. Ini dipakai bersama semua peran, termasuk mode demo.
2. `current_shift` (employee ID, nama, waktu mulai) hanya dikirim bila peran sesi memegang
   `custody.read` (Owner/Admin/Operator Manager). Mode demo tidak punya sesi, jadi identitas
   selalu diredaksi di sana.
3. Redaksi terjadi di lapisan HTTP (`toDeviceDTO`), bukan di store: store tetap mengembalikan
   `holder_present` tanpa join operator pada daftar perangkat, dan identitas hanya diambil
   pada baca per-perangkat.

## Konsekuensi
- UI detail perangkat menampilkan tiga keadaan: identitas penuh, "ada pemegang tetapi
  identitas disembunyikan", atau "tidak dipegang siapa pun" (i18n EN/ID).
- `GET /v1/devices/{id}` untuk `viewer`/`helpdesk` berubah bentuk respons (hilangnya
  `current_shift`); `holder_present` adalah field baru yang selalu ada.
- RLS dan tenant scoping tidak berubah; keputusan kapabilitas diambil dari `session.Role`,
  bukan dari request.
