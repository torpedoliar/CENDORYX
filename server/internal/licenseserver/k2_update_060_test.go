package licenseserver

// License Server 0.6.0 update contract: support contact, per-platform bundle, withdrawn
// release, update reports and the customer_update_failed problem.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

type env060 struct {
	h       *testHarness
	srv     *httptest.Server
	inst    identity.Identity
	custID  string
	ring    license.KeyRing
	relPriv ed25519.PrivateKey
	dataDir string
}

func newEnv060(t *testing.T) env060 {
	t.Helper()
	h := newTestHarness(t)
	relPub, relPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ring, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(relPub))
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	h.handler = NewHandler(Options{
		Store: h.store, Authority: h.authority, Box: h.box, DataDir: dataDir, ReleaseKeys: ring,
		SessionTTL: 8 * time.Hour, LoginPolicy: auth.DefaultLoginPolicy, LoginLimiter: ratelimit.New(50, 120),
		Now: func() time.Time { return h.now },
	})
	srv := httptest.NewServer(h.handler)
	t.Cleanup(srv.Close)
	owner := Operator{ID: "00000000-0000-0000-0000-0000000000aa", Email: h.ownerEmail}
	inst := seedA6Installation(t, h.store, h.authority, owner, "1a2b3c4d-0000-0000-0000-000000000060", h.now)
	got, err := h.store.GetInstallation(context.Background(), inst.ID, h.now)
	if err != nil {
		t.Fatal(err)
	}
	return env060{h: h, srv: srv, inst: inst, custID: got.CustomerID, ring: ring, relPriv: relPriv, dataDir: dataDir}
}

// releasesResponse050 is the releases answer exactly as an MDM 0.5.0 compiled it.
type releasesResponse050 struct {
	CurrentVersion   string                `json:"current_version"`
	MaintenanceUntil *time.Time            `json:"maintenance_until,omitempty"`
	Term             string                `json:"term,omitempty"`
	Edition          string                `json:"edition,omitempty"`
	Releases         []AvailableReleaseDTO `json:"releases"`
}

func (e env060) signedReleasesRequest(t *testing.T) SignedInstallationReleasesRequest {
	t.Helper()
	req, err := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID: e.inst.ID, KeyFingerprint: e.inst.Fingerprint, Product: release.ProductCendoryx,
		CurrentVersion: "0.5.0", Timestamp: e.h.now.UTC().Format(time.RFC3339),
	}, e.inst.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func TestSupportContactReachesReleaseAnswer(t *testing.T) {
	e := newEnv060(t)
	op := e.h.signIn(e.h.opEmail, e.h.opPass, e.h.opTOTP)
	releases := func() (string, InstallationReleasesResponse) {
		rec := e.h.do(http.MethodPost, "/v1/installations/releases", e.signedReleasesRequest(t), nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("releases = %d %s", rec.Code, rec.Body.String())
		}
		var out InstallationReleasesResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return rec.Body.String(), out
	}
	if raw, out := releases(); out.Support != nil || strings.Contains(raw, `"support"`) {
		t.Fatalf("no contact stored, got %s", raw)
	}

	patch := func(body map[string]any) int {
		return e.h.do(http.MethodPatch, "/v1/customers/"+e.custID, body, op).Code
	}
	if code := patch(map[string]any{"support_name": strings.Repeat("é", 101)}); code != http.StatusBadRequest {
		t.Fatalf("101 character name = %d", code)
	}
	if code := patch(map[string]any{"support_phone": strings.Repeat("1", 41)}); code != http.StatusBadRequest {
		t.Fatalf("41 character phone = %d", code)
	}
	if code := patch(map[string]any{"support_name": " Tim Bantuan ", "support_phone": "0800-000-000"}); code != http.StatusOK {
		t.Fatalf("patch = %d", code)
	}
	// A change that does not mention the contact keeps it.
	if code := patch(map[string]any{"notes": "catatan"}); code != http.StatusOK {
		t.Fatalf("patch notes = %d", code)
	}
	raw, out := releases()
	if out.Support == nil || out.Support.Name != "Tim Bantuan" || out.Support.Phone != "0800-000-000" {
		t.Fatalf("support = %s", raw)
	}
	var old releasesResponse050
	if err := json.Unmarshal([]byte(raw), &old); err != nil || old.CurrentVersion != "0.5.0" || old.Edition != "enterprise" {
		t.Fatalf("MDM 0.5.0 struct: %v %+v", err, old)
	}

	rec := e.h.do(http.MethodPost, "/v1/customers", map[string]any{"name": "Baru", "support_name": "Sari", "support_phone": "021"}, op)
	var c Customer
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &c) != nil || c.SupportName != "Sari" || c.SupportPhone != "021" {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}
}

