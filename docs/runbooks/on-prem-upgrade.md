# Upgrade on-prem: menerapkan migrasi baru

Untuk operator yang menjalankan Cendoryx di satu host dengan `deploy/compose.prod.yml`. Isinya:
apa yang sebenarnya dilakukan job `migrate`, apa yang dicatatnya, cara menerapkan migrasi baru,
dan cara membuktikan bahwa migrasi itu benar-benar masuk — termasuk batas `/readyz` yang mudah
salah dibaca.

Rujukan: [ADR 0027](../decisions/0027-ci-and-deployment.md) (CI, image, compose produksi),
[server/README.md](../../server/README.md) (endpoint operasional, deployment, grant runtime role).
Semua perilaku di bawah dibaca dari `deploy/migrate.sh`, `deploy/compose.prod.yml` dan
`server/internal/httpapi/handler.go`, lalu diuji pada PostgreSQL 16 sekali pakai (lihat
"Verifikasi" di akhir).

## 1. Apa yang dilakukan job `migrate`

`migrate` adalah service sekali jalan (`restart: "no"`) dari image `postgres:16` yang
menjalankan `deploy/migrate.sh`. Berkas yang di-mount dari repo:

| Dari repo | Di container |
|---|---|
| `server/migrations/` | `/cendoryx/migrations` (read-only) |
| `server/dev/app-role.sql` | `/cendoryx/app-role.sql` (read-only) |
| `deploy/migrate.sh` | `/cendoryx/migrate.sh` (read-only) |

Urutannya:

1. Membuat schema `cendoryx_deploy` dan tabel `applied_migration` bila belum ada, lalu
   `REVOKE ALL ON SCHEMA cendoryx_deploy FROM PUBLIC`.
2. Untuk setiap `/cendoryx/migrations/*.sql` dalam urutan byte (`LC_ALL=C`): kalau namanya sudah
   tercatat, cetak `skip` dan lanjut; kalau belum, jalankan berkas itu dengan
   `psql -v ON_ERROR_STOP=1 -q -f`, lalu catat namanya. Setiap berkas migrasi membawa
   `BEGIN`/`COMMIT` sendiri; pencatatannya adalah pernyataan terpisah sesudahnya.
3. Membuat role `cendoryx_app` bila belum ada, menerapkan `app-role.sql` (grant idempoten), lalu
   menyetel ulang password role itu dari `CENDORYX_APP_DB_PASSWORD`. Mengganti variabel di
   `deploy/.env` dan menjalankan ulang job = rotasi password.

Job ini wajib punya `CENDORYX_APP_DB_PASSWORD` (skrip berhenti dengan pesan jelas kalau kosong).
Service `api` menunggu `migrate` selesai **sukses** (`depends_on: service_completed_successfully`),
jadi migrasi yang gagal membuat API tidak naik.

### Apa yang dicatat di `cendoryx_deploy.applied_migration`

| Kolom | Tipe | Isi |
|---|---|---|
| `name` | `text`, PRIMARY KEY | **nama berkas** migrasi, mis. `0009_agent_loop.sql` — bukan path, bukan isi/checksum |
| `applied_at` | `timestamptz NOT NULL DEFAULT now()` | waktu pencatatan (UTC) |

Schema `cendoryx_deploy` sengaja tidak terlihat oleh role runtime: `REVOKE ALL ... FROM PUBLIC`.
Diverifikasi: `psql -U cendoryx_app -c 'SELECT count(*) FROM cendoryx_deploy.applied_migration'`
menjawab `ERROR: permission denied for schema cendoryx_deploy`.

## 2. Sebelum upgrade

1. Baca migrasi yang akan masuk: `git log --oneline -- server/migrations` dan `git diff` berkas barunya.
2. **Backup dulu.** `pwsh -File deploy/backup.ps1` (atau `bash deploy/backup.sh`). Langkah restore
   ada di kepala skrip itu: `stop api` → `pg_restore --clean --if-exists` → `run --rm migrate` →
   `start api`. Backup yang belum pernah diuji restore bukan backup.
3. Pastikan `deploy/.env` berisi `CENDORYX_MIGRATOR_DB_PASSWORD` dan `CENDORYX_APP_DB_PASSWORD`;
   compose menolak start bila salah satunya kosong.
4. Perkirakan jendela waktu: migrasi berjalan eksklusif di tabel yang disentuhnya.

## 3. Menerapkan migrasi baru

Dari akar checkout on-prem:

```powershell
git pull --ff-only
pwsh -File deploy/backup.ps1

# pastikan database hidup lebih dulu
docker compose --env-file deploy/.env -f deploy/compose.prod.yml up -d postgres

# jalankan migrasi saja, di depan (exit code terlihat langsung)
docker compose --env-file deploy/.env -f deploy/compose.prod.yml run --rm migrate
```

