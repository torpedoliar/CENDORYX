# Modul: server-agent-security

## Fungsi
Menangani siklus hidup dan keamanan perangkat di sisi server: Managed PKI & penerbitan sertifikat klien mTLS, verifikasi Android key attestation & status revokasi, penyimpanan APK provisioning dan metadata katalog APK, validasi rule kebijakan/kiosk/web filter, validasi kontrak managed configuration (OEMConfig), serta relay WebSocket untuk remote view/control.

## File inti
- `server/internal/pki/` (`issuer.go`, `managed.go`) — CA terkelola (terenkripsi di `data_dir` via `secretbox`) dan penandatangan CSR sertifikat klien mTLS.
- `server/internal/attestation/` (`attestation.go`, `revocation.go`, `statuscache.go`) — verifikasi rantai attestation Android dan cache daftar status revokasi Google.
- `server/internal/agentapk/agentapk.go` — penyimpanan APK provisioning agen (`GET /agent/cendoryx-agent.apk`).
- `server/internal/apkinfo/apkinfo.go` — ekstraksi metadata APK untuk katalog aplikasi.
- `server/internal/policyrules/policyrules.go` — validasi JSON rule kebijakan (password, camera, install, web filter, location, kiosk, protected packages).
- `server/internal/managedconfig/` (`schema.go`, `rule.go`) — validasi kontrak wire konfigurasi terkelola Android (OEMConfig).
- `server/internal/remote/` (`frame.go`, `hub.go`, `ws.go`) — framing biner + validasi input, relay hub in-memory, upgrade WebSocket manual tanpa library eksternal.
- `server/internal/httpapi/` (`agent_enroll.go`, `agent_credentials.go`, `agent_loop.go`, `agent_policy.go`, `agent_signal.go`, `agent_inventory.go`, `agent_apk.go`, `enrollment.go`, `enrollment_config.go`, `enrollment_script.go`, `refusal_queue.go`, `certificates.go`, `policy.go`, `kiosk_profiles.go`, `managedconfig.go`, `apps.go`, `files.go`, `commands.go`, `remote.go`).

## Relasi
- **Memanggil:** `server/internal/store`, `server/internal/secretbox`, `server/internal/auth`, `server/internal/ratelimit`.
- **Dipanggil oleh:** `server/cmd/cendoryx` (wiring `Options`), `agent-android/` dan `agent-windows/`.
- **Kontrak bersama:** (rujukan protokol: `docs/protocol/agent-v1.md`; route di `server/internal/httpapi/routes.go`)
  - Enrollment: `POST /v1/agent/enroll/begin` (nonce attestation), `POST /v1/agent/enroll` (token sekali pakai + CSR).
  - Renewal: `POST /v1/agent/credentials/renew/begin`, `POST /v1/agent/credentials/renew`.
  - Loop agen: `POST /v1/agent/heartbeat`, `GET /v1/agent/commands`, `POST /v1/agent/commands/{id}/ack`, `POST /v1/agent/signal` (long-poll doorbell), `POST /v1/agent/events`, `POST /v1/agent/inventory`, `GET /v1/agent/apps/{id}/apk`.
  - Remote view/control: `POST /v1/devices/{id}/remote-sessions`, `POST .../stop`, `GET .../ws` (viewer admin), `GET /v1/agent/remote-sessions/{sid}/ws` (device).
  - APK provisioning publik di port agen: `/agent/cendoryx-agent.apk`.

## Perintah tes
- `cd server && go vet ./internal/pki ./internal/attestation ./internal/agentapk ./internal/apkinfo ./internal/policyrules ./internal/managedconfig ./internal/remote`
- `cd server && go test ./internal/pki ./internal/attestation ./internal/agentapk ./internal/apkinfo ./internal/policyrules ./internal/managedconfig ./internal/remote -count=1`
- Smoke load 200 agen: `cd server && bash dev/loadagent-smoke.sh`

## Jebakan terbukti dari kode
- Pembatasan rate enrollment memakai hash token (`EnrollLimiter`) dan batas global (`EnrollCeiling`), **bukan** IP klien, karena satu site/NAT dan proxy tampak dari satu alamat (`server/internal/httpapi/handler.go:92-96`).
- Verifikasi mTLS di `tls.Config` memakai `tls.VerifyClientCertIfGiven`, tetapi identitas request tetap dicek lewat fingerprint di DB (`server/cmd/cendoryx/main.go:653-664`).
- `checkAttestationStatus` dalam mode `warn` (default bila bukan `enforce`) hanya mencatat log agar daftar status basi tidak mengunci enrollment seluruh armada (`handler.go:231-251`).
- `remote/` sudah terimplementasi sebagai WebSocket relay (`server/internal/remote/ws.go`, `migrations/0051_remote_view.sql`) — catatan di `PRODUCT.md` ("Remote view and OEMConfig are not done") sudah tertinggal sebagian.
- `GET /v1/agent/policy` tanpa versi terbit menjawab `rules:{}` berversi `store.NoPolicyVersion` (ADR 0067), dan itu **mencabut semua pembatasan** di HP. Hanya `ErrNoPublishedPolicy` yang boleh menuju ke sana; grup tidak sah/tak terlihat harus jadi error (500).
- HP yang sedang dilepas (ADR 0067) tetap lolos autentikasi. `requireDevice` menolaknya (409) secara bawaan; hanya rute yang sengaja memakai `requireDeviceOrReleasing` yang boleh, jadi **jangan** pakai itu untuk endpoint baru yang memberi data.
- Saat shutdown, `Signals.Close()` dan `RemoteHub.Close()` wajib dipanggil sebelum `srv.Shutdown()` agar long-poll (hingga 270 dtk) tidak memblokir shutdown (`cmd/cendoryx/main.go:704-712`).
- Jendela online satu untuk semua platform: `store.onlineWindow` (20 menit, `store/online_window.go`); jangan buat salinan kedua.
- Broadcast USB hanya berarti agen menyimpan konfigurasi; bukti terdaftar hanya dari `POST /v1/agent/enroll/result` (`store/enroll_result.go`). Jangan menulis SUKSES dari jawaban HP saja, dan jangan menambah isi jawaban itu melebihi kategori penolakan.
- Ack `succeeded` pada `wipe` bukan bukti data terhapus; kontak sesudahnya menggagalkan wipe (`store/wipe_failed.go`).
