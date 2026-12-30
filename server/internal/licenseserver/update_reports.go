package licenseserver

// Update reports: what an MDM server tells the License Server about one finished update.
// The columns below are the whole list (contract 0.6.0 §1.8); there is no free error text.

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

const updateReportSchema = 1

type UpdateReportPayload struct {
	Schema            int    `json:"schema"`
	ReportID          string `json:"report_id"`
	InstanceID        string `json:"instance_id"`
	KeyFingerprint    string `json:"key_fingerprint"`
	Timestamp         string `json:"timestamp"`
	FromVersion       string `json:"from_version"`
	ToVersion         string `json:"to_version"`
	UpdaterVersion    string `json:"updater_version"`
	OS                string `json:"os"`
	Arch              string `json:"arch"`
	Source            string `json:"source"` // server | file
	StartedAt         string `json:"started_at"`
	FinishedAt        string `json:"finished_at"`
	Step              string `json:"step"`
	Kind              string `json:"kind"` // ok | not_started | restored | check | help
	ReasonCode        string `json:"reason_code"`
	MigrationsApplied bool   `json:"migrations_applied"`
	DBRestored        bool   `json:"db_restored"`
	DataUnchanged     bool   `json:"data_unchanged"`
	Recovered         bool   `json:"recovered"`
	DiskFreeBytes     int64  `json:"disk_free_bytes"`
	DiskNeedBytes     int64  `json:"disk_need_bytes"`
	DBSizeBytes       int64  `json:"db_size_bytes"`
	Migration         string `json:"migration"`
	SQLState          string `json:"sqlstate"`
	InstallerCode     int    `json:"installer_code"`
}

type SignedUpdateReport struct {
	UpdateReportPayload
	Signature string `json:"signature"`
}

// StoredUpdateReport is one received report.
type StoredUpdateReport struct {
	InstallationID         string
	ReceivedAt, FinishedAt time.Time
	Report                 UpdateReportPayload
}

func SignUpdateReport(p UpdateReportPayload, priv ed25519.PrivateKey) (SignedUpdateReport, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return SignedUpdateReport{}, err
	}
	return SignedUpdateReport{UpdateReportPayload: p, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, b))}, nil
}

var (
	reportIDPattern      = regexp.MustCompile(`^[0-9A-Za-z_-]{1,64}$`)
	reportVersionPattern = regexp.MustCompile(`^[0-9A-Za-z.+_-]{0,64}$`)
	reportNamePattern    = regexp.MustCompile(`^[a-z0-9_]{0,32}$`)
	reportMigration      = regexp.MustCompile(`^([0-9]{4}_[a-z0-9_]{1,100}\.sql)?$`)
	reportSQLState       = regexp.MustCompile(`^([0-9A-Z]{5})?$`)
	reportSteps          = []string{"", "verify", "backup", "install", "migrate", "check"}
	reportKinds          = []string{"ok", "not_started", "restored", "check", "help"}
	reportReasons        = []string{"", "disk_low", "backup_failed", "bundle_invalid", "license_denied",
		"service_stop_failed", "install_failed", "migration_failed", "not_healthy", "interrupted", "unknown"}
)

// badReportColumn names the first column outside its allowed values, "" when the report is fine.
// Every string is bounded so that raw error text cannot travel in one.
func badReportColumn(p UpdateReportPayload) string {
	optionalTime := func(s string) bool {
		if s == "" {
			return true
		}
		_, err := time.Parse(time.RFC3339, s)
		return err == nil
	}
	_, _, _, _, toOK := release.ParseSemver(p.ToVersion)
	for _, c := range []struct {
		name string
		ok   bool
	}{
		{"schema", p.Schema == updateReportSchema},
		{"report_id", reportIDPattern.MatchString(p.ReportID)},
		{"from_version", reportVersionPattern.MatchString(p.FromVersion)},
		{"to_version", toOK && reportVersionPattern.MatchString(p.ToVersion)},
		{"updater_version", reportVersionPattern.MatchString(p.UpdaterVersion)},
		{"os", reportNamePattern.MatchString(p.OS)},
		{"arch", reportNamePattern.MatchString(p.Arch)},
		{"source", p.Source == "server" || p.Source == "file"},
		{"started_at", optionalTime(p.StartedAt)},
		{"finished_at", optionalTime(p.FinishedAt)},
		{"step", slices.Contains(reportSteps, p.Step)},
		{"kind", slices.Contains(reportKinds, p.Kind)},
		{"reason_code", slices.Contains(reportReasons, p.ReasonCode)},
		{"disk_free_bytes", p.DiskFreeBytes >= 0},
		{"disk_need_bytes", p.DiskNeedBytes >= 0},
		{"db_size_bytes", p.DBSizeBytes >= 0},
		{"migration", reportMigration.MatchString(p.Migration)},
		{"sqlstate", reportSQLState.MatchString(p.SQLState)},
	} {
		if !c.ok {
			return c.name
		}
	}
	return ""
}

