# ADR 0041: Skema rule policy dan enforcement perangkat — dari "seen" ke "applied"

**Status:** Diterima (2026-11-02). Melengkapi [ADR 0038](0038-policy-version-seen.md) (tetap berlaku untuk `policy_version_seen`) dan [ADR 0036](0036-agent-policy-and-expiry.md); tidak mengubah keduanya.

## Masalah

Agent sudah mengambil policy terbit dan menyimpan snapshot secara durable, lalu melaporkan `policy_version_seen` (ADR 0038). Tetapi rules tidak pernah diterapkan ke Device Owner, dan `applied_policy_version` kosong. Dashboard tidak bisa membedakan "perangkat menerima policy" dari "perangkat menegakkan policy", dan tidak ada tempat menampung rule yang gagal atau tidak didukung.

Menambah field `applied_policy_version` saja akan mengundang klaim palsu: angka itu hanya bermakna bila ada kontrak eksplisit tentang kapan ia boleh diisi, dan bila rule yang tidak bisa diterapkan dilaporkan jujur alih-alih diabaikan.

## Keputusan

### 1. Skema rule eksplisit — hanya rule yang benar-benar bisa diterapkan

Package `server/internal/policyrules` adalah satu sumber kebenaran bentuk rule. Empat rule didukung pada milestone ini, masing-masing dengan jalur Device Owner konkret:

| Rule | Bentuk | Penerapan Android |
|---|---|---|
| `kiosk` | `{"allowlist": ["com.example.app", ...]}` (≤50 paket, `[]` mengosongkan kiosk) | `DevicePolicyManager.setLockTaskPackages` |
| `camera` | `{"disabled": true}` | `setCameraDisabled` |
| `password` | `{"quality": "none\|something\|numeric\|alphabetic\|alphanumeric\|complex", "min_length": 1..64}` | `setPasswordQuality` + `setPasswordMinimumLength` |
| `install` | `{"unknown_sources_blocked": true}` | `addUserRestriction(DISALLOW_INSTALL_UNKNOWN_SOURCES)` |

Rule tanpa jalur penerapan konkret **tidak** masuk skema — dashboard tidak menawarkan tombol yang diam-diam tidak melakukan apa pun. Kategori lain (web filter, lokasi, pembaruan) menunggu mekanismenya sendiri.

Validasi berjalan di dua pintu: `PUT /v1/policies/{id}/draft` menolak rule unknown/malformed dengan `400` yang menyebut rule bermasalah, dan `POST .../publish` memvalidasi ulang draft di store (`PolicyRulesError` → `400`). Alasan gerbang kedua: versi terbit immutable (trigger 0007) dan agent menegakkan atas dasar itu, jadi draft yang ditulis sebelum skema ada tidak boleh menjadi versi.

### 2. Laporan enforcement — migrasi 0012

Tiga kolom baru pada `device` (semuanya laporan klien, diperbarui lewat heartbeat dengan grant kolom terbatas):

- `applied_policy_version` — versi yang seluruh rulenya mencapai keadaan terminal;
- `policy_apply_state` — `pending` (belum ada laporan), `applied` (semua rule benar-benar diterapkan), `partial` (ada rule `unsupported`/`failed`);
- `policy_apply_detail` — jsonb `{"rules":[{"rule","state","reason"}]}` yang **dibangun dan dibatasi server** dari laporan heartbeat, bukan JSON mentah agent.

Aturan pengisian (melengkapi ADR 0038, tidak mengubahnya):

1. `policy_version_seen` tetap berarti "versi baru diterima dan disimpan" — bukan bukti enforcement.
2. `applied_policy_version` hanya boleh dikirim agent setelah **setiap** rule versi itu berkeadaan terminal: `applied`, `unsupported`, atau `failed`. `partial` adalah apply selesai dengan kegagalan, bukan apply setengah jalan.
3. Heartbeat membawa `applied_policy_version`, `policy_apply_state`, dan `policy_rule_status` (≤32 entri, nama rule ≤64 karakter, reason dipangkas 200 karakter, state terbatas pada tiga nilai). Server menolak `400` di luar batas itu dan menyimpan detail sebagai JSON bentukan sendiri.

### 3. Enforcement di agent — idempoten, atomik per item, tahan crash

