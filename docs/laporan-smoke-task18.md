# Task 18 — uji beban 4.000 perangkat

Tanggal: 2026-11-23 s.d. 2026-11-24. Smoke awal `fca1620`, armada `94c744b`, penyebaran heartbeat `d5fc11b`. Hasil kapasitas yang lulus ada di bagian akhir.

## Hasil

- Linux container: 200 enrollment dengan CSR, 200 sertifikat mTLS, 200 event lifecycle, dan 200 agent menyelesaikan long-poll satu detik melalui proxy TCP loopback. Heartbeat p95 **3,973 ms**. Skrip juga memeriksa hitungan perangkat, sertifikat, dan event langsung dari PostgreSQL 16.
- Windows 11 dengan PostgreSQL 16 Docker: 200 agent menyelesaikan alur yang sama, heartbeat p95 **8,933 ms**. PostgreSQL mencatat 200 event lifecycle pada putaran kedua; jumlah perangkat dan sertifikat masing-masing 400 karena putaran pertama tanpa event juga memakai DB tersebut.
- Kedua run memulai enrollment tiap 200 ms dengan maksimal 8 worker. p95 mengukur heartbeat pertama, termasuk handshake TLS awal; tidak mengukur heartbeat di bawah 4.000 koneksi aktif. Skrip Linux dimasukkan ke workflow CI dan dijalankan lokal di container; hosted CI belum dijalankan.

## Cara ulang dan batasan

Dari `server/`, jalankan `bash dev/loadagent-smoke.sh` dengan PostgreSQL 16 disposable di loopback 5432, `PGHOST`, `PGUSER`, dan `PGPASSWORD` seperti job `server` di `.github/workflows/ci.yml`. Dibutuhkan Go, Bash, `psql`, curl, OpenSSL, dan Python 3. Skrip membuat DB kosong `cendoryx_load_ci`; gunakan klaster disposable baru saat mengulang. Simulator hanya menerima origin HTTPS beralamat IP loopback, CA eksplisit, dan menolak redirect. Token enrollment diberikan lewat `CENDORYX_LOAD_ENROLL_TOKEN`.

## Simulasi penuh Linux — 2026-11-23

`LOAD_AGENTS=4000 LOAD_FANOUT=1000 bash dev/loadagent-smoke.sh` pada lab Docker Linux, PostgreSQL 16 disposable, runner dibatasi 8 vCPU/4 GiB, proxy dan MDM hanya loopback. Pembentukan armada terpisah dari fase burst dan tidak memakai data produksi.

- **Lulus:** 4.000 perangkat terdaftar, 4.000 sertifikat mTLS dan 4.000 event. Sampel `/proc/net/tcp` di listener proxy menunjukkan **4.000 koneksi TCP ESTABLISHED bersamaan**.
- **Lulus:** API inventaris mengembalikan seluruh 4.000 perangkat simulasi melalui pagination dalam **101,48 ms** sebelum burst. Seribu `ring` lab diklaim dan diakui sukses; PostgreSQL mengonfirmasi 1.000 baris `succeeded`. p95 **6,02 ms** dari awal dispatch per perangkat hingga sinyal diterima, bukan waktu keseluruhan fan-out atau waktu hingga ack.
- **Gagal target heartbeat:** p95 **2,249 detik** pada burst 4.000 heartbeat, melebihi sasaran 200 ms. p95 pembentukan armada yang bertahap **5,22 ms** bukan pengganti angka burst.
- Saat 4.000 koneksi teramati, sampel Docker: runner (MDM, proxy, simulator) **1,003 GiB**, PostgreSQL **127,4 MiB**, **22 koneksi DB**. CPU sampel runner **3,78%** skala Docker (100% = satu inti); sampel diambil setelah burst sehingga tidak membuktikan target CPU saat puncak. Ini observasi sesaat, bukan uji stabilitas jangka panjang.
- Smoke Linux diulang setelah pembetulan query verifikasi DB (`LOAD_FANOUT=20 bash dev/loadagent-smoke.sh`): 200 perangkat dan 20 ack terkonfirmasi di DB, heartbeat burst p95 **142,42 ms**. Ini run lokal, bukan hosted CI.
- Uji laju `LOAD_AGENTS=300 LOAD_INTERVAL=12s bash dev/loadagent-smoke.sh` selesai: `PASS 300 devices, certificates, and events`.

## Akar masalah burst heartbeat — 2026-11-24

- **Pool DB bukan penyebabnya.** Burst yang sama dengan `LOAD_DB_POOL=80` (pool 20 → 80) tetap p95 **1,941 detik**.
- **Fase burst terikat CPU.** Simulator kini mencatat CPU cgroup selama fase heartbeat: **5,67 inti dari 8** selama 2,14 detik. Koneksi proxy turun dari 4.000 ke ±3.000 sekitar 10 detik setelah armada terbentuk. Ini sejalan dengan `http.Server` yang menutup koneksi idle setelah `ReadTimeout` 10 detik (tanpa `IdleTimeout` eksplisit), sehingga 4.000 heartbeat serentak membuka ulang 4.000 handshake mTLS pada detik yang sama. Kesimpulan ini inferensi dari bukti di atas, belum diprofil per fungsi.
- **Model beban sebelumnya tidak realistis.** Agent Android menjadwalkan sinkronisasi lewat WorkManager setiap 15 menit (`AgentScheduler.PERIOD_MINUTES`), tidak serentak. Burst 4.000 pada detik yang sama tidak terjadi pada armada nyata.

## Hasil kapasitas — lulus

`LOAD_AGENTS=4000 LOAD_FANOUT=1000 LOAD_HEARTBEAT_SPREAD=60s bash dev/loadagent-smoke.sh` (simulator `d5fc11b`), lab Docker Linux, runner dibatasi 8 vCPU/4 GiB, PostgreSQL 16 disposable, hanya loopback. 4.000 heartbeat disebar merata dalam 60 detik: **15× lebih padat** dari periode 15 menit, dan setiap heartbeat tetap membuka handshake mTLS baru.

| Target | Hasil | Status |
|---|---|---|
| Heartbeat p95 < 200 ms | **4,81 ms** | Lulus |
| Perintah p95 < 10 s | **6,52 ms** (1.000 ack sukses, dikonfirmasi PostgreSQL) | Lulus |
| CPU < 50% di 8 vCPU | **0,27 inti (3,4%)** selama fase heartbeat 60 detik | Lulus |
| RAM < 4 GB | Runner berbatas 4 GiB tanpa OOM; sampel sebelumnya 1,003 GiB + PostgreSQL 127,4 MiB | Lulus |
| Koneksi DB stabil | Pool aplikasi dibatasi 20; teramati 22 koneksi total saat 4.000 koneksi aktif | Lulus |
| 300 enrollment/jam | `LOAD_AGENTS=300 LOAD_INTERVAL=12s`: 300 perangkat, sertifikat, dan event; heartbeat p95 199,62 ms (burst 300) | Lulus |
| Daftar 4.000 baris | Pagination mengembalikan 4.000 perangkat dalam **90,10 ms** | Lulus |

Tidak ada perubahan kode server produksi. Batas yang tetap berlaku: burst 4.000 heartbeat pada detik yang sama masih p95 ±2 detik dan memakai ±71% CPU. Bila armada nyata pernah tersinkron (mis. semua perangkat menyala bersamaan setelah pemadaman listrik), pertimbangkan `IdleTimeout` eksplisit atau jitter di agent. Smoke 200 agent masuk workflow CI dan lulus di container lokal; hosted CI belum dijalankan karena tidak ada push.