func handleUpdateReport(w http.ResponseWriter, r *http.Request, opts Options) {
	var req SignedUpdateReport
	// decodeJSON refuses unknown columns, which the signature alone would not.
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	id := ids.Normalize(req.InstanceID)
	if !ids.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "invalid_request", "valid instance_id is required")
		return
	}
	now := opts.now()
	inst, err := opts.Store.GetInstallation(r.Context(), id, now)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "installation not registered")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "failed to load installation")
		return
	}
	if err := verifyInstallationSignature(req.InstanceID, req.KeyFingerprint, req.Timestamp, req.UpdateReportPayload, req.Signature, inst.PublicKey, inst.KeyFingerprint, now); err != nil {
		writeError(w, http.StatusUnauthorized, "unauthenticated", err.Error())
		return
	}
	if column := badReportColumn(req.UpdateReportPayload); column != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid "+column)
		return
	}
	finished, err := time.Parse(time.RFC3339, req.FinishedAt)
	if err != nil {
		finished = now
	}
	if err := opts.Store.InsertUpdateReport(r.Context(), StoredUpdateReport{
		InstallationID: inst.ID, ReceivedAt: now.UTC(), FinishedAt: finished.UTC(), Report: req.UpdateReportPayload,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "error", "failed to store update report")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "report_id": req.ReportID})
}

// InsertUpdateReport keeps the first copy of a report; a resend changes nothing.
func (s *PGStore) InsertUpdateReport(ctx context.Context, r StoredUpdateReport) error {
	raw, err := json.Marshal(r.Report)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO license_update_report (installation_id, report_id, received_at, finished_at, report)
		VALUES ($1::uuid, $2, $3, $4, $5) ON CONFLICT (installation_id, report_id) DO NOTHING`,
		r.InstallationID, r.Report.ReportID, r.ReceivedAt, r.FinishedAt, raw)
	return err
}

// ListUpdateReports returns the report of the latest finished update of every installation.
func (s *PGStore) ListUpdateReports(ctx context.Context) ([]StoredUpdateReport, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT ON (installation_id) installation_id::text, received_at, finished_at, report
		FROM license_update_report ORDER BY installation_id, finished_at DESC, received_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredUpdateReport
	for rows.Next() {
		var r StoredUpdateReport
		var raw []byte
		if err := rows.Scan(&r.InstallationID, &r.ReceivedAt, &r.FinishedAt, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &r.Report); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (m *MemStore) InsertUpdateReport(_ context.Context, r StoredUpdateReport) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := r.InstallationID + "/" + r.Report.ReportID
	if _, ok := m.updateReports[key]; !ok {
		if m.updateReports == nil {
			m.updateReports = map[string]StoredUpdateReport{}
		}
		m.updateReports[key] = r
	}
	return nil
}

func (m *MemStore) ListUpdateReports(context.Context) ([]StoredUpdateReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	latest := map[string]StoredUpdateReport{}
	for _, r := range m.updateReports {
		if have, ok := latest[r.InstallationID]; !ok || r.FinishedAt.After(have.FinishedAt) {
			latest[r.InstallationID] = r
		}
	}
	out := make([]StoredUpdateReport, 0, len(latest))
	for _, r := range latest {
		out = append(out, r)
	}
	return out, nil
}
