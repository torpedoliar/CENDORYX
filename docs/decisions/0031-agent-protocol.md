# ADR 0031: Protokol agent ↔ server — HTTPS + mTLS sebagai jalur data, "doorbell" sebagai jalur dorong

**Status:** Diusulkan (2026-11-02), aliran F. Menggantikan **sebagian** ADR 0004: ADR 0004 tetap berlaku untuk NATS sebagai opsi bus internal dan jalur dorong tahap berikutnya, tetapi **bukan** transport wajib agent pada MVP. ADR 0004 tidak diubah (aturan ADR README).

Dokumen terkait: [ADR 0032 identitas perangkat](0032-device-identity.md) · [Spesifikasi pesan agent v1](../protocol/agent-v1.md) · [proto/cendoryx/agent/v1](../../proto/cendoryx/agent/v1).

## Konteks

- Target: Android 8+ (minSdk 26, ADR 0006) corporate-owned Zebra/Honeywell sebagai Device Owner, banyak perangkat **shared/shift** (ADR 0009). ±1.000 perangkat per tenant; on-prem dan Cloud Indonesia (ADR 0010).
- Jaringan pabrik: Wi-Fi industri di belakang NAT, sering hanya port **443** keluar yang dibuka, kadang lewat **proxy HTTP** atau firewall dengan **SSL/TLS inspection**. Koneksi putus-sambung (titik buta Wi-Fi di gudang, perangkat di laci charger).
- On-prem tertutup sering **tanpa Google Play Services** atau Google diblokir → FCM tidak bisa diandalkan sebagai satu-satunya jalur.
- Backend: Go single binary + Connect-RPC (ADR 0002), kontrak Protobuf/Buf (ADR 0003), PostgreSQL RLS (ADR 0005/0017).
- Roadmap menyebut "MQTT via NATS" (ADR 0004). Pemilik meminta "best practice".

