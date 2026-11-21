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

## Site, group, dan admin pertama

Dashboard belum punya layar untuk membuat site atau group, jadi CLI yang sama
menyelesaikan bootstrap sampai token enrollment pertama bisa diterbitkan. Semua langkah di
bawah ter-audit di trail tenant (`site.create`, `group.create`, `admin.create`, aktor
`cli:os:<user>`).

```bash
# 4. Site = pabrik/gudang. Zona waktu wajib nama IANA: laporan pemakaian dihitung per
#    hari lokal site.
cendoryx-admin site create <tenant-uuid> "Cikarang Plant" Asia/Jakarta

# 5. Group di bawah site, sekaligus policy kosongnya (satu policy per group). Mode custody:
#    dedicated | shared_login (Check In operator) | shared_anonymous.
cendoryx-admin group create <tenant-uuid> <site-uuid> "Warehouse Scanners" shared_login

# 6. Admin pertama. Password lewat environment (min. 12 karakter), tidak lewat argumen,
#    supaya tidak tercatat di riwayat shell. 2FA mulai mati; aktifkan setelah login
#    pertama (Pengaturan > Keamanan) atau dengan `cendoryx-admin enable-2fa <email>`.
CENDORYX_ADMIN_PASSWORD='...' cendoryx-admin admin create <tenant-uuid> owner@pabrik.co.id owner "Nama Pemilik"
```

Nama site per tenant dan nama group per site unik; email admin unik di seluruh instalasi.
Duplikat ditolak dengan pesan `already exists`, tidak ditimpa.

## Setelah bootstrap

1. Aktifkan lisensi: `cendoryx-admin license issue … -tenant <uuid>` lalu `activate`.
2. Masuk dashboard sebagai admin tadi, buka policy group itu dan terbitkan versi pertamanya.
3. Terbitkan token enrollment untuk group itu (menu Enrollment). QR-nya membawa
   `CENDORYX_AGENT_PUBLIC_URL` dan `CENDORYX_AGENT_SPKI_PINS`. Bila
   `CENDORYX_AGENT_APK_URL` dan `CENDORYX_AGENT_APK_SIGNATURE_CHECKSUM` diisi, QR juga
   membawa lokasi unduhan APK, sehingga perangkat yang baru di-reset pabrik bisa
   diprovisikan dari QR saja.

## Memensiunkan dan mendaftarkan ulang perangkat

`DELETE /v1/devices/{id}` (tombol "Pensiunkan perangkat" di detail perangkat; owner/admin)
mencabut kredensial perangkat, membebaskan seat lisensinya, menutup shift yang terbuka,
membatalkan perintah yang masih antre, dan menyelesaikan alert-nya. Baris perangkat dan
riwayatnya tetap ada (migrasi 0038). Handset-nya sendiri tidak disentuh.

Perangkat yang sudah dipensiunkan boleh enroll lagi dengan token baru dari **site yang
sama**: baris yang sama diaktifkan kembali dan pindah ke group token itu. Token dari site
lain ditolak, karena riwayat custody terikat pada site. Perangkat yang belum dipensiunkan
tetap tidak bisa diambil alih oleh token lain.

## Yang sengaja tidak ada

- Endpoint HTTP untuk membuat partner/tenant: permukaan tulis publik untuk bootstrap adalah
  backdoor (doktrin yang sama dengan ADR 0023). Dashboard Partner (multi-tenant) menunggu
  autentikasi partner (Fase 6).
- Self-service signup: butuh Central + billing (rencana T11/T-C4).
