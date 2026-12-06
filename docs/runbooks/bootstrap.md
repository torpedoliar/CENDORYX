# Runbook: Bootstrap & Pemulihan CLI (`cendoryx-admin`)

> **Instalasi produksi (installer native):** Pada instalasi native Linux/Windows yang memakai `CENDORYX_DATA_DIR`, bootstrap pertama (organisasi, lokasi pertama, grup pertama, admin owner pertama, dan alamat jaringan) dilakukan melalui **wizard setup pertama di browser** menggunakan kode satu kali dari `setup-code.txt` (lihat [`../quick-start-id.md`](../quick-start-id.md)).
> Setelah setup selesai, **lokasi (site), grup perangkat, dan undangan admin tambahan kini dikelola langsung dari UI** di halaman **Organisasi** (`#/organization`) dan **Grup** (`#/groups`).
>
> CLI `cendoryx-admin` di bawah ini **hanya dipakai untuk bootstrap awal** pada lingkungan tanpa wizard setup (mis. penyiapan multi-tenant/partner atau lab Docker Compose) **atau untuk pemulihan offline** (ADR 0023).

## Prasyarat CLI

- `CENDORYX_DATABASE_URL` menunjuk ke peran database yang boleh menulis `partner`/`tenant`/`admin_user`
  (`cendoryx_migrator` di development atau superuser `postgres` lokal pada instalasi native).
- Kapan pun, `cendoryx-admin license …` dapat dipakai untuk menerbitkan atau mengaktifkan lisensi (ADR 0050).

## Bootstrap Partner & Tenant (bila tidak memakai wizard setup)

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

## Site, group, dan admin pertama (via UI atau fallback CLI)

Di dashboard yang sudah aktif, buat site dan grup baru langsung lewat:
- **Organisasi** (`#/organization`): tambah/ubah lokasi (beserta zona waktu IANA dan geofence), tambah/ubah grup, serta undang administrator baru.
- **Grup** (`#/groups`): kelola grup perangkat dan mode kerja (`dedicated`, `shared_login`, `shared_anonymous`).

Gunakan perintah CLI di bawah **hanya** untuk bootstrap awal sebelum ada admin yang bisa masuk dashboard (atau saat otomasi lab). Semua langkah di bawah ter-audit di trail tenant (`site.create`, `group.create`, `admin.create`, aktor `cli:os:<user>`):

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

## Perintah Pemulihan Offline (`cendoryx-admin`)

Untuk situasi darurat saat admin terkunci atau kehilangan akses 2FA/backup:

```bash
cendoryx-admin list
cendoryx-admin unlock <email>
CENDORYX_ADMIN_PASSWORD='...' cendoryx-admin set-password <email>
cendoryx-admin reset-totp <email>
cendoryx-admin enable-2fa <email>
cendoryx-admin disable-2fa <email>
read -r -s -p "Backup passphrase: " CENDORYX_BACKUP_PASSPHRASE && echo
export CENDORYX_BACKUP_PASSPHRASE
cendoryx-admin decrypt-bootstrap <in.enc> <out.conf>
unset CENDORYX_BACKUP_PASSPHRASE
```

## Setelah bootstrap

1. Aktifkan lisensi di UI **Pengaturan → Lisensi** (`#/settings`) atau via CLI `cendoryx-admin license issue …` lalu `activate`.
2. Masuk dashboard sebagai admin, buka **Kebijakan** (`#/policies`) untuk grup tersebut dan terbitkan versi pertamanya.
3. Lengkapi **Pengaturan → Pengaturan instalasi → Jaringan & APK Agent** (`#/settings`), lalu buka **Pendaftaran** (`#/enrollment`) untuk menerbitkan QR Code (Android), mengunduh skrip ADB USB, atau menerbitkan token pendaftaran **Windows** (tab Windows).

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

- Endpoint HTTP untuk membuat partner/tenant baru: permukaan tulis publik untuk bootstrap
  adalah backdoor (doktrin yang sama dengan ADR 0023). Halaman baca daftar tenant bagi
  partner sudah tersedia secara mandiri di rute `#/partner` (`web/src/pages/partner/PartnerPage.tsx`,
  tersembunyi dari sidebar melalui `INTERNAL_KEYS` dan memakai access key di memori).
- Self-service signup: butuh Central + billing (rencana T11/T-C4).
