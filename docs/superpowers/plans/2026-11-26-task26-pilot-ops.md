# Task 26: Runbook Pilot + Laporan Metrik + Gerbang Fase — Implementation Plan

> **For agentic workers:** Follow strict TDD (`RED -> GREEN`), keep diff minimal, verify Go + Web + Live E2E, and update `Cendoryx-Mockup.html` plus `docs/plans/2026-11-pilot-plan.md`.

## Tasks

1. **Backend Store (`server/internal/store/pilot_report.go` & `pilot_report_test.go`)**
   - Test FIRST against `cendoryx_test` Postgres: seed devices (online & offline), commands with known durations (`finished_at - created_at`), shift sessions (`created_at - started_at`), `audit_event` (`device.retire`/`device.reenroll`), `remote_session` (connected vs failed/pending), `backup_run`, plus tenant isolation check.
   - Implement `PilotMetrics`, `PilotReportReader`, `PilotReport(ctx, tenantID, from, to, now)` in PostgreSQL using `usageZone` date bounds and existing `SELECT` grants in `dev/app-role.sql`.

2. **Backend HTTP Handler (`server/internal/httpapi/pilot_report.go`, `handler.go`, `pilot_report_test.go`)**
   - Test FIRST: role RBAC (`CapDevicesRead` allows all roles, unauthenticated 401), invalid/reversed/>366d params return `400`, passes session `TenantID` and returns JSON metrics matching store output.
   - Register `registerPilotReportRoutes` (`GET /v1/reports/pilot`) in `handler.go`.

3. **Frontend API Client, i18n, UI & Mockup (`web/src/lib/api.ts`, `web/src/i18n/en.ts`, `web/src/i18n/id.ts`, `web/src/pages/reports/ReportsPage.tsx`, `Cendoryx-Mockup.html`)**
   - Add `ApiPilotReport` + `fetchPilotReport` in `web/src/lib/api.ts`.
   - Add symmetric `reports.pilot.*` translation keys to `en.ts` and `id.ts`.
   - Build `LivePilotPanel` inside `ReportsPage.tsx` (5 metric KPI cards with threshold badges, phase-gate rollout checklist with restore drill indicator, date filter, reload & CSV export).
   - Run `tsc -b`, `node dev/check-i18n.mjs`, `pnpm build`, `pnpm build:file`, copy `Cendoryx-Mockup.html`, and run `node dev/e2e-demo-gate.cjs`.

4. **Runbook Pilot Bahasa Indonesia (`docs/runbooks/pilot-operations.md`)**
   - Author complete Bahasa Indonesia pilot operations runbook covering Linux/Windows install, Zoraxy/NPM proxy, USB 1-click vs QR Setup Wizard SOP + DNS/SPKI migration & web self-update, Zebra StageNow, remote view/control & MIUI onboarding, backup/restore drill, server/APK update, License Server, incident playbook, and Phase Gate checklist.

5. **End-to-End Live Verification & Plan Closure (`web/dev/e2e-pilot-report.cjs`, `docs/plans/2026-11-pilot-plan.md`)**
   - Run Go server (`E:\gotmp-k2\cendoryx.exe` rebuilt from `main`), insert deterministic seeded/lab rows into DB (cleaned up or clearly scoped), run Playwright Chrome E2E `web/dev/e2e-pilot-report.cjs` asserting exact metric values on `/reports` UI + phase-gate badges + zero `pageerror`s.
   - Update `docs/plans/2026-11-pilot-plan.md` Task 26 `[x]`, commit cleanly on `main`.