### Pola industri (prior art)
MDM besar memisahkan **pemberitahuan** dari **data**:
- Apple MDM: server mengirim push APNs berisi *tanpa data*; perangkat lalu **check-in ke server via HTTPS** untuk mengambil perintah ([Apple Device Management](https://developer.apple.com/documentation/devicemanagement)).
- Android Enterprise / Intune / Workspace ONE: FCM sebagai *wake-up*, data diambil lewat HTTPS; ada sinkron berkala sebagai jaring pengaman.
- Inti polanya: **push hanyalah bel pintu (doorbell)** — tidak membawa otoritas, boleh hilang/duplikat; kebenaran selalu diambil lewat kanal request/response yang terautentikasi.

## Kriteria & perbandingan

Skala: ++ sangat baik · + baik · 0 netral · − buruk · −− sangat buruk.

| Kriteria | (a) MQTT 3.1.1/5 via NATS MQTT | (b) gRPC bidi streaming HTTP/2 | (c) HTTPS long-poll + FCM wake-up | (d) WebSocket |
|---|---|---|---|---|
| **Baterai** | + ping 2 byte; biaya nyata = jumlah *wake-up radio*, sama seperti opsi lain pada interval keepalive yang sama | + mirip (HTTP/2 PING), tetapi stack gRPC lebih berat di Android | + tanpa FCM: satu request kecil per periode *hold*; dengan FCM: perangkat GMS bisa tidur lebih dalam (FCM high-priority bisa membangunkan dari Doze) | + mirip (a) |
| **NAT/proxy pabrik** | − port 8883 sering diblokir; MQTT-over-WebSocket di 443 membantu tetapi butuh dukungan & uji di gateway; TLS inspection memutus mTLS | − HTTP/2 end-to-end dan stream panjang sering diputus/di-*downgrade* proxy; bidi butuh HTTP/2 penuh | **++** HTTPS biasa di 443, lolos proxy CONNECT; request pendek-pendek tahan putus | + 443 + Upgrade; sebagian proxy lama/inspeksi menolak Upgrade |
| **On-prem tanpa Google** | ++ tidak butuh Google | ++ | + jalur long-poll tetap jalan; FCM hanya bonus bila ada | ++ |
| **Kecocokan server Go** | + nats-server ditulis Go dan **bisa di-embed**; tetapi otorisasi per-device butuh *auth callout*/pemetaan sertifikat dan sinkron ke model tenant | + grpc-go matang, tapi ADR 0002 memilih Connect; bidi tidak jalan lewat HTTP/1.1 | **++** net/http + Connect unary apa adanya; RLS/tenant-dari-sesi pola yang sudah ada | + library WS tersedia, tetapi framing, ack, retry harus dibuat sendiri |
| **Beban operasional** | − komponen/konfigurasi tambahan (JetStream wajib untuk MQTT di NATS), monitoring sesi, ACL topik | 0 satu proses, tapi LB harus paham HTTP/2 + stream panjang | **++** tidak ada komponen baru; LB/proxy biasa | 0 satu proses, LB perlu dukungan WS + timeout panjang |
| **Antrean offline** | + sesi persisten QoS 1 menahan pesan; **tetapi** antrean di broker terpisah dari kebenaran di PostgreSQL → dua sumber kebenaran | − harus dibuat sendiri | + antrean = tabel `command` di PostgreSQL (sudah ada, idempotency key) | − harus dibuat sendiri |
| **Skala 1k/tenant** | ++ dirancang untuk ini | + 1k stream per replika mudah | + 1k long-poll = 1k goroutine menunggu; ±4–15 request/jam/perangkat ⇒ 1–4 req/detik per tenant | + |
| **Latensi perintah** | ++ detik | ++ detik | + detik bila long-poll aktif; menit bila perangkat Doze/offline (sama untuk semua opsi tanpa FCM) | ++ detik |
| **Codegen Kotlin/Go dari proto (ADR 0003)** | 0 payload bisa proto, tapi topik/QoS di luar kontrak | ++ | ++ (Connect + [connect-kotlin](https://github.com/connectrpc/connect-kotlin)) | 0 |

Catatan jujur per opsi:
- **(a) MQTT via NATS.** NATS mendukung **MQTT 3.1.1, bukan MQTT 5** ([NATS MQTT](https://docs.nats.io/running-a-nats-service/configuration/mqtt)); fitur MQTT 5 (reason code, expiry pesan, user properties) tidak tersedia. MQTT di NATS mewajibkan JetStream. Dukungan QoS 2 dan MQTT-over-WebSocket harus **diverifikasi pada versi nats-server yang dipakai** — tidak diasumsikan di sini. Otorisasi 1.000+ identitas per tenant secara dinamis memerlukan [auth callout](https://docs.nats.io/running-a-nats-service/configuration/securing_nats/auth_callout). Kekuatannya nyata (latensi, presence, fan-out) tetapi baru terasa setelah protokol data stabil.
- **(b) gRPC bidi.** Elegan di jaringan data center, rapuh di jaringan pabrik: stream panjang diputus *idle timeout* NAT/LB, proxy inspeksi sering hanya HTTP/1.1. Butuh keepalive agresif ([gRPC keepalive](https://grpc.io/docs/guides/keepalive/)), dan retry/resume tetap harus dirancang. Tidak menyelesaikan masalah Doze.
- **(c) Long-poll + FCM.** Paling "membosankan" dan paling tahan banting ([RFC 6202](https://www.rfc-editor.org/rfc/rfc6202) membahas batasnya: overhead header, timeout perantara). FCM **opsional**: high-priority message bisa membangunkan dari Doze ([FCM priority](https://firebase.google.com/docs/cloud-messaging/android/message-priority)), tetapi tidak tersedia tanpa GMS dan bergantung internet ke Google.
- **(d) WebSocket.** Lolos 443, tetapi kita akan membangun ulang separuh MQTT (ack, sesi, retry) dan tetap butuh mekanisme keepalive ([RFC 6455](https://www.rfc-editor.org/rfc/rfc6455)).

**Tentang baterai (yang sering disalahpahami).** Energi koneksi persisten didominasi **berapa kali radio dibangunkan**, bukan ukuran byte keepalive. MQTT PINGREQ 2 byte vs request HTTP ±300–500 byte pada interval yang sama hampir setara di Wi-Fi. Yang membedakan: (1) interval keepalive — dibatasi *NAT idle timeout* jaringan pelanggan; (2) **Doze** — saat layar mati, diam, tidak dicas, Android menangguhkan akses jaringan aplikasi di luar allowlist ([Doze & App Standby](https://developer.android.com/training/monitoring-device-state/doze-standby)). **Tidak ada opsi (a)/(b)/(c-tanpa-FCM)/(d) yang bisa membangunkan perangkat dari Doze**; hanya FCM high-priority. Perangkat shift umumnya aktif dipakai atau di charger (Doze tidak aktif saat dicas), sehingga ini dapat diterima.

## Keputusan

### 1. Arsitektur dua jalur
1. **Jalur data (otoritatif): Connect-RPC unary di atas HTTPS, Protobuf biner, mTLS, port 443.** Semua perubahan state — enrollment, heartbeat, ambil perintah, laporan hasil, ambil policy, unggah event, perpanjang sertifikat — lewat RPC unary yang idempoten (lihat [agent-v1](../protocol/agent-v1.md)). Kontrak: `proto/cendoryx/agent/v1`. Connect bekerja di HTTP/1.1 dan HTTP/2 ([Connect protocol](https://connectrpc.com/docs/protocol/)), cocok dengan ADR 0002.
2. **Jalur dorong (doorbell): tidak otoritatif.** Hanya memberi tahu "ada sesuatu, silakan sinkron". Boleh hilang, terlambat, atau duplikat tanpa merusak kebenaran. Setiap balasan doorbell ditindaklanjuti agent dengan RPC jalur data.
3. **Sinkron berkala sebagai jaring pengaman**: heartbeat tiap 15 menit (dapat diatur policy) via WorkManager/alarm, sehingga perangkat yang kehilangan doorbell tetap konvergen.

### 2. MVP (Gelombang 2–3)
- **Doorbell = HTTPS long-poll** `AgentService.WaitForSignal` ke host agent yang sama. Server menahan request hingga ada sinyal atau batas *hold* tercapai.
- **Hold adaptif**: mulai 60 s; tiap long-poll yang selesai normal menaikkan hold +30 s hingga maks **270 s**; bila koneksi putus sebelum hold selesai, turunkan ke nilai terakhir yang berhasil dan kunci selama 6 jam (teknik "adaptive keepalive"). 270 s dipilih di bawah idle timeout umum perantara (mis. AWS NLB 350 s), jauh di bawah rekomendasi [RFC 5382](https://www.rfc-editor.org/rfc/rfc5382) (≥ 2 jam 4 menit) yang dalam praktik sering tidak dipatuhi.
- **Tidak ada kehilangan sinyal**: request membawa `cursor` (versi state perangkat terakhir yang dilihat). Server membandingkan dengan state saat ini (urutan perintah tertinggi, versi policy diinginkan) dan langsung menjawab bila berbeda, sebelum mulai menunggu.
- **Fan-out antar replika**: PostgreSQL `LISTEN/NOTIFY` (kanal `agent_signal`, payload id tenant+device+alasan). Tidak ada komponen baru; satu replika on-prem tidak butuh apa pun. Notifikasi yang hilang tertutup oleh cursor + hold timeout.
- **Agent Android**: koneksi panjang hanya hidup di **foreground service** (batas eksekusi latar Android 8: [background limits](https://developer.android.com/about/versions/oreo/background)). Android 14+ wajib tipe FGS; pakai `specialUse` dengan alasan tertulis karena `dataSync` dibatasi waktu mulai Android 15 ([FGS types](https://developer.android.com/develop/background-work/services/fg-service-types)). Device Owner termasuk pengecualian pembatasan start FGS dari latar ([pengecualian](https://developer.android.com/develop/background-work/services/fgs/restrictions-bg-start)). Agent meminta pengecualian optimasi baterai; **perilaku nyata pada Zebra/Honeywell (termasuk power manager vendor) wajib diuji di perangkat fisik** (open-questions A5).
- **FCM**: tidak di MVP.

### 3. Tahap berikutnya (setelah pilot, berbasis pemicu terukur)
- **MQTT 3.1.1 via NATS yang di-embed di binary Go** (sesuai ADR 0002 single binary dan ADR 0004) sebagai **transport doorbell alternatif**, bukan pengganti jalur data. Topik per perangkat `cdx/t/{tenant}/d/{device}/signal`, QoS 1, payload = pesan `Signal` yang sama. Autentikasi memakai sertifikat klien yang sama (ADR 0032) + auth callout yang hanya mengizinkan subscribe ke topik perangkat itu sendiri. Port: 443 via MQTT-over-WebSocket bila terbukti didukung, 8883 bila jaringan pelanggan mengizinkan.
- **Pemicu pindah**: (i) latensi perintah p95 > 60 s pada pilot karena long-poll sering putus di jaringan pelanggan; (ii) > ±20.000 perangkat terhubung per replika; (iii) kebutuhan presence real-time detik-an (mis. remote view Fase 4).
- **FCM opsional (Cloud, perangkat ber-GMS)** sebagai doorbell ketiga untuk membangunkan dari Doze. Payload FCM **tidak** berisi data perintah — hanya "sinkron sekarang". Dimatikan default di on-prem.
- Agent memilih doorbell lewat `capabilities`; server mengiklankan transport yang tersedia di `HeartbeatResponse`. Jalur data tidak berubah, sehingga perpindahan tidak memecah kontrak.

### 4. Host & TLS
- Host terpisah untuk agent, mis. `agent.<domain>`, listener terpisah dari dashboard (cookie admin dan mTLS perangkat tidak bercampur). TLS ≥ 1.2 (Android 8 tidak punya TLS 1.3 bawaan; tersedia mulai Android 10), hanya ECDHE + AEAD.
- mTLS **diterminasi di proses Go** (LB mode TCP passthrough). Meneruskan sertifikat klien lewat header dari LB tidak diizinkan kecuali LB berada di batas kepercayaan yang sama dan header dibersihkan — default: passthrough.
- Detail identitas, pinning, dan rotasi: ADR 0032.

### 5. Persyaratan jaringan pelanggan (masuk dokumen instalasi)
- Izinkan keluar TCP 443 ke host agent; **kecualikan host agent dari SSL/TLS inspection** — inspeksi memutus mTLS dan pinning (praktik yang sama dengan daftar pengecualian Apple/Intune).
- Proxy eksplisit: agent menghormati proxy global/PAC yang disetel Device Owner (`DevicePolicyManager.setRecommendedGlobalProxy`) bila policy memintanya.

## Konsekuensi

**Positif**
- Tidak ada komponen baru untuk MVP; on-prem tetap satu binary + PostgreSQL.
- Satu sumber kebenaran: perintah, policy, event semua di PostgreSQL ber-RLS dengan tenant dari sertifikat (ADR 0032).
- Bekerja di jaringan pabrik paling tertutup (hanya 443/proxy) dan tanpa Google.
- Seluruh kontrak tercakup Buf (lint + breaking), termasuk sinyal doorbell.

**Negatif / risiko**
- Latensi perintah ke perangkat yang Doze/offline = sampai perangkat bangun (menit–jam). Berlaku juga untuk MQTT; hanya FCM yang mengatasinya, dan hanya di Cloud ber-GMS.
- Long-poll memakai satu koneksi TCP per perangkat + satu request per hold; overhead header HTTP lebih besar dari MQTT (tidak signifikan untuk energi, lihat di atas).
- Proxy pelanggan yang memotong response panjang < 60 s akan memaksa hold pendek → lebih banyak request. Hold adaptif mengurangi, tidak menghilangkan.
- `LISTEN/NOTIFY` punya batas payload 8000 byte dan tidak tahan restart; karenanya hanya dipakai sebagai doorbell internal, bukan antrean.
- ADR 0004 tidak lagi menjadi jalur MVP; roadmap Fase 1 ("MQTT via NATS") perlu diperbarui oleh integrator.

## Yang belum diputuskan
- Ambang angka pasti pemicu MQTT (diukur saat pilot).
- Apakah FCM pernah diaktifkan di Cloud (butuh project Firebase per instance dan perubahan privasi).
- Perilaku power manager OEM Zebra/Honeywell terhadap FGS — butuh perangkat fisik.

## Sumber
- MQTT 3.1.1: https://docs.oasis-open.org/mqtt/mqtt/v3.1.1/os/mqtt-v3.1.1-os.html · MQTT 5: https://docs.oasis-open.org/mqtt/mqtt/v5.0/mqtt-v5.0.html
- NATS MQTT: https://docs.nats.io/running-a-nats-service/configuration/mqtt · auth callout: https://docs.nats.io/running-a-nats-service/configuration/securing_nats/auth_callout
- HTTP/2 RFC 9113: https://www.rfc-editor.org/rfc/rfc9113 · gRPC over HTTP/2: https://github.com/grpc/grpc/blob/master/doc/PROTOCOL-HTTP2.md
- Connect protocol: https://connectrpc.com/docs/protocol/
- Long polling RFC 6202: https://www.rfc-editor.org/rfc/rfc6202 · WebSocket RFC 6455: https://www.rfc-editor.org/rfc/rfc6455 · NAT TCP RFC 5382: https://www.rfc-editor.org/rfc/rfc5382
- Android Doze: https://developer.android.com/training/monitoring-device-state/doze-standby · background limits: https://developer.android.com/about/versions/oreo/background · FGS types: https://developer.android.com/develop/background-work/services/fg-service-types
- FCM priority: https://firebase.google.com/docs/cloud-messaging/android/message-priority
- Apple Device Management (pola doorbell): https://developer.apple.com/documentation/devicemanagement
