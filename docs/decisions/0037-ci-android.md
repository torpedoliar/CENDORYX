# ADR 0037: Agent Android dibangun CI — job `android` di GitHub Actions

**Status:** Diterima (2026-11-02). Melanjutkan [ADR 0027](0027-ci-and-deployment.md) tanpa
mengubahnya; aliran kerja k-ci.

## Masalah

ADR 0027 memasang tiga job (server, web, proto). Agent Android ditambahkan pada Gelombang 1
(aliran D, [ADR 0030](0030-android-agent-skeleton.md)) dan **tidak pernah** masuk CI: satu-satunya
bukti bahwa ia masih bisa dibangun adalah build manual di satu mesin Windows dengan JDK 17 portabel.

Akibatnya nyata:

- Kerusakan di `agent-android/` (API Kotlin, konfigurasi Gradle, versi AGP, resource) tidak
  menggagalkan apa pun. Ia baru terlihat saat seseorang kebetulan membangunnya.
- APK debug yang dipakai untuk uji `adb install` berasal dari laptop orang, bukan dari commit.
- Naiknya `compileSdk`/AGP atau perubahan runner image bisa mematahkan build tanpa sinyal.

## Keputusan

### 1. Job keempat, paralel
`.github/workflows/ci.yml` mendapat job `android` di samping `server`, `web`, `proto`; ketiga job
lama tidak disentuh. Pemicunya sama (`push` dan `pull_request` ke `main`), `permissions: contents:
read` dari tingkat workflow, `runs-on: ubuntu-latest`, `timeout-minutes: 25`.

### 2. Toolchain
`actions/setup-java@v4`, `distribution: temurin`, `java-version: "17"`. AGP 8.13 dan Kotlin 2.0.21
menolak JDK di bawah 17, sedangkan `java` di PATH bisa apa saja (di mesin pengembang di sini: 8).
Gradle tidak dipasang terpisah: `agent-android/gradlew` (mode 100755 di git, jadi `./gradlew`
langsung jalan) memakai wrapper 8.14.3 yang checksum SHA-256 distribusinya dipaku di
`gradle-wrapper.properties`.

### 3. Tiga tugas, tiga langkah
`./gradlew :app:assembleDebug`, lalu `:app:testDebugUnitTest`, lalu `:app:lintDebug`, masing-masing
satu langkah dari `working-directory: agent-android`. Satu pemanggilan gabungan akan
menyembunyikan tugas mana yang rusak dan menghentikan build pada kegagalan pertama tanpa nama tugas
yang jelas; tiga langkah memberi atribusi di UI dan tetap gagal cepat sebelum lint yang paling mahal.

### 4. Cache `~/.gradle` eksplisit
`actions/cache@v4` menyimpan `~/.gradle/caches` dan `~/.gradle/wrapper`,

```text
key: gradle-<runner.os>-<hashFiles(agent-android/**/*.gradle.kts,
                                   agent-android/gradle.properties,
                                   agent-android/gradle/wrapper/gradle-wrapper.properties)>
restore-keys: gradle-<runner.os>-
```

Kunci berubah ketika skrip build, `gradle.properties`, atau properti wrapper berubah; `restore-keys`
membuat unduhan lama tetap terpakai saat kunci berganti. Alternatif `setup-java` `cache: gradle`
atau `gradle/actions/setup-gradle` ditolak **untuk sekarang**: kunci cache-nya menjadi detail
internal action, sementara repo ini memilih konfigurasi eksplisit (bandingkan `setup_only` pada
`bufbuild/buf-action`). `setup-gradle` adalah peningkatan wajar bila nanti butuh build scan atau
dependency graph.

### 5. Artifact
| Nama | Path | `if-no-files-found` |
|---|---|---|
| `cendoryx-agent-debug-apk` | `agent-android/app/build/outputs/apk/debug/app-debug.apk` | `error` |
| `cendoryx-agent-debug-lint` | `agent-android/app/build/reports/lint-results-debug.*` | `warn` |
| `cendoryx-agent-debug-unit-tests` | `agent-android/app/build/reports/tests/testDebugUnitTest` | `warn` |

