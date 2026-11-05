# Shift custody on shared devices

This runbook describes the production Shift Mode v1 contained in the agent status screen, plus the server pipeline. It is not a custody-history dashboard.

## Current behavior

- An enrolled device sends `shift_login` with an employee ID. The server resolves it against an active operator at the device's site, then opens `shift_session` in the same transaction as the accepted `device_event`.
- An unknown or inactive employee ID is rejected and raises an `operator.unknown` alert. The employee ID is sanitized (control characters stripped, 64-rune cap) before it is quoted in the summary, and both custody alert types dedup: one **open** alert per device+type per hour, so a device retrying a refused login cannot flood the queue. Acknowledging, resolving, or waiting out the hour reopens the tap.
- A shift login on a device whose group is not `shared_login` (dedicated or shared–anonymous) is rejected and raises a `shift.not_shared_mode` alert — a configuration mismatch, kept distinct from `operator.unknown`.
- `shift_logout` refers to the login event UUID (`session_client_event_id`) and closes that device's matching open session. A logout received before its login is retained for retry; replaying a completed logout is harmless. A login the server refused — unknown operator **or** a payload rejected at validation — leaves a receipt, so its logout becomes a harmless no-op instead of retrying `login_missing` forever.
- A login on another device closes the employee's previous active session. Device detail shows the holder's identity only to roles with `custody.read` (owner/admin/operator-manager, ADR 0047); other roles see `holder_present` — that the device is held — without the operator's identity.
- Lifecycle closes: re-enrolling a device (reinstall/re-provision) closes its open session as `re_enrolled`, and a **succeeded** wipe acknowledgement closes it as `wiped` — in the same transaction as the re-enroll / ack (ADR 0032). A failed wipe closes nothing.
- A session left open by a device that went offline mid-shift is closed automatically by the background sweeper after 72 hours (`close_reason = late_offline`, `ended_at = started_at + 72h`): the real end is unknown, so the custody duration is capped rather than invented. Fresh sessions and closed history are never touched.
- Operators are managed through the people-manage API (`/v1/operators`, owner/admin/operator-manager): create, edit, deactivate and delete, every write audited. Deleting an operator with custody history is refused (409) so shift sessions keep a real FK target; `pin_verifier` is never readable or writable through the API (ADR 0047). Renaming an operator does not rewrite custody history (the session snapshot, migration 0023); changing an employee id is deactivate-and-create.
- Production operators use **Check In** and **End Shift** in `StatusActivity`. Check In is only offered when the last heartbeat reported the device group's `device_mode` as `shared_login` — the screen stays closed on dedicated/anonymous groups and until the first heartbeat names the mode (fail closed). End Shift remains so a locally queued shift can still be ended. Check In accepts keyboard or Zebra DataWedge-injected Employee ID text. Both actions are offline-first: the device queues `shift_login`/`shift_logout` and shows a local queued status until the next sync; only the server's `current_shift` confirms that it processed the event.
- The debug APK's `DEBUG_SHIFT_LOGIN` / `DEBUG_SHIFT_LOGOUT` broadcasts remain for e2e testing only. The receiver is not in the release manifest.

## Verification

The Go integration test `TestShiftEvents` exercises login, holder lookup, cross-device replacement, logout replay, and unknown-operator alerting against PostgreSQL, but skips when `CENDORYX_TEST_DATABASE_URL` and `CENDORYX_TEST_MIGRATOR_URL` are unset.

The physical/emulator harness is `server/dev/e2e-emulator-mtls.ps1 -Serial <adb-serial> -DeviceServer https://<host-ip>:18782`; its shift section checks that the server session opens and closes. Run only against the disposable development database and a test device.

The unit test `DoorbellTest.removeAckedDropsOnlyNamedEventsAndSequenceSurvivesAnEmptyQueue` covers the persistent event sequence after the queue is drained, the failure mode that previously caused subsequent shift events to be retried as out of order. The upload response's `watermark` (the server's highest accepted sequence) plus `EventOutbox.renumberAfter` now recover the remaining case — an identity kept while the local counter reset: `DoorbellTest.renumberAfterMovesUnseenEventsPastTheWatermarkKeepingIdsAndOrder` on the JVM, the response-watermark assertions in `store.TestSignalAndEventPipeline` on Go. `DoorbellTest.aCipherFailureFailsTheAppendAndLeavesTheQueueUnchanged` and `DoorbellTest.anEmptyCiphertextIsRejectedInsteadOfSilentlyStored` pin the fail-hard contract: a Keystore or disk failure refuses to queue the event, leaves the previous outbox intact, and the shift login rolls its local marker back with a visible error instead of showing a shift the server never heard about.

## Operational gaps

- There is no scanner or PIN workflow yet. Production operators must not use the debug broadcast seam.
- The agent status text is a queued local state, not custody proof. A rejected login may not become visible until the server alert / dashboard `current_shift` says so.
- The dashboard custody view mixes clearly-labelled sample tools with live reads: the live history panel and the custody usage report (`GET /v1/reports/usage`, daily UTC aggregates, 366-day cap, CSV export) render only for `custody.read` roles in an authenticated session (ADR 0046). Live device detail shows `current_shift` for `custody.read` roles and `holder_present` for the rest (ADR 0047).
- An accepted outbox event means server acknowledgement, not independent verification that a human physically handed custody over. Continue to follow local handoff controls.