// seedPlatformRelease publishes one release with Linux amd64, Linux arm64 and Windows packages.
func (e env060) seedPlatformRelease(t *testing.T, version string, files ...string) ReleaseRecord {
	t.Helper()
	specs := map[string]release.ArtifactSpec{
		"linux-amd64": {OS: "linux", Arch: "amd64", Variant: "online", Kind: "tar.gz"},
		"linux-arm64": {OS: "linux", Arch: "arm64", Variant: "online", Kind: "tar.gz"},
		"windows-x64": {OS: "windows", Arch: "amd64", Variant: "all-in-one", Kind: "msi"},
	}
	dir := filepath.Join(defaultReleasesDir(e.dataDir), release.ProductCendoryx, version)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	m := release.Manifest{
		FormatVersion: release.FormatVersion, Product: release.ProductCendoryx, Version: version,
		Channel: release.ChannelStable, ReleasedAt: e.h.now.UTC().Format(time.RFC3339),
	}
	for _, target := range files {
		payload := []byte("payload-" + target + strings.Repeat("A", 512))
		sum := sha256.Sum256(payload)
		a := specs[target]
		a.Filename, a.SizeBytes, a.SHA256 = target+".bin", int64(len(payload)), hex.EncodeToString(sum[:])
		m.Artifacts = append(m.Artifacts, a)
		if err := os.WriteFile(filepath.Join(dir, a.Filename), payload, 0o640); err != nil {
			t.Fatal(err)
		}
	}
	signed, err := release.SignManifest(m, "r1", e.relPriv)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(signed)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o640); err != nil {
		t.Fatal(err)
	}
	rec, err := e.h.store.CreateRelease(context.Background(), ReleaseRecord{
		Product: m.Product, Version: version, Channel: m.Channel, ReleasedAt: e.h.now, SignerKeyID: "r1",
		Verified: true, Manifest: raw, Artifacts: m.Artifacts, StorageRelDir: m.Product + "/" + version,
	}, "operator", "", "", e.h.now)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