Path artifact relatif ke workspace, bukan ke `working-directory` job. APK memakai `error` supaya
path yang berubah tidak diam-diam berhenti menerbitkan biner; dua laporan memakai `warn` dan
`if: ${{ !cancelled() }}` supaya kegagalan tugas di atasnya tetap menyertakan penyebabnya tanpa
menambah kegagalan kedua. Laporan unit test adalah tambahan di luar permintaan awal: justru saat
tes gagal, laporan itulah yang dibutuhkan.

### 6. SDK Android tidak dipasang job
Image `ubuntu-latest` sudah membawa Android SDK. Job hanya **melaporkan** `$ANDROID_HOME` serta isi
`platforms`/`build-tools` di satu langkah diagnostik, supaya kegagalan pertama menyebut platform
yang hilang alih-alih gagal tiga langkah kemudian. Kalau image suatu hari menghapus
`platforms;android-34`, perbaikannya satu langkah `sdkmanager` — dicatat di sini supaya tidak
ditebak ulang.

## Yang tidak dicakup (jujur)

- **Build rilis dan signing.** Tidak ada kunci rilis (ADR 0030), tidak ada `signingConfig`,
  tidak ada rahasia signing di CI. Job ini hanya debug; APK debug ditandatangani kunci debug
  Android yang bersifat publik dan tidak boleh dikirim ke pelanggan. Prosedurnya:
  [runbooks/release-android.md](../runbooks/release-android.md).
- **Penegakan checksum QR.** Langkah CI yang menolak rilis bila
  `PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM` tidak cocok (butir R2 di
  [runbooks/agent-hardening.md](../runbooks/agent-hardening.md)) belum ada.
- **Uji emulator/perangkat.** Tidak ada runner dengan emulator; 18 tes JVM tetap satu-satunya
  bukti perilaku, dan provisioning QR belum pernah dijalankan end-to-end (ADR 0030 butir 5).
- **Pemindaian dependensi, Gradle configuration cache, `targetSdk` 35/36.** Semua di luar lingkup.

## Verifikasi saat keputusan dibuat

| Pemeriksaan | Hasil |
|---|---|
| YAML dapat di-parse | `yaml.safe_load` OK; urutan job `server, web, proto, android`; job lama utuh |
| `actionlint` | v1.7.12 (dibangun dari sumber, `go run`) pada `.github/workflows/ci.yml`: **exit 0, tanpa temuan**. Kontrol negatif: menyalin berkas dan menghapus `@v4` dari `actions/checkout` membuat actionlint melaporkan `specifying action ... ref is missing` |
| Perintah Gradle yang sama, lokal | `:app:assembleDebug :app:testDebugUnitTest :app:lintDebug` → `BUILD SUCCESSFUL`, 62 detik dengan cache/daemon hangat; `app-debug.apk` 850.835 byte; laporan `lint-results-debug.{html,txt,xml}`; dua berkas `TEST-*.xml` |
| `shellcheck` | Tidak terpasang di mesin ini, jadi actionlint tidak memeriksa isi skrip `run:` secara semantik — hanya sintaksisnya sendiri |

**Job ini belum pernah berjalan di runner GitHub.** Eksekusi pertama terjadi setelah integrator
merge dan push ke `main` (atau pada PR pertama setelahnya). Sampai itu terjadi, durasi, ketersediaan
`platforms;android-34` di image, dan perilaku cache hanya **asumsi** yang dicatat di atas.

## Konsekuensi

- Mulai sekarang, perubahan yang mematahkan `agent-android/` menggagalkan CI.
- Biaya: satu job tambahan per push/PR (±1 menit dengan cache hangat menurut pengukuran lokal;
  eksekusi dingin di runner akan lebih lama karena unduhan Gradle 8.14.3 + AGP).
- APK debug kini bisa diunduh dari halaman run, bukan dari laptop seseorang.
- Release tetap pekerjaan manusia sampai kunci, hosting APK, dan checksum diputuskan.
