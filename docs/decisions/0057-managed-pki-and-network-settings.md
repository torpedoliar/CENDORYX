# ADR 0057: PKI terkelola dan pengaturan jaringan dari dashboard
**Status:** Diterima (2026-11-22). Bagian dari [rencana pilot](../plans/2026-11-pilot-plan.md) Task 3.

## Konteks
Sampai sekarang server agent butuh file sertifikat dari operator (`CENDORYX_TLS_CERT`,
`CENDORYX_DEVICE_CA_*`) dan pin SPKI yang dihitung manual (`CENDORYX_AGENT_SPKI_PINS`).
Rencana pilot mewajibkan semua pengaturan lewat UI. Perangkat menjangkau server lewat
Stream Proxy (TCP) Zoraxy atau NPM, jadi TLS tetap diakhiri di proses Cendoryx (ADR 0032 §4)
dan semua perangkat terlihat dari satu alamat, yaitu alamat proxy.

## Keputusan
1. **PKI terkelola.** Bila `CENDORYX_DATA_DIR` diset dan tidak ada file sertifikat, server
   membuat dua CA EC P-256 (masa berlaku 20 tahun) di `<data dir>/pki/` saat start pertama:
   Agent Server CA dan Device Issuing CA. Kunci privatnya disegel dengan master key
   (secretbox, label `pki/<nama>`). Bila kunci tidak bisa dibuka dengan master key, atau bila
   hanya salah satu dari sertifikat dan kunci yang ada, server menolak start. Server tidak
   pernah membuat CA baru di atas CA lama, karena itu akan memutus semua perangkat.
   File dev (`CENDORYX_TLS_CERT` dan seterusnya) tetap didukung. Bila file itu diset, mode
   file yang dipakai.
2. **Leaf di memori.** Listener agent memakai `tls.Config.GetCertificate`. Leaf berlaku
   90 hari dan diperbarui otomatis bila sisa masa berlakunya kurang dari 30 hari. Leaf
   diterbitkan ulang begitu nama host di pengaturan berubah, tanpa restart. Nama `localhost`,
   `127.0.0.1` dan `::1` selalu ikut, untuk proxy lokal, `adb reverse` dan health probe.
3. **Pin = SPKI Agent Server CA.** Token dan QR membawa pin CA, bukan pin leaf, sehingga pin
   tetap sah selama CA hidup.
4. **Pengaturan jaringan** (`instance_settings`, tab Jaringan): URL dashboard publik dan
   internal (URL https membuat cookie sesi selalu Secure), alamat perangkat `host[:port]`
   (default port 8443) untuk token baru, nama tambahan di leaf, dan daftar IP/CIDR proxy
   tepercaya. Bila daftar proxy diisi, `X-Forwarded-For` dibaca dari kanan dan entri yang
   juga proxy tepercaya dilewati. Klien yang bukan proxy tepercaya adalah kliennya sendiri,
   apa pun header yang dikirim. Jumlah hop (`CENDORYX_TRUST_PROXY`) jadi cadangan bila daftar
   kosong.
5. **Batas enrollment per token dan global, bukan per alamat.** Default 300 per token per
   menit dan 1200 per menit untuk seluruh server, keduanya bisa diubah di dashboard. Partner
   API tetap dibatasi per alamat dengan limiter sendiri.
6. **mTLS wajib secara default** dalam mode terkelola (`CENDORYX_AGENT_REQUIRE_MTLS=0` hanya
   untuk lab), karena Device Issuing CA selalu ada.

## Konsekuensi
- Data dir dan master key harus ikut backup (Task 9). Tanpa keduanya, perangkat tidak bisa
  memverifikasi server baru.
- Rotasi CA belum ada. Dengan masa berlaku 20 tahun, rotasi menjadi pekerjaan terpisah bila
  diperlukan (agent sudah menerima hingga 3 pin).
- Compose Docker opsional masih memakai mode file sampai Task 7 menyatukan deployment.

## Ditolak
- Menyimpan kunci CA di database: data dir sudah ikut backup, dan memisahkan kunci dari DB
  membatasi akibat bila dump DB bocor.
- Leaf dari ACME/Let's Encrypt untuk jalur agent: agent mem-pin CA sendiri, dan jalur agent
  tidak selalu punya DNS publik.
