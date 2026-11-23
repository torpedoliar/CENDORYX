# Task 18 — hasil awal smoke 200 agent

Tanggal: 2026-11-23. Implementasi `fca1620`. Ini bukan bukti kapasitas pilot.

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
- Uji terpisah `LOAD_AGENTS=300 LOAD_INTERVAL=12s bash dev/loadagent-smoke.sh` berjalan. Sampel interim menunjukkan 79 enrollment dalam rentang 936 detik antarenrollment; jangan perlakukan sampel ini sebagai kelulusan satu jam.

## Gerbang tersisa

- Ambil hasil akhir uji laju 300 enrollment/jam. Jalankan smoke di hosted CI hanya jika kebijakan publikasi berubah; belum ada push.
- Profil burst heartbeat sebelum mengubah jalur produksi. Ulangi pada beban stabil dengan sampling CPU yang mencakup fase burst, dan ukur koneksi DB sepanjang fase. Target p95 heartbeat belum tercapai.
- Implementasi simulator armada: `94c744b`. Tidak ada perubahan jalur agent produksi; jangan tandai Task 18 `[x]`.
