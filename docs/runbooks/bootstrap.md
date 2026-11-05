# Runbook: Bootstrap Partner & Tenant pertama (open-questions B9)

Instalasi baru datang tanpa satu pun tenant — jalur istimewa untuk membuatnya adalah CLI,
bukan HTTP: siapa pun yang bisa menjalankan proses dengan peran database berprivilese
adalah kanal bootstrap, persis seperti pemulihan admin (ADR 0023).

## Prasyarat

- `CENDORYX_DATABASE_URL` menunjuk ke peran yang boleh menulis `partner`/`tenant`
  (`cendoryx_migrator` di development; pemilik instalasi on-prem).
- Kapan pun, `cendoryx-admin license …` untuk memberi tenant lisensinya (ADR 0050).

## Langkah

```bash
# 1. Partner (reseller/MSP; untuk self-host, satu partner internal saja cukup).
cendoryx-admin partner create "PT Mitra Andalan Solusi"

# 2. Tenant pelanggan di bawah partner itu.
cendoryx-admin tenant create <partner-uuid> "Sinar Logam Cikarang"

# 3. Verifikasi + simpan UUID tenant untuk seeding admin.
cendoryx-admin partner tenants <partner-uuid>
```

Pembuatan tenant **ter-audit**: baris `audit_event` `tenant.create` lahir di dalam trail
tenant barunya, aktor `cli:os:<user>`. Pembuatan partner tidak ter-audit di tabel itu
(`audit_event.tenant_id` NOT NULL dan partner belum punya tenant) — rekamannya adalah
invokasi CLI itu sendiri; bila butuh jejak yang lebih kuat, jalankan dari sesi yang
tercatat (bastion/terminal logging).

## Setelah bootstrap

1. Seed admin pertama untuk tenant: jalankan `cmd/seed` dengan tenant terpilih atau buat
   admin via prosedur pemulihan offline (ADR 0023).
2. Aktifkan lisensi: `cendoryx-admin license issue … -tenant <uuid>` lalu `activate`.
3. Masuk dashboard, buat site/group, terbitkan token enrollment.

## Yang sengaja tidak ada

- Endpoint HTTP untuk membuat partner/tenant: permukaan tulis publik untuk bootstrap adalah
  backdoor (doktrin yang sama dengan ADR 0023). Dashboard Partner (multi-tenant) menunggu
  autentikasi partner (Fase 6).
- Self-service signup: butuh Central + billing (rencana T11/T-C4).