`run --rm migrate` adalah pola yang sudah dipakai prosedur restore di `deploy/backup.ps1`.
Alternatif yang sama sahnya: `docker compose --env-file deploy/.env -f deploy/compose.prod.yml up -d`
— service `migrate` ikut jalan, lalu `api` menyusul setelah migrate sukses.

Kalau `api` sudah berjalan sebelum migrasi dan container-nya tidak dibuat ulang oleh compose,
restart supaya proses memakai koneksi/skema yang baru:

```powershell
docker compose --env-file deploy/.env -f deploy/compose.prod.yml restart api
```

Stack ini juga membawa service **`web`** (nginx): menyajikan build dashboard (`web/dist`) dan
mem-proxy `/v1` ke `api` pada origin yang sama, sehingga dashboard dibuka tanpa `?api=`.
Buka `http://127.0.0.1:${CENDORYX_WEB_PORT}` (default 8902). Bila kode dashboard berubah,
bangun ulang gambarnya: `docker compose --env-file deploy/.env -f deploy/compose.prod.yml
up -d --build web`.

## 4. Membuktikan migrasi benar-benar masuk

### 4a. Log job `migrate`

```powershell
docker compose --env-file deploy/.env -f deploy/compose.prod.yml logs --no-color migrate | Select-Object -Last 15
```

Bentuk keluaran yang benar (disalin dari uji, berkas 0001–0009 lalu satu migrasi probe):

```text
apply 0008_device_enrollment.sql
apply 0009_agent_loop.sql
migrations and runtime role are up to date
```

Pada eksekusi berikutnya barisnya menjadi `skip  0009_agent_loop.sql (already applied)`. Job yang
sukses berakhir dengan baris `migrations and runtime role are up to date` dan exit code 0.

### 4b. Isi tabel pencatat (bukti utama)

```powershell
docker compose --env-file deploy/.env -f deploy/compose.prod.yml exec -T postgres psql -U cendoryx_migrator -d cendoryx -c "SELECT name, applied_at FROM cendoryx_deploy.applied_migration ORDER BY name"
```

Yang harus terlihat: satu baris per berkas migrasi (tidak ada yang dobel — `name` adalah primary
key), baris baru dengan `applied_at` baru saja, dan tidak ada berkas lama yang berubah waktunya.
Kalau jumlah baris tidak bertambah padahal log menulis `apply`, jangan lanjut: periksa log psql.

### 4c. `/readyz` — dan apa yang **tidak** dibuktikannya

```powershell
curl.exe -i http://127.0.0.1:8080/readyz
```

(Port dari `CENDORYX_API_PORT` di `deploy/.env`; API hanya mendengar di `127.0.0.1`, jadi jalankan
dari host. Di PowerShell 7: `Invoke-WebRequest -SkipHttpErrorCheck http://127.0.0.1:8080/readyz`.)

| Jawaban | Arti |
|---|---|
| `200 {"status":"ready","reason":"authenticated API; writes are audited, and health only proves the stores are wired"}` | Proses hidup dan store terpasang. |
| `503 {"status":"not_ready","reason":"database, authentication and agent gateway are not configured"}` | Proses hidup tanpa store — env database kosong atau gagal dibaca saat start. |
| `200 {"status":"ok"}` dari `/healthz` | Selalu, selama proses hidup; ini yang dipakai healthcheck compose. |

**Batas penting:** `/readyz` tidak menjalankan kueri ke PostgreSQL. Handler-nya hanya melaporkan
apakah store terpasang saat proses start (`server/internal/httpapi/handler.go`). Artinya
`/readyz` 200 **bukan** bukti skema sudah terbaru: migrasi yang belum diterapkan tidak mengubah
jawabannya, dan migrasi yang gagal pun tidak membuatnya 503 selama API sempat start. Bukti skema
ada di 4b (dan di log migrate), bukan di `/readyz`.

### 4d. Uji fungsional singkat

Buka satu endpoint yang memakai objek baru (mis. setelah migrasi perintah:
`GET /v1/devices/{id}/commands`), atau login lalu muat halaman yang membacanya. `500` disertai log
`relation ... does not exist` berarti migrasi belum masuk — kembali ke 4a/4b.

## 5. Kalau migrasi gagal

Perilaku yang sudah diuji (berkas probe yang sengaja gagal di tengah):

- `psql` berhenti pada error pertama (`ON_ERROR_STOP=1`), job keluar dengan **exit code 3**.
- Transaksi berkas itu di-`ROLLBACK`: tabel yang sempat dibuat di berkas yang gagal **tidak ada**,
  dan namanya **tidak tercatat** di `applied_migration`.
- Berkas berikutnya **tidak** dijalankan (gagal cepat), dan `api` tidak naik karena `depends_on: service_completed_successfully` di `deploy/compose.prod.yml`.

