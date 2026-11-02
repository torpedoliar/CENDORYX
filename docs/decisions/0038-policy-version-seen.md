# ADR 0038: Policy version seen oleh agent, bukan applied

**Status:** Diterima (2026-11-02). Menggantikan batasan implementasi policy di ADR 0035 §6 dan melengkapi ADR 0036. Menjelaskan kapan versi policy yang diterima perangkat boleh ditampilkan.

## Konteks
Endpoint `GET /v1/agent/policy` mengirim versi published dan `rules`. Tetapi bentuk `rules` backend saat ini JSON generik dan agent Android belum menerjemahkannya ke DevicePolicyManager/OEMConfig. Menyimpan versi sebagai `applied_policy_version` akan mengklaim penerapan yang belum terjadi.

## Keputusan
- Kolom heartbeat bernama **`policy_version_seen`**. Agent mengisi nilainya hanya setelah berhasil mengunduh dan menyimpan snapshot policy lokal dengan commit sinkron yang berhasil; kegagalan simpan menghentikan heartbeat pass.
- Agent belum melaporkan `applied_policy_version`; itu baru boleh diisi setelah tiap rule diterapkan (atau dinyatakan unsupported/failed) dan hasilnya tersimpan tahan-crash.
- Nilai di database adalah **klaim dari klien**, bukan bukti kriptografis. Dashboard harus melabelinya "versi diterima", bukan "versi diterapkan".
- Jika tidak ada policy (HTTP 204), agent mempertahankan versi terakhir yang diketahui; heartbeat tanpa field tidak menghapus nilai yang sudah ada.

## Konsekuensi
Dashboard bisa membedakan "belum menerima versi terbaru" dari "sudah menerima namun enforcement belum dibangun". Enforcement Device Owner, status per-rule, dan `applied_policy_version` menjadi pekerjaan terpisah sebelum mengklaim compliance.
