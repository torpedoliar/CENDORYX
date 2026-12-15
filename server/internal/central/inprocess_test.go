package central

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// Task 10 executor tests: only refresh_status and sync_license run in-process; every other
// official action is refused so an approved-but-unimplemented task never looks executed.

func TestInProcessExecutorRunsOnlyRefreshAndSyncLicense(t *testing.T) {
	ctx := context.Background()
	sync := &fakeLicenseSync{raw: []byte(`{"signed":"license"}`)}
	// The executor no longer emits its own audit events: the runner owns the single
	// executed/approved trail (TestNoDuplicateExecutedAudit pins exactly-once).
	ex := &TaskExecutor{License: sync}

	// Unknown actions are still not executable. This executor has no Backup/Upgrade wiring,
	// so backup_local and upgrade_official refuse here too (covered properly in
	// f4_backup_upgrade_test.go and f4_upgrade_execution_test.go with synthetic doubles).
	for _, action := range []string{"shell", "exec"} {
		_, _, err := ex.Execute(ctx, Task{TaskID: newTestUUID(), ActionType: action})
		if !errors.Is(err, ErrActionNotExecutable) {
			t.Fatalf("action %q = %v, want ErrActionNotExecutable", action, err)
		}
	}
	if len(sync.applied) != 0 {
		t.Fatal("a non-executable action touched the license path")
	}

	// sync_license requests the approved license then applies it after verification.
	summary, _, err := ex.Execute(ctx, Task{TaskID: newTestUUID(), ActionType: ActionSyncLicense})
	if err != nil || summary != "license applied" {
		t.Fatalf("sync_license = %q, %v", summary, err)
	}
	if len(sync.applied) != 1 || string(sync.applied[0]) != `{"signed":"license"}` {
		t.Fatalf("applied = %v", sync.applied)
	}

	// A verification refusal surfaces as an execution failure, not a success.
	sync.applyErr = errors.New("replacement floor refused")
	if _, _, err := ex.Execute(ctx, Task{TaskID: newTestUUID(), ActionType: ActionSyncLicense}); err == nil {
		t.Fatal("verification failure was reported as success")
	}
}

func TestInProcessExecutorNeverRunsWithoutWiring(t *testing.T) {
	ctx := context.Background()
	ex := &TaskExecutor{}
	for _, action := range []string{ActionRefreshStatus, ActionSyncLicense} {
		if _, _, err := ex.Execute(ctx, Task{TaskID: newTestUUID(), ActionType: action}); err == nil {
			t.Fatalf("%s ran without a wiring", action)
		}
	}
}

// fakeLicenseSync records the call and returns a canned signed file.
type fakeLicenseSync struct {
	raw      []byte
	applyErr error
	applied  [][]byte
}

func (f *fakeLicenseSync) RequestApprovedLicense(_ context.Context, _ Task) (json.RawMessage, error) {
	return f.raw, nil
}

func (f *fakeLicenseSync) ApplySignedLicense(_ context.Context, raw []byte) error {
	if f.applyErr != nil {
		return f.applyErr
	}
	f.applied = append(f.applied, raw)
	return nil
}

func newTestUUID() string {
	var b [16]byte
	t := time.Now().UnixNano()
	for i := range b {
		b[i] = byte(t >> (uint(i) % 8 * 8))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	const hex = "0123456789abcdef"
	out := make([]byte, 0, 36)
	for i, v := range b {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = append(out, hex[v>>4], hex[v&0x0f])
	}
	return string(out)
}
