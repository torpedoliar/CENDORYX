# Modul: agent-windows

## Fungsi
Agent Windows berbasis Go (`cendoryx-agent-windows.exe` + installer WiX MSI). Berjalan sebagai Windows Service untuk enrollment mTLS dengan SPKI pinning, perpanjangan sertifikat, heartbeat, serta eksekusi perintah dasar (pesan layar, lock, reboot). Belum memiliki AppLocker, DNS filter, kontrol USB, atau distribusi software (`PRODUCT.md`).

## File inti
- `agent-windows/go.mod` — module `github.com/cendoryx/cendoryx/agent-windows`, Go 1.26.0, hanya satu dependensi (`golang.org/x/sys v0.49.0`).
- `agent-windows/main.go` — entrypoint subcommand `enroll`, `run`, `install`, `uninstall`, `version` serta `runLoop()`.
- `agent-windows/agent.go` — `enroll()`, `authHeader()`, `renew()`, `onePass()`, `execute()`.
- `agent-windows/transport.go` — transport HTTPS dengan verifikasi SPKI pin & sertifikat klien mTLS (detail fungsi internal belum dipastikan baris per baris).
- `agent-windows/state.go` — penyimpanan state enrollment lokal (lokasi & format enkripsi Windows DPAPI belum dipastikan dari pembacaan).
- `agent-windows/platform_windows.go`, `agent-windows/platform_other.go` — abstraksi OS (`ShowMessage`, `Lock`, `Reboot`, `OSVersion`, `SystemDriveFreeBytes`).
- `agent-windows/installer/agent.wxs`, `agent-windows/installer/README.md` — definisi paket WiX MSI.
- `agent-windows/main_test.go`, `agent-windows/e2e_test.go`, `agent-windows/testhooks_windows_test.go` — unit & E2E test dengan `fakePlatform`.

## Relasi
- **Memanggil:** endpoint `/v1/agent/enroll`, `/v1/agent/credentials/renew*`, `/v1/agent/heartbeat`, `/v1/agent/commands`, `/v1/agent/commands/{id}/ack` di `server/` (detail exact renewal/signal Windows selain `renew()` belum dipastikan).
- **Dipanggil oleh:** Windows Service Control Manager (SCM) atau CLI operator (`enroll`, `install`, `uninstall`).
- **Kontrak bersama:** JSON API & mTLS/SPKI pin yang sama dengan `server/internal/httpapi/agent_*.go`.

## Perintah tes
Sesuai `.github/workflows/ci.yml` (berjalan di `windows-latest`):
- `cd agent-windows && gofmt -l .`
- `cd agent-windows && go vet ./... && GOOS=linux go vet ./...`
- `cd agent-windows && go test ./... -count=1`

## Jebakan terbukti dari kode
- Suite test memakai `fakePlatform` sehingga tidak pernah mengunci layar, menampilkan dialog, atau me-reboot mesin runner (`.github/workflows/ci.yml:150`).
- Cross-compile vet (`GOOS=linux go vet ./...`) wajib tetap hijau untuk menjaga pemisahan `platform_windows.go` vs `platform_other.go`.
- `PRODUCT.md:31` mencatat binary dan MSI masih unsigned.
