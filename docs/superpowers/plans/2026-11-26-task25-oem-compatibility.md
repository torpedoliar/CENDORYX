# Task 25 — Multi-Brand Android Compatibility Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task.

**Goal:** Deliver cross-OEM Android compatibility hardening (battery/Doze & Xiaomi MIUI protections), a generalized multi-brand test harness (`server/dev/e2e-oem-compat.ps1`), and an evidence-backed compatibility matrix report (`docs/reports/task25-compatibility-matrix.md`).

**Tech Stack:** Android SDK 34 (`DevicePolicyManager`, `PowerManager`), Pure Kotlin JVM unit tests, PowerShell E2E harness + PostgreSQL 16 + ADB.

## Tasks

- [ ] **Task 1: Agent OEM Compatibility & Battery/Doze Hardening (`agent-android`)**
  - Write `OemCompatibilityTest.kt` (`RED`) -> implement `OemCompatibility.kt`, `AndroidPolicyApplier.kt` (`setUserControlDisabledPackages` API 30+), `AndroidManifest.xml` (`REQUEST_IGNORE_BATTERY_OPTIMIZATIONS`), `StatusActivity.kt`, `activity_status.xml`, `strings.xml` (`en`/`in`).
  - Run `:app:assembleDebug :app:testDebugUnitTest :app:lintDebug --offline -q` (`GREEN`) & commit.
- [ ] **Task 2: Generalized Multi-Brand Harness (`server/dev/e2e-oem-compat.ps1`)**
  - Parameterized `-Serial`, auto-detects OEM, radio/IMEI, `debug` vs `release`, Device Owner, optional Zebra steps.
  - Tests Enrollment/DO, Heartbeat + Doorbell + `deviceidle` Doze check, Inventory, Scan/Operator, Kiosk+PIN, Web Filter, `push_file`, Remote View/Control readiness, `user_control_disabled`, and optional `-IncludeReboot`.
- [ ] **Task 3: Hardware Verification & Matrix Report (`docs/reports/task25-compatibility-matrix.md`)**
  - Run `e2e-oem-compat.ps1` live on **Samsung SM-T515 (Android 11, DO)** (upgrade debug APK first) and collect non-DO MIUI/battery compatibility evidence safely on **Xiaomi `21061110AG` (Android 13, MIUI V140)** without touching existing accounts, plus **Zebra TC22 (Android 14, release v5)**.
  - Write truthful matrix table to `docs/reports/task25-compatibility-matrix.md` and record verification in `docs/plans/2026-11-pilot-plan.md`.
