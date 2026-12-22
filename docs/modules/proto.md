# Modul: proto

## Fungsi
Model kontrak rujukan Protobuf v1 (`buf`). Saat ini **bukan** wire format produksi — server dan kedua agent memakai JSON tulisan tangan (`README.md`, `PRODUCT.md`).

## File inti
- `proto/buf.yaml` — konfigurasi Buf `v2` (`lint: STANDARD`, `breaking: FILE`).
- `proto/cendoryx/agent/v1/agent.proto` — definisi kontrak agent.
- `proto/cendoryx/v1/common.proto`, `enrollment.proto`, `inventory.proto`, `operations.proto`, `policy.proto`, `releases.proto` — definisi domain MDM.

## Relasi
- **Memanggil:** tidak ada (skema statis).
- **Dipanggil oleh:** hanya dicek oleh job CI `proto`; belum ada codegen Go/TS/Kotlin yang di-wire ke `server/`, `web/`, atau `agent-android/`.
- **Kontrak bersama:** rujukan penamaan domain terhadap protokol JSON `docs/protocol/agent-v1.md` dan REST JSON di `server/internal/httpapi/`.

## Perintah tes
Sesuai `.github/workflows/ci.yml` (Buf v1.75.0):
- `cd proto && buf lint && buf build`
- Cek breaking (pada PR terhadap `main`): `cd proto && buf breaking --against "../.git#ref=origin/main,subdir=proto"`

## Jebakan terbukti dari kode
- Jangan berasumsi perubahan di `.proto` otomatis mengubah API server atau klien: wire aktual adalah JSON manual (`server/internal/httpapi/`, `web/src/lib/api.ts`, `agent-android/app/src/main/java/id/cendoryx/agent/core/AgentWire.kt`).
- `docs/architecture.md` masih menyebut codegen Connect-RPC/Protobuf — tidak berlaku untuk codebase saat ini.
