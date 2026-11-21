# ADR 0054: Reset kunci layar dengan token yang disiapkan saat enrollment

**Status:** Diterima (2026-11-21, keputusan pemilik produk).

## Keputusan

1. **Token saat enrollment.** Pada pass sinkron pertama yang berhasil setelah enrollment (dan sekali
   pada perangkat yang sudah ter-enroll sebelum fitur ini), agent membuat token acak 32 byte,
   mendaftarkannya dengan `DevicePolicyManager.setResetPasswordToken` (API 26+), dan menyimpannya
   terenkripsi kunci Keystore. Android mengaktifkan token seketika bila perangkat belum berkunci,
   atau setelah pembukaan kunci berikutnya. Token yang sudah tersimpan tidak pernah diganti.
2. **Perintah `reset_password`** (migrasi 0037), payload `{"password": "..."}` 4–64 karakter:
   agent memanggil `resetPasswordWithToken`. `failed` dengan alasan bila token belum aktif atau
   password tidak memenuhi kebijakan password perangkat.
3. **Password hanya ada selama perintah hidup:**
   - tidak pernah masuk audit (detail dispatch hanya id, tipe, idempotency key);
   - tidak pernah dikembalikan API admin (`payload` selalu `{}` untuk tipe ini);
   - dihapus dari baris `command` (payload `{}`) saat ack, cancel, atau expire;
   - `toString` aksi di agent menyamarkannya, dan ledger agent hanya menyimpan id + hasil.

## Konsekuensi

- Selama perintah masih antre, password tersimpan plaintext di baris `command` (dilindungi RLS
  dan hak akses database). Umurnya dibatasi TTL perintah 24 jam.
- Terbukti di TC22: reset ke PIN baru berhasil, payload terhapus, API tidak mengembalikan PIN.
