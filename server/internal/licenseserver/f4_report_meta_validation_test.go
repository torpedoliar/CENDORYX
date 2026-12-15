package licenseserver

import (
	"encoding/json"
	"testing"
)

// Task 13 Security finding 3: Central keeps the narrow upgrade metadata but validates every
// value's type and shape, so a path, nested object or wrong scalar is refused, not stored.

func TestValidateReportMetaUpgradeKeys(t *testing.T) {
	const runID = "33333333-3333-4333-8333-333333333333"
	valid := []string{
		`{"update_run_id":"` + runID + `"}`,
		`{"updater_run_id":"upd-7"}`,
		`{"to_version":"0.3.0"}`,
		`{"backup_ref":"pre-update-20261215T100000Z.dump"}`,
		`{"update_run_id":"` + runID + `","updater_run_id":"upd-7","to_version":"0.3.0-rc.1+build5"}`,
	}
	for _, raw := range valid {
		if err := validateReportMeta(json.RawMessage(raw)); err != nil {
			t.Fatalf("%s refused: %v", raw, err)
		}
	}
	invalid := []string{
		// Wrong scalar types.
		`{"update_run_id":7}`,
		`{"updater_run_id":true}`,
		`{"to_version":["0.3.0"]}`,
		// Path-shaped or free text.
		`{"update_run_id":"/srv/update/run"}`,
		`{"updater_run_id":"C:\\srv\\upd"}`,
		`{"to_version":"../../etc/passwd"}`,
		`{"to_version":"0.3.0 something else"}`,
		// Nested objects are never metadata.
		`{"to_version":{"v":"0.3.0"}}`,
		// The backup reference is a basename, never a path.
		`{"backup_ref":"/var/backups/pre.dump"}`,
		`{"backup_ref":"C:\\ProgramData\\pre.dump"}`,
		`{"backup_ref":".."}`,
		`{"backup_ref":42}`,
		// Oversized values.
		`{"updater_run_id":"` + string(make([]byte, 129)) + `"}`,
	}
	for _, raw := range invalid {
		if err := validateReportMeta(json.RawMessage(raw)); err == nil {
			t.Fatalf("%s was accepted", raw)
		}
	}
	// Unknown keys stay refused.
	if err := validateReportMeta(json.RawMessage(`{"upgrade_path":"/srv/x"}`)); err == nil {
		t.Fatal("unknown key accepted")
	}
}