- `PolicyRules.parse` mengubah `rules` menjadi rencana penerapan; rule dengan payload salah atau nama tak dikenal menjadi `UnsupportedRule` dan dilaporkan `unsupported` — tidak pernah dieksekusi setengah jalan, tidak pernah crash.
- `AndroidPolicyApplier.applyAll` menerapkan setiap rule lewat DPM; kategori yang tidak ada di versi baru **direset ke default platform** sehingga policy yang lebih longgar bisa berlaku. Setiap panggilan idempoten: memakai ulang versi yang sama tidak mengubah keadaan.
- Hasil per rule disimpan tahan-crash (`savePolicyApply`, satu `commit()` sinkron) **sebelum** heartbeat boleh melaporkan apa pun. Kegagalan commit menghentikan pass dengan `RETRY_LATER` — server tidak pernah mendengar versi yang tidak tersimpan.
- Setelah commit, heartbeat yang sama membawa laporan versi itu; pass berikutnya tetap melaporkan hasil tersimpan walau fetch policy gagal (server memakai `COALESCE`, laporan lama tidak hilang).

### 4. Reboot tidak lagi berisiko berulang (agent-v1 §6)

Sebelum memanggil `DevicePolicyManager.reboot`, ledger ack (kini menyimpan `id → outcome`) mencatat `succeeded` dan dipersist. Bila proses mati sebelum ack terkirim, redelivery lease (ADR 0034) menemukan id itu di ledger dan **meng-ack ulang dengan outcome tersimpan** alih-alih mengeksekusi ulang — tidak ada loop reboot. Bila panggilan reboot ditolak platform, catatan dikoreksi ke `failed` dan di-ack `failed`. Aturan yang sama membuat ack yang hilang untuk perintah lain pulih tanpa eksekusi kedua.

### 5. Dashboard jujur: "seen" ≠ "applied"

Detail perangkat live menampilkan dua angka terpisah ("Kebijakan diterima" vs "Kebijakan diterapkan"), badge state (`applied`/`partial`/`pending`), dan daftar rule `unsupported`/`failed` dengan alasannya. Compliance tetap `unspecified` (ADR 0039): apply yang lulus bukan bukti kepatuhan berkelanjutan.

## Yang belum dikerjakan (jujur)

- **Kiosk belum diuji menahan aplikasi.** `setLockTaskPackages` teruji dijalankan di emulator dan statusnya tersimpan, tetapi siklus startLockTask/perilaku kiosk penuh bukan bagian run ini.
- **`applied_policy_version` tetap klaim klien** (ADR 0038 §3): server menyimpan apa yang dilaporkan, tidak memverifikasi keadaan perangkat.
- **Rule belum disarikan ke UI publish.** Editor policy mockup masih memakai bentuk sample; validasi server menolak bentuk lama dengan pesan yang jelas.
- **Wi-Fi, web filter, lokasi, pembaruan** tidak ada di skema — menunggu mekanisme penerapannya, bukan dibuat-buat agar UI terlihat lengkap.
- **mTLS/pinning (ADR 0032)** belum ada; jalur data masih bearer 90 hari (lihat audit report).

## Verifikasi

- **Server (PostgreSQL, role `cendoryx_app`):** draft dengan rule unknown ditolak tanpa jejak audit; publish menolak draft praskema (`PolicyRulesError`, revision kembali via rollback) dan lulus setelah draft diperbaiki; heartbeat dengan laporan enforcement menyimpan ketiga kolom dan heartbeat kosong tidak menghapusnya; handler menolak state/rule/status di luar batas dengan `400` tanpa menyentuh store; detail perangkat mengekspos `applied_policy_version`, `policy_apply_state`, `policy_rule_status`.
- **Android (JVM):** 109 tes lulus, termasuk parser rule, level `applied/partial/pending`, batas wire, persist-gagal menghentikan pass sebelum heartbeat, `applied_policy_version` hanya saat semua rule terminal, reboot dicatat sebelum panggilan platform dan redelivery meng-ack ulang tanpa eksekusi kedua. `assembleDebug` + `lintDebug` bersih.
- **Emulator:** lihat [runbook android-emulator-agent-loop](../runbooks/android-emulator-agent-loop.md) — enforcement per rule dan `applied_policy_version` terverifikasi end-to-end.