Langkahnya:

1. Perbaiki penyebabnya. Jangan mengedit berkas migrasi yang **sudah** tercatat di database lain
   mana pun; berkas yang gagal dan belum tercatat boleh diperbaiki, tetapi koordinasikan dengan
   pengembang karena berkas migrasi adalah milik repo, bukan milik host.
2. Jalankan ulang `run --rm migrate`; hanya berkas yang belum tercatat yang dijalankan (diuji).
3. Kalau database harus dikembalikan: ikuti prosedur restore di kepala `deploy/backup.ps1`.

Tidak ada migrasi `down`. Rollback = restore backup.

## 6. Database yang dimigrasi manual (adopsi)

Database yang sudah dimigrasi dengan `psql -f` sebelum `migrate.sh` dipakai harus **dicatat lebih
dulu**, kalau tidak job akan menjalankan ulang berkas lama dan gagal keras (ADR 0027). Untuk setiap
berkas yang sudah benar-benar diterapkan:

```sql
INSERT INTO cendoryx_deploy.applied_migration (name) VALUES ('0009_agent_loop.sql');
```

`name` harus sama persis dengan nama berkas (dasar nama, tanpa direktori). Setelah itu tetap
terapkan `server/dev/app-role.sql` (grant) — tanpa grant baru, role runtime bisa gagal dengan 500
pada tabel baru (`server/README.md`). Cara paling aman tetap: biarkan `migrate.sh` yang
melakukannya.

## 7. Batas jujur

- Yang diuji di sini adalah `deploy/migrate.sh` **langsung di container** terhadap PostgreSQL 16
  sekali pakai. Rangkaian compose (`up -d`, `run --rm migrate`, urutan `depends_on`) mengikuti
  `deploy/compose.prod.yml` dan ADR 0027; saya tidak menaikkan stack produksi di mesin ini.
- Pencatatan berdasarkan **nama berkas** saja: mengubah isi berkas yang sudah tercatat tidak
  terdeteksi, dan mengganti nama berkas membuatnya dianggap migrasi baru (ADR 0027).
- Belum ada backup terjadwal, enkripsi, retensi, offsite, atau PITR (ADR 0027).
- `/readyz` bukan health check database; tidak ada probe yang memverifikasi skema.

## Verifikasi (2026-11-02)

PostgreSQL 16 sekali pakai, `deploy/migrate.sh` dijalankan lewat container `postgres:16` dengan
mount yang sama seperti `compose.prod.yml`:

```text
RUN 1 (database kosong):  apply 0001..0009  → exit 0
RUN 2 (ulang):            skip 0001..0009 (already applied) → exit 0
applied_migration:        9 baris, name = nama berkas, applied_at terisi
\d cendoryx_deploy.applied_migration: name text NOT NULL (PK), applied_at timestamptz NOT NULL DEFAULT now()
cendoryx_app membaca schema itu:  ERROR: permission denied for schema cendoryx_deploy
RUN 3 (0099_probe_upgrade.sql baru): apply 0099 → 10 baris; RUN 4: skip 0099
RUN 5 (0098_probe_bad.sql gagal di tengah): exit 3, 9 baris (0098 tidak tercatat), tabel parsial tidak ada, 0099 tidak dijalankan
RUN 6 (0098 diperbaiki): apply 0098, apply 0099 → exit 0
/readyz dengan store:   200 {"status":"ready","reason":"authenticated API; writes are audited, and health only proves the stores are wired"}
/readyz tanpa store:    503 {"status":"not_ready","reason":"database, authentication and agent gateway are not configured"}
/healthz tanpa store:   200 {"status":"ok"}
```

Container dan network probe dihapus setelah uji; database dev bersama tidak disentuh.

## Retensi data per kategori (ADR 0010)

Runtime tidak boleh menghapus riwayat kustodi (doktrin ADR 0025: birthday trail
append-only). Pemangkasan adalah pekerjaan pemilik/operator dengan peran berprivilese:

```bash
# Jendela kustodi (default 5 tahun) — sesi tertutup yang lebih tua dihapus.
CENDORYX_DATABASE_URL="postgres://cendoryx_migrator:...@127.0.0.1:5432/cendoryx?sslmode=disable" \
  cendoryx-admin retention custody --days 1825
```

Kategori dan jendela:
- `device_event` (telemetri): 90 hari, otomatis di sweep runtime.
- `alert_notification`: 90 hari, otomatis di sweep runtime.
- `shift_session` (kustodi): `CENDORYX_RETENTION_CUSTODY_DAYS` (default 1825 = 5 tahun),
  via job berprivilese di atas — BUKAN runtime.
- `audit_event`: append-only; jendela 7 tahun adalah KEPUTUSAN PEMILIK untuk di-purge,
  tidak diotomasi (imutabilitas ADR 0025).
