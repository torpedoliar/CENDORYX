# Cendoryx Fase 0 — kontrak Protobuf v1

Sumber kontrak: [proto/cendoryx/v1](../proto/cendoryx/v1). Modul Buf berada di [proto/buf.yaml](../proto/buf.yaml). Ini kontrak desain, **bukan implementasi server, autentikasi, atau otorisasi**. Tidak ada binding HTTP/JSON atau service agent yang didefinisikan.

## Lingkup

| Service | v1 |
|---|---|
| Tenant, Site, Group, Device | List dan detail; filter site/group opsional; mode perangkat `dedicated`/`shared_login`/`shared_anonymous`. Device memisahkan `connection_state` (terjangkau?) dari `compliance_state` + `attention_reasons` (boleh beroperasi sesuai kebijakan?). |
| Policy | Baca draft & versi terbit per Group, simpan draft dengan revision token, terbitkan versi berikutnya. Field pembatasan berbentuk `allowed`; minimum Android API dicatat per fitur. |
| EnrollmentToken | List/detail, buat dan cabut token yang tertuju ke satu Group; expiry/kuota opsional. Rahasia bearer hanya ditampilkan pada respons create. |
| Command | List/detail status queued, sent, acknowledged, succeeded, failed; tidak menyediakan dispatch. |
| Operator, Custody | List/detail operator, list catatan custody. Employee ID unik per Tenant bukan credential. Custody anonymous tidak mencantumkan operator. Implementasi HTTP live `GET /v1/custody/sessions` (shift session Shared–Login, kapabilitas `custody.read`) didokumentasikan di [server/README.md](../server/README.md). |
| ApkRelease | List/detail metadata rilis Pilot/Stabil, tanpa tautan publik atau upload/rollout. |
| Alert | List/detail/acknowledge; notifikasi dan deduplikasi di luar kontrak ini. |

ID adalah string opaque; waktu adalah `google.protobuf.Timestamp` (UTC instants, bukan jam lokal site). Permintaan list membawa `PageRequest(page_size, page_token)`; respons membawa `PageResponse.next_page_token`. Token halaman opaque; kosong berarti selesai. Server membatasi ukuran halaman dan mengikat token ke filter/scope; klien tidak boleh menafsirkan token. Filter opsional membedakan tidak dikirim dari nilai default.

Setiap operasi bertenant kecuali `ListTenants`/`GetTenant`. `tenant_id` adalah selector/scope saja, **bukan bukti akses**. Implementasi wajib memperoleh identitas dan hak akses dari mekanisme server terpisah, memeriksa keanggotaan dan scope setiap request termasuk ID terkait, membatasi lintas tenant, menangani input dan pagination, serta audit mutation. Kontrak ini tidak mengklaim admin role, login, 2FA, atau endpoint publik. Implementasi HTTP yang ada sekarang **memang** punya login password + TOTP, sesi cookie, RBAC, dan pembatasan login (ADR 0019, 0020) — semuanya di luar kontrak proto ini dan didokumentasikan di [server/README.md](../server/README.md).

**Kosakata mode perangkat`shared_anonymous`** adalah satu-satunya istilah kanonik (glosarium, SQL, dan proto). UI, data contoh, dan ekspor memakai nilai yang sama persis agar tidak ada pemetaan diam-diam.

`compliance_state` dan `attention_reasons` **dihitung server** dari telemetri + evaluasi policy; keduanya bukan kolom tersimpan dan tidak boleh ditulis klien. Skema Fase 0 sengaja belum menyimpannya sampai pipeline telemetri ada.

Draft policy tidak sama dengan versi terbit; `expected_revision` digunakan untuk menolak concurrent overwrite, dan publish menambah versi monotonik per Group. Detail validasi feature keys, paket, domain/kategori, maintenance window, serta perhitungan perangkat yang mengabaikan fitur Android belum dibakukan. Token QR provisioning Android, URL server/APK, dan kredensial Wi-Fi sengaja tidak dipublikasikan oleh list/detail; buat token mengembalikan bearer secret sekali, sehingga transport, penyimpanan dan logging harus menjaganya. Kuota, expiry, dan revoke mesti ditegakkan atomik saat enrollment; revoke tidak membatalkan perangkat terdaftar.

Rilis APK hanya mewakili metadata yang **telah diverifikasi backend**; upload harus memeriksa manifest, SHA-256, paket, versionCode, signing certificate sebelum publish. Unduhan memerlukan grant sementara yang scoped dan terautentikasi; tidak ada URL permanen dalam pesan. Pilot tidak otomatis rollout. Fase 0 tidak menentukan transfer biner, staged rollout, atau pembaruan agent.

Kontrak saat ini tanpa `buf.gen.yaml`: target Go/TypeScript/Kotlin dan plugin/versi/paket keluaran belum ditetapkan untuk workspace ini. Jalankan `buf lint` dari direktori `proto/` bila Buf tersedia. `buf breaking --against <baseline>` memerlukan baseline yang belum ada. Pada lingkungan penulisan ini, `buf` dan `protoc` tidak tersedia; validasi kompilasi/lint nyata belum dijalankan.
