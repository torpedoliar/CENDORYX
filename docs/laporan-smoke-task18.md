# Task 18 — hasil awal smoke 200 agent

Tanggal: 2026-11-23. Implementasi `fca1620`. Ini bukan bukti kapasitas pilot.

## Hasil

- Linux container: 200 enrollment dengan CSR, 200 sertifikat mTLS, 200 event lifecycle, dan 200 agent menyelesaikan long-poll satu detik melalui proxy TCP loopback. Heartbeat p95 **3,973 ms**. Skrip juga memeriksa hitungan perangkat, sertifikat, dan event langsung dari PostgreSQL 16.
- Windows 11 dengan PostgreSQL 16 Docker: 200 agent menyelesaikan alur yang sama, heartbeat p95 **8,933 ms**. PostgreSQL mencatat 200 event lifecycle pada putaran kedua; jumlah perangkat dan sertifikat masing-masing 400 karena putaran pertama tanpa event juga memakai DB tersebut.
- Kedua run memulai enrollment tiap 200 ms dengan maksimal 8 worker. p95 mengukur heartbeat pertama, termasuk handshake TLS awal; tidak mengukur heartbeat di bawah 4.000 koneksi aktif. Skrip Linux dimasukkan ke workflow CI dan dijalankan lokal di container; hosted CI belum dijalankan.

## Cara ulang dan batasan

Dari `server/`, jalankan `bash dev/loadagent-smoke.sh` dengan PostgreSQL 16 disposable di loopback 5432, `PGHOST`, `PGUSER`, dan `PGPASSWORD` seperti job `server` di `.github/workflows/ci.yml`. Dibutuhkan Go, Bash, `psql`, curl, OpenSSL, dan Python 3. Skrip membuat DB kosong `cendoryx_load_ci`; gunakan klaster disposable baru saat mengulang. Simulator hanya menerima origin HTTPS beralamat IP loopback, CA eksplisit, dan menolak redirect. Token enrollment diberikan lewat `CENDORYX_LOAD_ENROLL_TOKEN`.

## Gerbang tersisa

- Pisahkan pembentukan armada dari fase operasi agar bisa membuktikan 4.000 agent aktif bersamaan, bukan hanya 4.000 enrollment berurutan. Verifikasi laju 300 enrollment/jam terpisah.
- Ukur distribusi heartbeat dan pengiriman/ack perintah lab yang aman untuk 1.000 agent, hasil pagination pada daftar 4.000 perangkat, CPU (8 vCPU), RAM, dan koneksi PostgreSQL pada beban stabil. Optimasi hanya setelah bottleneck terukur.
- Jalankan smoke di CI sesuai kebijakan repo, catat laporan Linux penuh, dan jangan tandai `[x]` sebelum gerbang selesai. Tidak ada perubahan jalur agent produksi pada checkpoint ini.
