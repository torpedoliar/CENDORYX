# ADR 0006: Agent Android native Kotlin sebagai Device Owner

**Status:** Diterima (2026-10-30)

**Keputusan:** Agent ditulis dalam Kotlin (Jetpack Compose, Coroutines, WorkManager), target minSdk 26 (Android 8.0). Didistribusikan langsung dari server (bukan Play Store), di-enroll via QR provisioning.
**Universal vs OEM:** Fitur inti hanya memakai API DevicePolicyManager standar. Fitur Zebra/Honeywell melalui managed configuration ke aplikasi OEMConfig vendor (dan Zebra EMDK/MX bila tersedia), terdeteksi saat runtime.
**Catatan Android 8:** beberapa API (mis. `setLockTaskFeatures`, API 28) tidak tersedia; agent harus menurunkan fitur dengan anggun berdasarkan API level.
