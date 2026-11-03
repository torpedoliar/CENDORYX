# ADR 0043: Lookup identitas perangkat sebelum konteks tenant — reuse pola hash sempit, bukan SECURITY DEFINER

**Status:** Diterima (2026-11-03). Menutup pertanyaan terbuka [ADR 0032 §7](0032-device-identity.md) tentang lookup identitas perangkat sebelum tenant ada. Tidak mengubah ADR 0032.

## Masalah

Autentikasi perangkat (bearer atau mTLS) terjadi **sebelum** server tahu tenant-nya — tenant justru diperoleh dari kredensial. Semua tabel ber-RLS FORCE dan role runtime `NOBYPASSRLS`, jadi query biasa tanpa `app.tenant_id` melihat nol baris. ADR 0032 §7 menawarkan dua jalan: fungsi `SECURITY DEFINER` sempit, atau "tabel indeks global non-tenant berisi hanya hash → tenant", seraya menandai bahwa `SECURITY DEFINER` bertabrakan dengan ADR 0017.

## Keputusan

### 1. Tidak ada SECURITY DEFINER, tidak ada tabel baru — reuse narrow-RLS yang sudah terbukti

Migrasi 0008 sudah memecahkan persoalan yang sama untuk bearer dengan **policy RLS sempit** `device_credential_hash_lookup` yang membuka tepat satu baris saat GUC `app.device_credential_hash` di-set server di transaksi yang sama. Bentuk ini identik dengan `enrollment_token_hash` (ADR 0029) dan selaras ADR 0017: seluruh akses tetap lewat role runtime, tidak pernah lewat fungsi jalur superuser.

Identitas perangkat diletakkan di **`device_credential.secret_hash`** (bytea 32) yang sudah ada:

- `kind='bearer'` → `secret_hash = sha256(raw_secret)` (status quo).
- `kind='mtls-cert'` → `secret_hash = sha256(DER(client_certificate))` — sidik jari sertifikat klien.

`AuthenticateDevice` di-generalisasi menjadi `AuthenticateDeviceByHash(hash []byte, now)`: men-set GUC yang sama, membaca baris `WHERE secret_hash = $1 AND kind = $2 AND revoked_at IS NULL AND expires_at > now`, lalu membaca perangkat di bawah tenant baris itu. Tidak ada kolom/indeks global baru untuk kunci hash: indeks `UNIQUE (tenant_id, secret_hash)` dan `device_credential_one_live` sudah cukup.

### 2. `kind` dipisahkan secara eksplisit

Jalur bearer wajib `kind='bearer'`, jalur cert wajib `kind='mtls-cert'`. Sidik jari cert dan hash bearer sama-sama 32 byte; pemisahan `kind` adalah higiene otorisasi, bukan perlindungan terhadap tabrakan (yang secara praktis mustahil).

### 3. Pencabutan tanpa CRL/OCSP

DB adalah daftar pencabutan (ADR 0032 §5): tampilan baris lewat policy hash tetap ada setelah pencabutan, tetapi query wajib `revoked_at IS NULL`, sehingga cred yang dicabut gagal autentikasi. Tidak ada cache lintas-request di proses server, jadi pencabutan berlaku ≤ latensi satu request. (Cache 60 detik dari ADR 0032 §5 **tidak** diaktifkan untuk sekarang demi kebenaran-pertama; diaktifkan nanti bila beban menuntut, dengan `NOTIFY`.)

### 4. Metadata sertifikat ditambahkan (migrasi 0013)

Kolom baru pada `device_credential` (nullable untuk baris bearer): `serial_number_hex`, `public_key_sha256`, `not_before`, `not_after`, `key_security_level`, `attestation jsonb`. Kolom identitas (`tenant_id`, `device_id`, `secret_hash`, `kind`, `expires_at`, `revoked_at`) tetap, sehingga seluruh logika kedaluwarsa/pencabutan existing berlaku tanpa perubahan.

### 5. `requireDevice` menerima dua jalur selama transisi

`tls.ConnectionState.PeerCertificates[0]` ada → autentikasi via sidik jari cert (mTLS). Tidak ada → bearer (kompatibilitas mundur sampai sunset). Saat sunset bearer selesai, jalur bearer dihapus dan mTLS jadi wajib.

## Konsekuensi

- **Tidak ada permukaan baru yang kuat**: lookup tetap di bawah RLS narrow + GUC, sama seperti bearer dan token enrollment — berkas trip yang sudah diaudit dan teruji lintas-tenant.
- `device_credential.secret_hash` memikul dua makna (hash bearer vs fingerprint cert) yang dibedakan `kind`; dokumentasi kolom diperbarui di migrasi 0008 (tidak diubah — catatan di sini dan 0013).
- `tls.ClientAuth` pada listener agent menjadi sumber identitas; bila tidak ada cert (mis. enrollment yang belum punya sertifikat), jalur bearer tetap.
- Nama `secret_hash` tetap karena mengubah kolom lama dilarang tanpa ADR baru; maknanya kini "hash rahasia ATAU fingerprint sertifikat klien" berdasar `kind`.

## Yang belum
- PKI Device Issuing CA + penerbitan sertifikat (lanjutan, bukan bagian lookup ini).
- Keystore/attestation/CSR di sisi Android.
- `RenewCertificate` dan rotasi.

## Verifikasi
- Integrasi PostgreSQL sebagai `cendoryx_app`: autentikasi hash bearer tetap; autentikasi hash `mtls-cert` (ditiru dengan menyimpan sidik jari hash) mengarah ke device yang benar dan **nol** bila revoked/expired/kind salah; tenant lain tidak bisa membaca (hash salah → `ErrDeviceUnauthenticated`); tanpa GUC role runtime melihat nol baris.