// bundleFiles verifies a bundle the way the MDM does and returns its file names.
func (e env060) bundleFiles(t *testing.T, data []byte) []string {
	t.Helper()
	if _, err := release.VerifyAndExtractBundle(bytes.NewReader(data), int64(len(data)), "bundle.tar.gz", t.TempDir(), e.ring); err != nil {
		t.Fatalf("bundle does not verify: %v", err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tr := tar.NewReader(gz); ; {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Name != "manifest.json" {
			names = append(names, hdr.Name)
		}
	}
	slices.Sort(names)
	return names
}

func TestBundleDownloadCarriesOnlyTheAskedPlatform(t *testing.T) {
	e := newEnv060(t)
	all := []string{"linux-amd64.bin", "linux-arm64.bin", "windows-x64.bin"}
	full := e.seedPlatformRelease(t, "0.6.0", "linux-amd64", "linux-arm64", "windows-x64")
	linuxOnly := e.seedPlatformRelease(t, "0.6.1", "linux-amd64")

	get := func(id, query string) []string {
		rec := e.h.do(http.MethodPost, "/v1/installations/releases/"+id+"/download"+query, e.signedReleasesRequest(t), nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("download%s = %d %s", query, rec.Code, rec.Body.String())
		}
		return e.bundleFiles(t, rec.Body.Bytes())
	}
	for _, target := range []string{"linux-amd64", "linux-arm64", "windows-x64"} {
		if got := get(full.ID, "?target="+target); !slices.Equal(got, []string{target + ".bin"}) {
			t.Fatalf("target %s = %v", target, got)
		}
	}
	// An MDM 0.5.0 asks without a target; docker and unknown values are not for installations.
	for _, query := range []string{"", "?target=docker-amd64", "?target=plan9"} {
		if got := get(full.ID, query); !slices.Equal(got, all) {
			t.Fatalf("download%s = %v", query, got)
		}
	}
	// A release with nothing for the platform is served whole, as before.
	if got := get(linuxOnly.ID, "?target=windows-x64"); !slices.Equal(got, []string{"linux-amd64.bin"}) {
		t.Fatalf("missing platform = %v", got)
	}

	// The client of this repo names its own platform.
	dst := filepath.Join(t.TempDir(), "b.tar.gz")
	if err := DownloadReleaseBundle(context.Background(), e.srv.URL, e.inst, full.ID, "0.5.0", dst, e.h.now); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	want := all
	if target := bundleTarget(runtime.GOOS, runtime.GOARCH); target != "" {
		want = []string{target + ".bin"}
	}
	if got := e.bundleFiles(t, data); !slices.Equal(got, want) {
		t.Fatalf("client download = %v, want %v", got, want)
	}
}

func TestBundleTargetForHost(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"linux", "amd64"}: "linux-amd64", {"linux", "arm64"}: "linux-arm64",
		{"windows", "amd64"}: "windows-x64", {"darwin", "arm64"}: "", {"windows", "arm64"}: "",
	} {
		if got := bundleTarget(in[0], in[1]); got != want {
			t.Errorf("bundleTarget(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestWithdrawnReleaseIsRecognizable(t *testing.T) {
	e := newEnv060(t)
	rec := e.seedPlatformRelease(t, "0.6.0", "linux-amd64")
	if _, err := e.h.store.YankRelease(context.Background(), rec.ID, "rusak", "owner", e.h.now); err != nil {
		t.Fatal(err)
	}
	err := DownloadReleaseBundle(context.Background(), e.srv.URL, e.inst, rec.ID, "0.5.0", filepath.Join(t.TempDir(), "b"), e.h.now)
	if !errors.Is(err, ErrReleaseYanked) || err.Error() != "release has been yanked" {
		t.Fatalf("err = %v", err)
	}
	other := DownloadReleaseBundle(context.Background(), e.srv.URL, e.inst, "00000000-0000-0000-0000-000000000000", "0.5.0", filepath.Join(t.TempDir(), "b"), e.h.now)
	if other == nil || errors.Is(other, ErrReleaseYanked) {
		t.Fatalf("unknown release = %v", other)
	}
}

func restoredReport() UpdateReportPayload {
	return UpdateReportPayload{
		ReportID: "run-1", FromVersion: "0.5.0", ToVersion: "0.6.0", UpdaterVersion: "0.6.0",
		OS: "windows", Arch: "amd64", Source: "server",
		StartedAt: "2026-11-23T09:00:00Z", FinishedAt: "2026-11-23T09:10:00Z",
		Step: "migrate", Kind: "restored", ReasonCode: "migration_failed",
		MigrationsApplied: true, DBRestored: true, Recovered: true,
		DiskFreeBytes: 10, DiskNeedBytes: 5, DBSizeBytes: 3,
		Migration: "0073_update_approval.sql", SQLState: "42P07", InstallerCode: 1603,
	}
}

func TestUpdateReportsAreStrictAndStoredOnce(t *testing.T) {
	e := newEnv060(t)
	ctx := context.Background()
	stored := func() int { return len(e.h.store.updateReports) }
	for i := range 2 {
		if err := SendUpdateReport(ctx, e.srv.URL, e.inst, restoredReport(), e.h.now); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if stored() != 1 {
		t.Fatalf("the same report twice = %d rows", stored())
	}

	// signed returns the request body for one report, changed by edit after or before signing.
	signed := func(key ed25519.PrivateKey, edit func(*UpdateReportPayload)) map[string]any {
		p := restoredReport()
		p.Schema, p.ReportID = updateReportSchema, "run-2"
		p.InstanceID, p.KeyFingerprint = e.inst.ID, e.inst.Fingerprint
		p.Timestamp = e.h.now.UTC().Format(time.RFC3339)
		if edit != nil {
			edit(&p)
		}
		req, err := SignUpdateReport(p, key)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(req)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	post := func(body map[string]any) int {
		return e.h.do(http.MethodPost, "/v1/installations/update-reports", body, nil).Code
	}

	extra := signed(e.inst.PrivateKey, nil)
	extra["company"] = "PT Contoh"
	if code := post(extra); code != http.StatusBadRequest {
		t.Fatalf("unknown column = %d", code)
	}
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	if code := post(signed(otherKey, nil)); code != http.StatusUnauthorized {
		t.Fatalf("wrong signature = %d", code)
	}
	changed := signed(e.inst.PrivateKey, nil)
	changed["to_version"] = "9.9.9"
	if code := post(changed); code != http.StatusUnauthorized {
		t.Fatalf("changed after signing = %d", code)
	}
	for name, edit := range map[string]func(*UpdateReportPayload){
		"schema":      func(p *UpdateReportPayload) { p.Schema = 2 },
		"report_id":   func(p *UpdateReportPayload) { p.ReportID = "" },
		"to_version":  func(p *UpdateReportPayload) { p.ToVersion = "terbaru" },
		"from":        func(p *UpdateReportPayload) { p.FromVersion = "open C:\\x: denied" },
		"os":          func(p *UpdateReportPayload) { p.OS = "Windows 11 Pro" },
		"source":      func(p *UpdateReportPayload) { p.Source = "usb" },
		"started_at":  func(p *UpdateReportPayload) { p.StartedAt = "kemarin" },
		"step":        func(p *UpdateReportPayload) { p.Step = "reboot" },
		"kind":        func(p *UpdateReportPayload) { p.Kind = "failed" },
		"reason_code": func(p *UpdateReportPayload) { p.ReasonCode = "disk penuh di D:" },
		"migration":   func(p *UpdateReportPayload) { p.Migration = "DROP TABLE x" },
		"sqlstate":    func(p *UpdateReportPayload) { p.SQLState = "oops!" },
		"bytes":       func(p *UpdateReportPayload) { p.DiskFreeBytes = -1 },
	} {
		if code := post(signed(e.inst.PrivateKey, edit)); code != http.StatusBadRequest {
			t.Errorf("bad %s = %d", name, code)
		}
	}
	if stored() != 1 {
		t.Fatalf("a refused report was stored: %d rows", stored())
	}
}

func TestUpdateReportCountsAsSentOnlyOnAMatchingAnswer(t *testing.T) {
	e := newEnv060(t)
	for name, answer := range map[string]struct {
		code int
		body string
	}{
		"LS 0.5.0":     {http.StatusNotFound, "404 page not found"},
		"HTML page":    {http.StatusOK, "<!doctype html><title>x</title>"},
		"other report": {http.StatusOK, `{"status":"ok","report_id":"run-9"}`},
		"not ok":       {http.StatusOK, `{"status":"error","report_id":"run-1"}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(answer.code)
			_, _ = io.WriteString(w, answer.body)
		}))
		if err := SendUpdateReport(context.Background(), srv.URL, e.inst, restoredReport(), e.h.now); err == nil {
			t.Errorf("%s counted as sent", name)
		}
		srv.Close()
	}
}

func TestCustomerUpdateFailedFollowsReportsAndCheckIns(t *testing.T) {
	now := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	at := now.Add(-time.Hour)
	inst := Installation{ID: "i1", CustomerID: "c1", CustomerName: "Acme", CustomerActive: true, ServerVersion: "0.5.0"}
	report := StoredUpdateReport{InstallationID: "i1", ReceivedAt: at, FinishedAt: at, Report: restoredReport()}
	find := func(i Installation, reports ...StoredUpdateReport) *problem {
		for _, p := range buildProblems(now, problemInput{Installations: []Installation{i}, UpdateReports: reports}) {
			if p.Kind == problemCustomerUpdateFailed {
				return &p
			}
		}
		return nil
	}
	if p := find(inst, report); p == nil || p.Severity != severityWarning || !p.Since.Equal(at) {
		t.Fatalf("restored = %+v", p)
	}
	unsure := report
	unsure.Report.Kind = "check"
	if p := find(inst, unsure); p == nil || p.Severity != severityCritical {
		t.Fatalf("check = %+v", p)
	}
	ok := report
	ok.Report.Kind = "ok"
	if p := find(inst, ok); p != nil {
		t.Fatalf("succeeded report = %+v", p)
	}
	for _, version := range []string{"0.6.0", "0.6.1"} {
		done := inst
		done.ServerVersion = version
		if p := find(done, report); p != nil {
			t.Fatalf("server already on %s = %+v", version, p)
		}
	}
	// An MDM 0.5.0 sends no report; its check-in says the same.
	old := inst
	old.LastUpdateStatus, old.LastUpdateVersion, old.LastUpdateAt = "rolled_back", "0.5.1", &at
	if p := find(old); p == nil || !p.Since.Equal(at) {
		t.Fatalf("check-in fallback = %+v", p)
	}
	old.LastUpdateStatus = "succeeded"
	if p := find(old); p != nil {
		t.Fatalf("succeeded check-in = %+v", p)
	}
	if k := problemKinds[problemCustomerUpdateFailed]; k.Category != "installation" || k.Owner {
		t.Fatalf("kind = %+v", k)
	}
}

func TestSentReportShowsInNotifications(t *testing.T) {
	e := newEnv060(t)
	if err := SendUpdateReport(context.Background(), e.srv.URL, e.inst, restoredReport(), e.h.now); err != nil {
		t.Fatal(err)
	}
	viewer := e.h.signIn(e.h.viewerEmail, e.h.viewerPass, e.h.viewerTOTP)
	rec := e.h.do(http.MethodGet, "/v1/notifications", nil, viewer)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"type":"customer_update_failed"`) {
		t.Fatalf("notifications = %d %s", rec.Code, rec.Body.String())
	}
}

func TestUISearchFindsInstallCode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	appJS := readEmbeddedFile(t, "ui/app.js")
	script := `
const assert = require('assert');
const state = { operator: { role: 'viewer' }, customers: [{ id: 'c1', name: 'Acme' }], installations: [{ id: '1a2b3c4d-0000-0000-0000-000000000060', customer_id: 'c1', name: 'Pabrik' }] };
const canIssue = () => false, instLabel = (name) => name, licCode = (id) => id, navigate = () => {}, openServer = () => {}, openGlobalLicenseDetail = () => {};
const MENU_INDEX = [];
` + uiSlice(t, appJS, "  function installCode(", "  function closeSearch()") + `
for (const q of ['CDX-1A2B-3C4D', 'cdx-1a2b-3c4d', 'CDX-1A2B']) {
  assert.deepStrictEqual(searchHits(q).map((h) => h.kind), ['Server'], q);
}
assert.strictEqual(searchHits('CDX-FFFF-0000').length, 0);
console.log('search-ok');
`
	cmd := exec.Command(node)
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "search-ok") {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

func TestHomeListsFailedCustomerUpdate(t *testing.T) {
	e := newEnv060(t)
	if err := SendUpdateReport(context.Background(), e.srv.URL, e.inst, restoredReport(), e.h.now); err != nil {
		t.Fatal(err)
	}
	viewer := e.h.signIn(e.h.viewerEmail, e.h.viewerPass, e.h.viewerTOTP)
	rec := e.h.do(http.MethodGet, "/v1/overview", nil, viewer)
	var o Overview
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &o) != nil {
		t.Fatalf("overview = %d %s", rec.Code, rec.Body.String())
	}
	for _, a := range o.Attention {
		if a.Kind == problemCustomerUpdateFailed && a.Severity == "warn" && a.InstallationID == e.inst.ID {
			return
		}
	}
	t.Fatalf("attention = %+v", o.Attention)
}

func TestUIHomeRowForFailedCustomerUpdate(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	appJS := readEmbeddedFile(t, "ui/app.js")
	script := `
const assert = require('assert');
const state = { customers: [{ id: 'c1', name: 'Acme', active: true }], installations: [{ id: 'i1', customer_id: 'c1', name: 'Pabrik' }] };
const canIssue = () => false, instLabel = (name) => name, instExpired = () => false, fmtDay = String, BLOCKED = '';
const navigate = () => {}, openServer = () => {}, openWizard = () => {}, openKoneksi = () => {};
` + uiSlice(t, appJS, "  function attentionRows(ov) {", "  // Several of one kind become one row") + `
const got = attentionRows({ attention_total: 1, attention: [{ kind: 'customer_update_failed', severity: 'warn', customer_id: 'c1', customer_name: 'Acme', installation_id: 'i1', installation_name: 'Pabrik' }] }).list;
assert.deepStrictEqual(got.map((r) => [r.kind, r.tone, r.title, r.why, r.label]), [['customer_update_failed', 'warn', 'Pembaruan server Acme gagal', 'Pabrik: server belum memakai versi baru. Hubungi pelanggan.', 'Periksa server']]);
console.log('row-ok');
`
	cmd := exec.Command(node)
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "row-ok") {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

func TestSupportAndReportsPGStore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	authMgr, err := LoadOrInitAuthority(ctx, st, testBox(t), now)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := st.CreateOperator(ctx, OperatorCreate{Email: "owner@vendor.example", DisplayName: "Owner", Role: RoleOwner, PasswordHash: "x"}, now)
	if err != nil {
		t.Fatal(err)
	}

	name, phone := " Tim Bantuan ", "0800-000-000"
	c, err := st.CreateCustomer(ctx, CustomerInput{Name: "Acme", SupportName: &name, SupportPhone: &phone}, owner.ID, owner.Email, now)
	if err != nil || c.SupportName != "Tim Bantuan" || c.SupportPhone != phone {
		t.Fatalf("create = %+v %v", c, err)
	}
	if c, err = st.UpdateCustomer(ctx, c.ID, CustomerInput{Notes: "n"}, owner.ID, owner.Email, now); err != nil || c.SupportName != "Tim Bantuan" || c.SupportPhone != phone {
		t.Fatalf("update without contact = %+v %v", c, err)
	}
	empty := ""
	if _, err = st.UpdateCustomer(ctx, c.ID, CustomerInput{SupportPhone: &empty}, owner.ID, owner.Email, now); err != nil {
		t.Fatal(err)
	}
	if c, err = st.GetCustomer(ctx, c.ID); err != nil || c.SupportName != "Tim Bantuan" || c.SupportPhone != "" {
		t.Fatalf("get = %+v %v", c, err)
	}
	list, err := st.ListCustomers(ctx)
	if err != nil || len(list) != 1 || list[0].SupportName != "Tim Bantuan" {
		t.Fatalf("list = %+v %v", list, err)
	}

	inst := seedA6Installation(t, st, authMgr, owner, "1a2b3c4d-0000-0000-0000-000000000061", now)
	first := StoredUpdateReport{InstallationID: inst.ID, ReceivedAt: now, FinishedAt: now, Report: restoredReport()}
	later := first
	later.Report.ReportID, later.Report.Kind, later.FinishedAt = "run-2", "ok", now.Add(time.Minute)
	resent := first
	resent.Report.Kind = "help"
	for _, r := range []StoredUpdateReport{first, later, resent} {
		if err := st.InsertUpdateReport(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	var rows int
	var kept string
	if err := pool.QueryRow(ctx, `SELECT count(*), min(report->>'kind') FILTER (WHERE report_id = 'run-1') FROM license_update_report`).Scan(&rows, &kept); err != nil || rows != 2 || kept != "restored" {
		t.Fatalf("rows = %d, first copy = %q, %v", rows, kept, err)
	}
	latest, err := st.ListUpdateReports(ctx)
	if err != nil || len(latest) != 1 || latest[0].InstallationID != inst.ID || latest[0].Report != later.Report || !latest[0].FinishedAt.Equal(later.FinishedAt) {
		t.Fatalf("latest = %+v %v", latest, err)
	}
}
