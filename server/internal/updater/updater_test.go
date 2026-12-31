package updater_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/cendoryx/cendoryx/server/internal/apkinfo"
	"github.com/cendoryx/cendoryx/server/internal/apkinfo/apkinfotest"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
	"github.com/cendoryx/cendoryx/server/internal/updater"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Test binary source compiled once into temp binaries to simulate real v0.1.0, v0.2.0,
// and broken v0.2.0-bad server processes listening on /readyz and /v1/version.
const dummyTargetSrc = `package main
import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
)
var version = "0.1.0"
var failReady = "0"
func main() {
	addr := flag.String("listen", "127.0.0.1:18991", "")
	flag.Parse()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if failReady == "1" {
			http.Error(w, "unhealthy", http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprint(w, "{\"status\":\"ready\"}")
	})
	mux.HandleFunc("GET /v1/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "{\"version\":%q}", version)
	})
	srv := &http.Server{Addr: *addr, Handler: mux}
	go func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
		<-ch
		_ = srv.Close()
	}()
	_ = srv.ListenAndServe()
}
`

func buildDummyTarget(t *testing.T, outPath, ver string, failReady bool) {
	t.Helper()
	srcDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte("module dummy\ngo 1.24\n"), 0o600)
	_ = os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(dummyTargetSrc), 0o600)
	fr := "0"
	if failReady {
		fr = "1"
	}
	cmd := exec.Command("go", "build", "-buildvcs=false",
		"-ldflags", fmt.Sprintf("-X main.version=%s -X main.failReady=%s", ver, fr),
		"-o", outPath, ".")
	cmd.Dir = srcDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build dummy target %s: %v\n%s", ver, err, string(out))
	}
}

type processController struct {
	mu      sync.Mutex
	binPath string
	addr    string
	cmd     *exec.Cmd
}

func (p *processController) Start(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd != nil && p.cmd.Process != nil {
		return nil
	}
	cmd := exec.Command(p.binPath, "-listen", p.addr)
	if err := cmd.Start(); err != nil {
		return err
	}
	p.cmd = cmd
	return nil
}

func (p *processController) Stop(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	_ = p.cmd.Process.Kill()
	_, _ = p.cmd.Process.Wait()
	p.cmd = nil
	return nil
}

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func buildReleaseBundle(t *testing.T, priv ed25519.PrivateKey, product, ver string, extraFiles map[string][]byte, apkBytes []byte) []byte {
	t.Helper()
	var innerBuf bytes.Buffer
	gzw := gzip.NewWriter(&innerBuf)
	tw := tar.NewWriter(gzw)
	for name, content := range extraFiles {
		_ = tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(content)), Mode: 0o755})
		_, _ = tw.Write(content)
	}
	_ = tw.Close()
	_ = gzw.Close()

	innerName := fmt.Sprintf("%s-%s-%s-%s-online.tar.gz", product, ver, runtime.GOOS, runtime.GOARCH)
	innerSum := sha256.Sum256(innerBuf.Bytes())
	artifacts := []release.ArtifactSpec{{
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		Variant:   "online",
		Kind:      "tar.gz",
		Filename:  innerName,
		SizeBytes: int64(innerBuf.Len()),
		SHA256:    hex.EncodeToString(innerSum[:]),
	}}

	var androidMeta *release.AndroidMeta
	var apkFilename string
	if len(apkBytes) > 0 {
		info, err := apkinfo.Parse(bytes.NewReader(apkBytes), int64(len(apkBytes)))
		if err != nil {
			t.Fatal(err)
		}
		apkFilename = fmt.Sprintf("cendoryx-agent-%s.apk", ver)
		apkSum := sha256.Sum256(apkBytes)
		artifacts = append(artifacts, release.ArtifactSpec{
			OS:        "android",
			Arch:      "universal",
			Variant:   "release",
			Kind:      "apk",
			Filename:  apkFilename,
			SizeBytes: int64(len(apkBytes)),
			SHA256:    hex.EncodeToString(apkSum[:]),
		})
		androidMeta = &release.AndroidMeta{
			Package:           info.Package,
			VersionCode:       info.VersionCode,
			VersionName:       info.VersionName,
			SignatureChecksum: info.SignatureChecksum(),
		}
	}

	m := release.Manifest{
		FormatVersion:  release.FormatVersion,
		Product:        product,
		Version:        ver,
		Channel:        release.ChannelPilot,
		MinFromVersion: "0.1.0",
		ReleasedAt:     "2026-11-23T15:00:00Z",
		Notes:          "Test release " + ver,
		Android:        androidMeta,
		Artifacts:      artifacts,
	}
	signed, err := release.SignManifest(m, "r1", priv)
	if err != nil {
		t.Fatal(err)
	}
	manJSON, _ := json.Marshal(signed)

	var bundleBuf bytes.Buffer
	zw := zip.NewWriter(&bundleBuf)
	f1, _ := zw.Create("manifest.json")
	_, _ = f1.Write(manJSON)
	f2, _ := zw.Create(innerName)
	_, _ = f2.Write(innerBuf.Bytes())
	if len(apkBytes) > 0 {
		f3, _ := zw.Create(apkFilename)
		_, _ = f3.Write(apkBytes)
	}
	_ = zw.Close()
	return bundleBuf.Bytes()
}

func TestUpdaterUpgradeRollbackAndAuth(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Rollback drops and recreates schemas; never point it at another test's database.
	pgURL, pool := testpg.CentralDB(t, ctx, false)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}

	tmpBase := ""
	if runtime.GOOS == "windows" {
		if st, serr := os.Stat(`E:\gotmp-k2`); serr == nil && st.IsDir() {
			tmpBase = `E:\gotmp-k2`
		}
	}
	tmpRoot, err := os.MkdirTemp(tmpBase, "t16-upd-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpRoot) })
	binDir := filepath.Join(tmpRoot, "bin")
	dataDir := filepath.Join(tmpRoot, "data")
	migDir := filepath.Join(tmpRoot, "migrations")
	apkDir := filepath.Join(tmpRoot, "apks")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(dataDir, 0o755)
	_ = os.MkdirAll(migDir, 0o755)
	_ = os.MkdirAll(apkDir, 0o755)

	// Build real v0.1.0, v0.2.0, and broken v0.2.0-bad binaries.
	targetExe := filepath.Join(binDir, exeName("cendoryx-license-server"))
	v010Bin := filepath.Join(tmpRoot, exeName("v010"))
	v020Bin := filepath.Join(tmpRoot, exeName("v020"))
	v020BadBin := filepath.Join(tmpRoot, exeName("v020bad"))
	buildDummyTarget(t, v010Bin, "0.1.0", false)
	buildDummyTarget(t, v020Bin, "0.2.0", false)
	buildDummyTarget(t, v020BadBin, "0.2.0", true)

	raw010, _ := os.ReadFile(v010Bin)
	raw020, _ := os.ReadFile(v020Bin)
	rawBad, _ := os.ReadFile(v020BadBin)
	_ = os.WriteFile(targetExe, raw010, 0o755)

	// Seed baseline SQL table in migrations-central style for this updater DB.
	mig1 := []byte("CREATE TABLE IF NOT EXISTS updater_probe (k text PRIMARY KEY, v text NOT NULL);\nINSERT INTO updater_probe (k, v) VALUES ('baseline', 'v010') ON CONFLICT DO NOTHING;\n")
	_ = os.WriteFile(filepath.Join(migDir, "0001_base.sql"), mig1, 0o644)

	addr := "127.0.0.1:18993"
	ctrl := &processController{binPath: targetExe, addr: addr}
	if err := ctrl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ctrl.Stop(context.Background()) }()

	// Wait for v0.1.0 /readyz
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/readyz")
		if err == nil && resp.StatusCode == 200 {
			_ = resp.Body.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	pgBinDir := os.Getenv("CENDORYX_TEST_PG_BIN")
	cfg := updater.Config{
		Product:       release.ProductLicenseServer,
		ListenAddr:    "127.0.0.1:18994",
		AuthToken:     "test-updater-secret-token-123456",
		DataDir:       dataDir,
		BinDir:        binDir,
		MigrationsDir: migDir,
		DatabaseURL:   pgURL,
		PgBinDir:      pgBinDir,
		ReadyURL:      "http://" + addr + "/readyz",
		VersionURL:    "http://" + addr + "/v1/version",
		Mode:          "native",
		HealthTimeout: 3 * time.Second,
	}
	eng := updater.NewEngine(cfg, kr, ctrl)
	h := updater.NewHTTPHandler(eng, cfg.AuthToken)

	// 1. Auth required on local HTTP channel
	reqUnauth := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	recUnauth := httptest.NewRecorder()
	h.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /v1/health = %d, want 401", recUnauth.Code)
	}

	reqAuth := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	reqAuth.Header.Set("Authorization", "Bearer "+cfg.AuthToken)
	recAuth := httptest.NewRecorder()
	h.ServeHTTP(recAuth, reqAuth)
	if recAuth.Code != http.StatusOK {
		t.Fatalf("authenticated /v1/health = %d %s", recAuth.Code, recAuth.Body.String())
	}

	// 2. Fake / corrupted bundle rejected BEFORE touching service or DB
	_, err = eng.ApplyBundle(ctx, bytes.NewReader([]byte("not a bundle")), 12, "fake.zip", "manual", "0.1.0", nil)
	if err == nil {
		t.Fatal("expected fake bundle to fail")
	}

	// 3. Failed SQL migration triggers automatic rollback (binary + DB restored)
	badMigBundle := buildReleaseBundle(t, priv, release.ProductLicenseServer, "0.2.0", map[string][]byte{
		exeName("cendoryx-license-server"):   raw020,
		"migrations-central/0001_base.sql":   mig1,
		"migrations-central/0099_broken.sql": []byte("CREATE TABLE broken_temp(x int); SELECT * FROM non_existent_table_xyz;"),
	}, nil)
	runBadMig, err := eng.ApplyBundle(ctx, bytes.NewReader(badMigBundle), int64(len(badMigBundle)), "badmig.zip", "manual", "0.1.0", nil)
	if err == nil || runBadMig.Status != "rolled_back" || !runBadMig.DBRestored {
		t.Fatalf("failed migration run = %+v, err=%v (want rolled_back with DBRestored)", runBadMig, err)
	}
	// The report may carry the migration and its SQLSTATE, read from real psql output.
	if d := runBadMig.Detail; runBadMig.ReasonCode != "migration_failed" || !runBadMig.Recovered || d == nil || d.Migration != "0099_broken.sql" || d.SQLState != "42P01" {
		t.Fatalf("failed migration facts = %+v %+v", runBadMig, d)
	}
	// Verify v0.1.0 is alive again and broken_temp table was rolled back!
	respVer, err := http.Get("http://" + addr + "/v1/version")
	if err != nil {
		t.Fatalf("version after migration rollback: %v", err)
	}
	var vBody struct {
		Version string `json:"version"`
	}
	_ = json.NewDecoder(respVer.Body).Decode(&vBody)
	_ = respVer.Body.Close()
	if vBody.Version != "0.1.0" {
		t.Fatalf("version after migration rollback = %q, want 0.1.0", vBody.Version)
	}
	var existsBroken *string
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.broken_temp')::text`).Scan(&existsBroken); err != nil {
		t.Fatalf("check rolled-back table: %v", err)
	}
	if existsBroken != nil {
		t.Fatalf("broken_temp table survived DB rollback: %v", *existsBroken)
	}

	// 4. Failed /readyz healthcheck triggers automatic rollback (binary + DB restored)
	badHealthBundle := buildReleaseBundle(t, priv, release.ProductLicenseServer, "0.2.0", map[string][]byte{
		exeName("cendoryx-license-server"):    rawBad,
		"migrations-central/0001_base.sql":    mig1,
		"migrations-central/0098_add_col.sql": []byte("ALTER TABLE updater_probe ADD COLUMN IF NOT EXISTS note text DEFAULT 'hi';"),
	}, nil)
	runBadHealth, err := eng.ApplyBundle(ctx, bytes.NewReader(badHealthBundle), int64(len(badHealthBundle)), "badhealth.zip", "manual", "0.1.0", nil)
	if err == nil || runBadHealth.Status != "rolled_back" || !runBadHealth.DBRestored {
		t.Fatalf("failed healthcheck run = %+v, err=%v (want rolled_back with DBRestored)", runBadHealth, err)
	}
	respVer2, err := http.Get("http://" + addr + "/v1/version")
	if err != nil {
		t.Fatalf("version after healthcheck rollback: %v", err)
	}
	_ = json.NewDecoder(respVer2.Body).Decode(&vBody)
	_ = respVer2.Body.Close()
	if vBody.Version != "0.1.0" {
		t.Fatalf("version after healthcheck rollback = %q, want 0.1.0", vBody.Version)
	}

	// 5. Good upgrade v0.1.0 -> v0.2.0 succeeds, saves .old binary, applies migration, /readyz & /v1/version = 0.2.0
	goodBundle := buildReleaseBundle(t, priv, release.ProductLicenseServer, "0.2.0", map[string][]byte{
		exeName("cendoryx-license-server"): raw020,
		"migrations-central/0001_base.sql": mig1,
		"migrations-central/0097_good.sql": []byte("CREATE TABLE IF NOT EXISTS updater_good_ok (id int PRIMARY KEY);"),
	}, nil)
	runOK, err := eng.ApplyBundle(ctx, bytes.NewReader(goodBundle), int64(len(goodBundle)), "good.zip", "manual", "0.1.0", nil)
	if err != nil || runOK.Status != "succeeded" {
		t.Fatalf("good upgrade = %+v, err=%v", runOK, err)
	}
	if _, err := os.Stat(targetExe + ".old"); err != nil {
		t.Fatalf("expected backup binary %s.old: %v", targetExe, err)
	}
	respVer3, err := http.Get("http://" + addr + "/v1/version")
	if err != nil {
		t.Fatalf("version after good upgrade: %v", err)
	}
	_ = json.NewDecoder(respVer3.Body).Decode(&vBody)
	_ = respVer3.Body.Close()
	if vBody.Version != "0.2.0" {
		t.Fatalf("version after upgrade = %q, want 0.2.0", vBody.Version)
	}
}

type composeUpCall struct {
	composeFile string
	envFile     string
	noDeps      bool
	services    []string
}

type fakeDocker struct {
	mu          sync.Mutex
	pulled      []string
	loaded      []string
	tagged      map[string]string
	digests     map[string]string
	imageIDs    map[string]string
	loadOutputs map[string]string
	upCalls     []composeUpCall
	waitCalls   []string
	detached    [][]string
	failUpOn    string
	failWait    bool
	onComposeUp func(composeUpCall)

	composeImages      map[string]string
	composeImagesErr   error
	composeImagesCalls int
}

func (f *fakeDocker) Pull(_ context.Context, imageRef string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pulled = append(f.pulled, imageRef)
	return nil
}

func (f *fakeDocker) ImageDigest(_ context.Context, imageRef string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d, ok := f.digests[imageRef]; ok {
		return d, nil
	}
	return "", fmt.Errorf("no digest for %s", imageRef)
}

func (f *fakeDocker) Load(_ context.Context, tarGzPath string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loaded = append(f.loaded, tarGzPath)
	base := filepath.Base(tarGzPath)
	if out, ok := f.loadOutputs[base]; ok {
		return out, nil
	}
	return base, nil
}

func (f *fakeDocker) ImageID(_ context.Context, refOrID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := f.imageIDs[refOrID]; ok {
		return id, nil
	}
	return "", fmt.Errorf("no image id for %s", refOrID)
}

func (f *fakeDocker) Tag(_ context.Context, src, dst string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tagged == nil {
		f.tagged = map[string]string{}
	}
	f.tagged[dst] = src
	return nil
}

func (f *fakeDocker) ComposeUp(_ context.Context, composeFile, envFile string, noDeps bool, services ...string) error {
	f.mu.Lock()
	call := composeUpCall{
		composeFile: composeFile,
		envFile:     envFile,
		noDeps:      noDeps,
		services:    append([]string(nil), services...),
	}
	f.upCalls = append(f.upCalls, call)
	cb := f.onComposeUp
	failOn := f.failUpOn
	f.mu.Unlock()
	for _, s := range services {
		if failOn != "" && s == failOn {
			return fmt.Errorf("compose failed for %s", s)
		}
	}
	if cb != nil {
		cb(call)
	}
	return nil
}

func (f *fakeDocker) ComposeWait(_ context.Context, _ string, _ string, service string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.waitCalls = append(f.waitCalls, service)
	if f.failWait {
		return fmt.Errorf("service %s exited with code 1", service)
	}
	return nil
}

func (f *fakeDocker) ComposeImages(_ context.Context, _, _ string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.composeImagesCalls++
	if f.composeImagesErr != nil {
		return nil, f.composeImagesErr
	}
	return f.composeImages, nil
}

func (f *fakeDocker) RunDetached(_ context.Context, args ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.detached = append(f.detached, append([]string(nil), args...))
	return nil
}

func TestUpdaterDockerDigestPullAndAgentPilotPublish(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}

	variants := []string{"api", "web", "migrate"}
	digests := map[string]string{}
	refs := map[string]string{}
	var artifacts []release.ArtifactSpec
	for i, v := range variants {
		sumHex := strings.Repeat(fmt.Sprintf("%x", i+1), 64)
		dgst := "sha256:" + sumHex
		ref := fmt.Sprintf("ghcr.io/cendoryx/cendoryx-%s@%s", v, dgst)
		refs[v] = ref
		digests[ref] = dgst
		artifacts = append(artifacts, release.ArtifactSpec{
			OS: "linux", Arch: "multi", Variant: v, Kind: "docker",
			Filename: ref, Digest: dgst, SHA256: sumHex,
		})
	}
	mDocker := release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductCendoryx,
		Version:       "0.2.0",
		Channel:       release.ChannelStable,
		ReleasedAt:    "2026-11-23T15:00:00Z",
		Artifacts:     artifacts,
	}
	signed, err := release.SignManifest(mDocker, "r1", priv)
	if err != nil {
		t.Fatal(err)
	}
	manBytes, _ := json.Marshal(signed)
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	f1, _ := zw.Create("manifest.json")
	_, _ = f1.Write(manBytes)
	_ = zw.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			_, _ = w.Write([]byte(`{"status":"ready"}`))
			return
		}
		_, _ = w.Write([]byte(`{"version":"0.2.0"}`))
	}))
	defer srv.Close()

	tmpDir := t.TempDir()
	envPath := filepath.Join(tmpDir, ".env")
	_ = os.WriteFile(envPath, []byte("CENDORYX_API_IMAGE=old-api\nCENDORYX_WEB_IMAGE=old-web\nCENDORYX_MIGRATE_IMAGE=old-migrate\n"), 0o600)

	fd := &fakeDocker{digests: digests}
	cfg := updater.Config{
		Product:        release.ProductCendoryx,
		ListenAddr:     "0.0.0.0:18995",
		AuthToken:      "docker-updater-token-123456",
		DataDir:        tmpDir,
		ReadyURL:       srv.URL + "/readyz",
		VersionURL:     srv.URL + "/v1/version",
		Mode:           "docker",
		ComposeFile:    filepath.Join(tmpDir, "compose.prod.yml"),
		EnvFile:        envPath,
		ImageAllowlist: []string{"ghcr.io/cendoryx/"},
		HealthTimeout:  2 * time.Second,
	}
	eng := updater.NewEngine(cfg, kr, nil)
	eng.SetDockerRunner(fd)
	eng.SetSkipDBForTest(true)

	run, err := eng.ApplyBundle(context.Background(), bytes.NewReader(zb.Bytes()), int64(zb.Len()), "docker.zip", "manual", "0.1.0", nil)
	if err != nil || run.Status != "succeeded" {
		t.Fatalf("docker digest update = %+v, err=%v", run, err)
	}
	if len(fd.pulled) != 3 {
		t.Fatalf("pulled = %v, want 3 images", fd.pulled)
	}
	if len(fd.waitCalls) != 1 || fd.waitCalls[0] != "migrate" {
		t.Fatalf("waitCalls = %v, want [migrate]", fd.waitCalls)
	}

	// Verify helper builds valid signed pilot APK for Tenant publish path unit check
	apkBytes := apkinfotest.APK(apkinfotest.Manifest("id.cendoryx.agent", 7, "0.2.0"), apkinfotest.SigningBlock(apkinfotest.Cert(), apkinfotest.SchemeV3))
	if len(apkBytes) == 0 {
		t.Fatal("empty test APK")
	}
}

// TestPublishPilotAPKAllTenantsPG verifies against live PG16 (with full MDM migrations 0001..0047 +
// FORCE ROW LEVEL SECURITY on apk_release) that applying a signed cendoryx release carrying an Android
// APK automatically publishes the APK on the "pilot" channel for EVERY tenant in public.tenant.
func TestPublishPilotAPKAllTenantsPG(t *testing.T) {
	dbURL := os.Getenv("CENDORYX_TEST_PG_ADMIN_URL")
	if dbURL == "" {
		dbURL = os.Getenv("CENDORYX_CENTRAL_TEST_DATABASE_URL")
	}
	if dbURL == "" {
		t.Skip("CENDORYX_TEST_PG_ADMIN_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Skipf("PG unavailable: %v", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		t.Skipf("PG ping failed: %v", err)
	}

	const dbName = "updater_mdm_pilot_test"
	_, _ = pool.Exec(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
	if _, err := pool.Exec(ctx, "CREATE DATABASE "+dbName); err != nil {
		t.Fatalf("create db: %v", err)
	}
	defer func() { _, _ = pool.Exec(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)") }()

	// Point target DB URL to updater_mdm_pilot_test.
	baseNoQ, qPart, hasQ := strings.Cut(dbURL, "?")
	slash := strings.LastIndex(baseNoQ, "/")
	targetDBURL := baseNoQ[:slash+1] + dbName
	if hasQ {
		targetDBURL += "?" + qPart
	}

	psqlExe := "psql"
	if pgBinDir := os.Getenv("CENDORYX_TEST_PG_BIN"); pgBinDir != "" {
		psqlExe = filepath.Join(pgBinDir, exeName("psql"))
	}
	migSrcDir := ""
	for _, cand := range []string{filepath.Join("..", "..", "migrations"), "migrations", filepath.Join("server", "migrations")} {
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			migSrcDir = cand
			break
		}
	}
	migFiles, err := filepath.Glob(filepath.Join(migSrcDir, "*.sql"))
	if err != nil || len(migFiles) == 0 {
		t.Fatalf("glob migrations: %v (len=%d)", err, len(migFiles))
	}
	for _, mf := range migFiles {
		cmd := exec.CommandContext(ctx, psqlExe, "-v", "ON_ERROR_STOP=1", "-q", "-f", mf, "-d", targetDBURL)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("apply %s: %v\n%s", filepath.Base(mf), err, string(out))
		}
	}

	targetPool, err := pgxpool.New(ctx, targetDBURL)
	if err != nil {
		t.Fatal(err)
	}
	defer targetPool.Close()

	// Seed 1 partner + 2 tenants in public.tenant.
	p1 := "11111111-1111-1111-1111-111111111111"
	t1 := "22222222-2222-2222-2222-222222222221"
	t2 := "22222222-2222-2222-2222-222222222222"
	if _, err := targetPool.Exec(ctx, `INSERT INTO partner (id, name) VALUES ($1::uuid, 'Partner Pilot Test')`, p1); err != nil {
		t.Fatalf("insert partner: %v", err)
	}
	if _, err := targetPool.Exec(ctx, `INSERT INTO tenant (id, partner_id, name) VALUES ($1::uuid, $3::uuid, 'Tenant One'), ($2::uuid, $3::uuid, 'Tenant Two')`, t1, t2, p1); err != nil {
		t.Fatalf("insert tenants: %v", err)
	}

	tmpBase := ""
	if runtime.GOOS == "windows" {
		if st, serr := os.Stat(`E:\gotmp-k2`); serr == nil && st.IsDir() {
			tmpBase = `E:\gotmp-k2`
		}
	}
	tmpRoot, err := os.MkdirTemp(tmpBase, "t16-pilot-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpRoot) })

	binDir := filepath.Join(tmpRoot, "bin")
	_ = os.MkdirAll(binDir, 0o755)
	targetExe := filepath.Join(binDir, exeName("cendoryx"))
	v010Bin := filepath.Join(tmpRoot, exeName("v010"))
	v020Bin := filepath.Join(tmpRoot, exeName("v020"))
	buildDummyTarget(t, v010Bin, "0.1.0", false)
	buildDummyTarget(t, v020Bin, "0.2.0", false)
	raw010, _ := os.ReadFile(v010Bin)
	raw020, _ := os.ReadFile(v020Bin)
	if err := os.WriteFile(targetExe, raw010, 0o755); err != nil {
		t.Fatal(err)
	}

	addr := "127.0.0.1:18997"
	ctrl := &processController{binPath: targetExe, addr: addr}
	if err := ctrl.Start(ctx); err != nil {
		t.Fatalf("start v0.1.0: %v", err)
	}
	defer func() { _ = ctrl.Stop(context.Background()) }()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/readyz")
		if err == nil && resp.StatusCode == 200 {
			_ = resp.Body.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	kr, _ := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
	apkBytes := apkinfotest.APK(
		apkinfotest.Manifest("id.cendoryx.agent", 12, "0.2.0-agent"),
		apkinfotest.SigningBlock(apkinfotest.Cert(), apkinfotest.SchemeV3),
	)
	bundleBytes := buildReleaseBundle(t, priv, release.ProductCendoryx, "0.2.0", map[string][]byte{
		exeName("cendoryx"):       raw020,
		exeName("cendoryx-admin"): raw020,
	}, apkBytes)

	dataDir := filepath.Join(tmpRoot, "data")
	apkCatalogDir := filepath.Join(dataDir, "apk")
	emptyMig := filepath.Join(tmpRoot, "empty-mig")
	_ = os.MkdirAll(emptyMig, 0o755)
	cfg := updater.Config{
		Product:       release.ProductCendoryx,
		ListenAddr:    "127.0.0.1:18996",
		AuthToken:     "pilot-publish-token-123456",
		Mode:          "native",
		BinDir:        binDir,
		DatabaseURL:   targetDBURL,
		MigrationsDir: emptyMig,
		PgBinDir:      os.Getenv("CENDORYX_TEST_PG_BIN"),
		DataDir:       dataDir,
		APKDir:        apkCatalogDir,
		ReadyURL:      "http://" + addr + "/readyz",
		VersionURL:    "http://" + addr + "/v1/version",
		HealthTimeout: 5 * time.Second,
	}
	eng := updater.NewEngine(cfg, kr, ctrl)
	run, err := eng.ApplyBundle(ctx, bytes.NewReader(bundleBytes), int64(len(bundleBytes)), "mdm-0.2.0.zip", "manual", "0.1.0", nil)
	if err != nil || run.Status != "succeeded" {
		t.Fatalf("ApplyBundle mdm+apk = %+v, err=%v", run, err)
	}

	// Verify apk_release has channel="pilot" and version_code=12 for BOTH tenants under FORCE ROW LEVEL SECURITY.
	for _, tid := range []string{t1, t2} {
		tx, err := targetPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tid); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatal(err)
		}
		var cnt int
		var storedName string
		err = tx.QueryRow(ctx, `SELECT count(*), COALESCE(max(stored_name), '') FROM apk_release WHERE tenant_id = $1::uuid AND package = 'id.cendoryx.agent' AND version_code = 12 AND channel = 'pilot'`, tid).Scan(&cnt, &storedName)
		_ = tx.Commit(ctx)
		if err != nil || cnt != 1 || storedName == "" {
			t.Fatalf("tenant %s pilot APK publish missing: cnt=%d stored=%q err=%v", tid, cnt, storedName, err)
		}
		if _, err := os.Stat(filepath.Join(apkCatalogDir, tid, storedName)); err != nil {
			t.Fatalf("expected catalog APK file %s on disk: %v", storedName, err)
		}
	}
}

func TestSelfUpdateUpdater(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	stageDir := filepath.Join(root, "stage")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(stageDir, 0o755)

	curBin := filepath.Join(binDir, "cendoryx-updater")
	newBin := filepath.Join(stageDir, "cendoryx-updater")
	if err := os.WriteFile(curBin, []byte("old-updater-v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newBin, []byte("new-updater-v2"), 0o755); err != nil {
		t.Fatal(err)
	}

	var events []string
	gotCode := -1
	restore := updater.SetExitFnForTest(func(code int) {
		events = append(events, fmt.Sprintf("exit:%d", code))
		gotCode = code
	})
	t.Cleanup(restore)

	if err := updater.SelfUpdateUpdater(binDir, newBin, func() {
		events = append(events, "finish")
	}); err != nil {
		t.Fatalf("SelfUpdateUpdater: %v", err)
	}

	if gotCode != 3 {
		t.Fatalf("exit code = %d, want 3", gotCode)
	}
	if len(events) != 2 || events[0] != "finish" || events[1] != "exit:3" {
		t.Fatalf("events = %v, want [finish exit:3]", events)
	}
	gotCur, err := os.ReadFile(curBin)
	if err != nil || string(gotCur) != "new-updater-v2" {
		t.Fatalf("new binary = %q (%v), want new-updater-v2", string(gotCur), err)
	}
	gotOld, err := os.ReadFile(curBin + ".old")
	if err != nil || string(gotOld) != "old-updater-v1" {
		t.Fatalf(".old binary = %q (%v), want old-updater-v1", string(gotOld), err)
	}
	if _, err := os.Stat(curBin + ".new"); !os.IsNotExist(err) {
		t.Fatalf("expected .new to be renamed away, stat err = %v", err)
	}
}

type fakeVersionService struct {
	mu      sync.Mutex
	binPath string
	active  string
	stopped bool
	starts  int
	stops   int
}

func (f *fakeVersionService) Stop(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = true
	f.stops++
	return nil
}

func (f *fakeVersionService) Start(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, err := os.ReadFile(f.binPath)
	if err != nil {
		return err
	}
	f.active = strings.TrimSpace(string(raw))
	f.stopped = false
	f.starts++
	return nil
}

func TestRollbackNativeSwapsOld(t *testing.T) {
	restoreOS := updater.SetTargetOSForTest("linux")
	t.Cleanup(restoreOS)

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	dataDir := filepath.Join(root, "data")
	migDir := filepath.Join(root, "mig")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(dataDir, 0o755)
	_ = os.MkdirAll(migDir, 0o755)

	targetExe := filepath.Join(binDir, exeName("cendoryx-license-server"))
	if err := os.WriteFile(targetExe, []byte("0.1.0"), 0o755); err != nil {
		t.Fatal(err)
	}

	svc := &fakeVersionService{binPath: targetExe, active: "0.1.0"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		svc.mu.Lock()
		stopped := svc.stopped
		ver := svc.active
		svc.mu.Unlock()
		if stopped {
			http.Error(w, "stopped", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/readyz" {
			_, _ = w.Write([]byte(`{"status":"ready"}`))
			return
		}
		_, _ = fmt.Fprintf(w, `{"version":%q}`, ver)
	}))
	defer srv.Close()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}

	cfg := updater.Config{
		Product:       release.ProductLicenseServer,
		ListenAddr:    "127.0.0.1:18998",
		AuthToken:     "test-rollback-token-123456",
		DataDir:       dataDir,
		BinDir:        binDir,
		MigrationsDir: migDir,
		ReadyURL:      srv.URL + "/readyz",
		VersionURL:    srv.URL + "/v1/version",
		Mode:          "native",
		HealthTimeout: 2 * time.Second,
	}
	eng := updater.NewEngine(cfg, kr, svc)
	eng.SetSkipDBForTest(true)

	bundle := buildReleaseBundle(t, priv, release.ProductLicenseServer, "0.2.0", map[string][]byte{
		exeName("cendoryx-license-server"): []byte("0.2.0"),
	}, nil)
	runUp, err := eng.ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "up.zip", "manual", "0.1.0", nil)
	if err != nil || runUp.Status != "succeeded" {
		t.Fatalf("ApplyBundle = %+v, err=%v", runUp, err)
	}

	avail, toVer := eng.RollbackAvailable()
	if !avail || toVer != "0.1.0" {
		t.Fatalf("RollbackAvailable = (%v, %q), want (true, 0.1.0)", avail, toVer)
	}

	// Verify /v1/health exposes rollback_available & rollback_to_version.
	h := updater.NewHTTPHandler(eng, cfg.AuthToken)
	hReq := httptest.NewRequest(http.MethodGet, "/v1/health", nil)
	hReq.Header.Set("Authorization", "Bearer "+cfg.AuthToken)
	hRec := httptest.NewRecorder()
	h.ServeHTTP(hRec, hReq)
	if hRec.Code != http.StatusOK {
		t.Fatalf("/v1/health = %d %s", hRec.Code, hRec.Body.String())
	}
	var hs updater.HealthStatus
	if err := json.Unmarshal(hRec.Body.Bytes(), &hs); err != nil {
		t.Fatal(err)
	}
	if !hs.RollbackAvailable || hs.RollbackToVersion != "0.1.0" {
		t.Fatalf("health rollback fields = (%v, %q), want (true, 0.1.0)", hs.RollbackAvailable, hs.RollbackToVersion)
	}

	// Trigger rollback via /v1/rollback synchronously.
	rbReq := httptest.NewRequest(http.MethodPost, "/v1/rollback", bytes.NewBufferString(`{"trigger":"rollback","async":false}`))
	rbReq.Header.Set("Authorization", "Bearer "+cfg.AuthToken)
	rbReq.Header.Set("Content-Type", "application/json")
	rbRec := httptest.NewRecorder()
	h.ServeHTTP(rbRec, rbReq)
	if rbRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/rollback = %d %s", rbRec.Code, rbRec.Body.String())
	}
	var rbResp struct {
		Status string            `json:"status"`
		Run    updater.RunRecord `json:"run"`
	}
	if err := json.Unmarshal(rbRec.Body.Bytes(), &rbResp); err != nil {
		t.Fatal(err)
	}
	if rbResp.Status != "succeeded" || rbResp.Run.FromVersion != "0.2.0" || rbResp.Run.ToVersion != "0.1.0" || rbResp.Run.Trigger != "rollback" {
		t.Fatalf("rollback response = %+v", rbResp)
	}

	gotBin, _ := os.ReadFile(targetExe)
	if string(gotBin) != "0.1.0" {
		t.Fatalf("target binary after rollback = %q, want 0.1.0", string(gotBin))
	}
	if _, err := os.Stat(targetExe + ".rb-tmp"); !os.IsNotExist(err) {
		t.Fatalf("expected .rb-tmp cleaned up, err=%v", err)
	}
	if availAfter, _ := eng.RollbackAvailable(); availAfter {
		t.Fatal("expected RollbackAvailable == false after rollback")
	}
}

func TestRollbackRefusedWithoutSucceededRun(t *testing.T) {
	restoreOS := updater.SetTargetOSForTest("linux")
	t.Cleanup(restoreOS)

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	dataDir := filepath.Join(root, "data")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.MkdirAll(dataDir, 0o755)

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	kr, _ := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"0.2.0"}`))
	}))
	defer srv.Close()

	// 1. Empty history refused.
	cfg := updater.Config{
		Product:    release.ProductLicenseServer,
		AuthToken:  "test-rollback-token-123456",
		DataDir:    dataDir,
		BinDir:     binDir,
		VersionURL: srv.URL + "/v1/version",
		Mode:       "native",
	}
	eng := updater.NewEngine(cfg, kr, nil)
	if avail, _ := eng.RollbackAvailable(); avail {
		t.Fatal("expected RollbackAvailable == false with empty history")
	}
	if _, err := eng.Rollback(context.Background(), "rollback"); err == nil {
		t.Fatal("expected Rollback to fail with empty history")
	}

	// 2. Latest run status = failed refused even if .old exists.
	_ = os.WriteFile(filepath.Join(binDir, exeName("cendoryx-license-server")+".old"), []byte("0.1.0"), 0o755)
	histJSON, _ := json.Marshal([]updater.RunRecord{{
		ID:          "run-failed-1",
		Product:     release.ProductLicenseServer,
		FromVersion: "0.1.0",
		ToVersion:   "0.2.0",
		Status:      "failed",
		StartedAt:   time.Now().UTC(),
	}})
	_ = os.WriteFile(filepath.Join(dataDir, "updater-history.json"), histJSON, 0o600)
	eng2 := updater.NewEngine(cfg, kr, nil)
	if avail, _ := eng2.RollbackAvailable(); avail {
		t.Fatal("expected RollbackAvailable == false when latest run failed")
	}
	if _, err := eng2.Rollback(context.Background(), "rollback"); err == nil {
		t.Fatal("expected Rollback to fail when latest run failed")
	}

	// 3. Docker mode refused with unsupported message.
	dockerCfg := cfg
	dockerCfg.Mode = "docker"
	engDocker := updater.NewEngine(dockerCfg, kr, nil)
	if _, err := engDocker.Rollback(context.Background(), "rollback"); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("docker rollback err = %v, want not supported", err)
	}

	// 4. Windows targetOS refused with unsupported message.
	restoreWin := updater.SetTargetOSForTest("windows")
	defer restoreWin()
	if _, err := eng2.Rollback(context.Background(), "rollback"); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("windows rollback err = %v, want not supported", err)
	}
}

func encodeUTF16LE(s string, withBOM bool) []byte {
	u := utf16.Encode([]rune(s))
	out := make([]byte, 0, len(u)*2+2)
	if withBOM {
		out = append(out, 0xFF, 0xFE)
	}
	for _, r := range u {
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}

func buildWindowsMSIBundle(t *testing.T, priv ed25519.PrivateKey, ver string, msiBytes []byte) []byte {
	t.Helper()
	msiName := fmt.Sprintf("cendoryx-server-%s-x64.msi", ver)
	sum := sha256.Sum256(msiBytes)
	m := release.Manifest{
		FormatVersion:  release.FormatVersion,
		Product:        release.ProductCendoryx,
		Version:        ver,
		Channel:        release.ChannelPilot,
		MinFromVersion: "0.0.9",
		ReleasedAt:     "2026-11-27T12:00:00Z",
		Artifacts: []release.ArtifactSpec{{
			OS:        "windows",
			Arch:      "amd64",
			Variant:   "all-in-one",
			Kind:      "msi",
			Filename:  msiName,
			SizeBytes: int64(len(msiBytes)),
			SHA256:    hex.EncodeToString(sum[:]),
		}},
	}
	signed, err := release.SignManifest(m, "r1", priv)
	if err != nil {
		t.Fatal(err)
	}
	manJSON, _ := json.Marshal(signed)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f1, _ := zw.Create("manifest.json")
	_, _ = f1.Write(manJSON)
	f2, _ := zw.Create(msiName)
	_, _ = f2.Write(msiBytes)
	_ = zw.Close()
	return buf.Bytes()
}

func TestParseMSILogStatus(t *testing.T) {
	dir := t.TempDir()

	utf8OK := filepath.Join(dir, "ok-utf8.log")
	_ = os.WriteFile(utf8OK, []byte("MSI (s) line 1\r\nInstallation success or error status: 0.\r\n"), 0o600)
	if code, ok := updater.ParseMSILogStatus(utf8OK); !ok || code != 0 {
		t.Fatalf("utf8 status = (%d, %v), want (0, true)", code, ok)
	}

	utf16Err := filepath.Join(dir, "err-utf16.log")
	_ = os.WriteFile(utf16Err, encodeUTF16LE("MSI (s) line 1\r\nInstallation success or error status: 1603.\r\n", true), 0o600)
	if code, ok := updater.ParseMSILogStatus(utf16Err); !ok || code != 1603 {
		t.Fatalf("utf16 BOM status = (%d, %v), want (1603, true)", code, ok)
	}

	utf16NoBOM := filepath.Join(dir, "err-utf16-nobom.log")
	_ = os.WriteFile(utf16NoBOM, encodeUTF16LE("Installation success or error status: 1618.\r\n", false), 0o600)
	if code, ok := updater.ParseMSILogStatus(utf16NoBOM); !ok || code != 1618 {
		t.Fatalf("utf16 no-BOM status = (%d, %v), want (1618, true)", code, ok)
	}

	noMarker := filepath.Join(dir, "nomarker.log")
	_ = os.WriteFile(noMarker, []byte("nothing relevant here"), 0o600)
	if code, ok := updater.ParseMSILogStatus(noMarker); ok {
		t.Fatalf("noMarker = (%d, %v), want (_, false)", code, ok)
	}
	if code, ok := updater.ParseMSILogStatus(filepath.Join(dir, "missing.log")); ok {
		t.Fatalf("missing = (%d, %v), want (_, false)", code, ok)
	}
}

func TestReconcilePendingMSI(t *testing.T) {
	t.Cleanup(updater.SetStateTrustForTest(true))
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	kr, _ := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))

	var mu sync.Mutex
	ready := true
	activeVer := "0.2.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		isReady := ready
		ver := activeVer
		mu.Unlock()
		if r.URL.Path == "/readyz" {
			if !isReady {
				http.Error(w, "unhealthy", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"status":"ready"}`))
			return
		}
		if !isReady {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprintf(w, `{"version":%q}`, ver)
	}))
	defer srv.Close()

	writePending := func(t *testing.T, dataDir, runID, fromVer, toVer, logPath string) {
		t.Helper()
		hist, _ := json.Marshal([]updater.RunRecord{{
			ID:          runID,
			Product:     release.ProductCendoryx,
			FromVersion: fromVer,
			ToVersion:   toVer,
			Channel:     release.ChannelPilot,
			Trigger:     "manual",
			Status:      "running",
			StartedAt:   time.Now().UTC(),
		}})
		if err := os.WriteFile(filepath.Join(dataDir, "updater-history.json"), hist, 0o600); err != nil {
			t.Fatal(err)
		}
		pending, _ := json.Marshal(map[string]any{
			"run_id":       runID,
			"product":      release.ProductCendoryx,
			"from_version": fromVer,
			"to_version":   toVer,
			"channel":      release.ChannelPilot,
			"trigger":      "manual",
			"msi_path":     filepath.Join(dataDir, "updater-cache", fmt.Sprintf("cendoryx-server-%s-x64.msi", toVer)),
			"log_path":     logPath,
			"started_at":   time.Now().UTC(),
		})
		if err := os.WriteFile(filepath.Join(dataDir, "updater-pending.json"), pending, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Succeeded reconciliation.
	dataOK := t.TempDir()
	cfgOK := updater.Config{
		Product:    release.ProductCendoryx,
		DataDir:    dataOK,
		ReadyURL:   srv.URL + "/readyz",
		VersionURL: srv.URL + "/v1/version",
		Mode:       "native",
		StateDir:   filepath.Join(dataOK, "state"),
	}
	engOK := updater.NewEngine(cfgOK, kr, nil)
	engOK.SetReconcileTimeoutForTest(500 * time.Millisecond)
	writePending(t, dataOK, "run-ok-1", "0.1.0", "0.2.0", filepath.Join(dataOK, "msi.log"))
	if err := engOK.ReconcilePending(context.Background()); err != nil {
		t.Fatalf("ReconcilePending ok: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataOK, "updater-pending.json")); !os.IsNotExist(err) {
		t.Fatalf("pending file should be removed, stat err=%v", err)
	}
	if engOK.Busy() {
		t.Fatal("expected busy == false after ReconcilePending")
	}
	if hist := engOK.History(); len(hist) != 1 || hist[0].Status != "succeeded" {
		t.Fatalf("history after ok reconcile = %+v, want succeeded", hist)
	}

	// 2. Rolled back reconciliation (active version remains FromVersion 0.1.0 + MSI log 1603).
	mu.Lock()
	ready = true
	activeVer = "0.1.0"
	mu.Unlock()
	dataRB := t.TempDir()
	logRB := filepath.Join(dataRB, "msi-rb.log")
	_ = os.WriteFile(logRB, encodeUTF16LE("Installation success or error status: 1603.\r\n", true), 0o600)
	cfgRB := cfgOK
	cfgRB.DataDir = dataRB
	engRB := updater.NewEngine(cfgRB, kr, nil)
	engRB.SetReconcileTimeoutForTest(350 * time.Millisecond)
	writePending(t, dataRB, "run-rb-1", "0.1.0", "0.2.0", logRB)
	if err := engRB.ReconcilePending(context.Background()); err != nil {
		t.Fatalf("ReconcilePending rb: %v", err)
	}
	histRB := engRB.History()
	if len(histRB) != 1 || histRB[0].Status != "rolled_back" || !strings.Contains(histRB[0].ErrorMessage, "1603") {
		t.Fatalf("history after rollback reconcile = %+v, want rolled_back with 1603", histRB)
	}
	if _, err := os.Stat(filepath.Join(dataRB, "updater-pending.json")); !os.IsNotExist(err) {
		t.Fatalf("pending file should be removed, stat err=%v", err)
	}

	// 3. Failed reconciliation (/readyz stays unhealthy + MSI log 1603).
	mu.Lock()
	ready = false
	mu.Unlock()
	dataFail := t.TempDir()
	logFail := filepath.Join(dataFail, "msi-fail.log")
	_ = os.WriteFile(logFail, []byte("Installation success or error status: 1603.\n"), 0o600)
	cfgFail := cfgOK
	cfgFail.DataDir = dataFail
	engFail := updater.NewEngine(cfgFail, kr, nil)
	engFail.SetReconcileTimeoutForTest(350 * time.Millisecond)
	writePending(t, dataFail, "run-fail-1", "0.1.0", "0.2.0", logFail)
	if err := engFail.ReconcilePending(context.Background()); err != nil {
		t.Fatalf("ReconcilePending fail: %v", err)
	}
	histFail := engFail.History()
	if len(histFail) != 1 || histFail[0].Status != "failed" || !strings.Contains(histFail[0].ErrorMessage, "1603") {
		t.Fatalf("history after fail reconcile = %+v, want failed with 1603", histFail)
	}

	// 4. Non-zero MSI log aborts a long reconcile timeout immediately once /readyz recovers.
	mu.Lock()
	ready = true
	activeVer = "0.1.0"
	mu.Unlock()
	dataFast := t.TempDir()
	logFast := filepath.Join(dataFast, "msi-fast-rb.log")
	_ = os.WriteFile(logFast, encodeUTF16LE("Installation success or error status: 1603.\r\n", true), 0o600)
	cfgFast := cfgOK
	cfgFast.DataDir = dataFast
	engFast := updater.NewEngine(cfgFast, kr, nil)
	engFast.SetReconcileTimeoutForTest(30 * time.Second)
	writePending(t, dataFast, "run-fast-1", "0.1.0", "0.2.0", logFast)
	start := time.Now()
	if err := engFast.ReconcilePending(context.Background()); err != nil {
		t.Fatalf("ReconcilePending fast rb: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("ReconcilePending took %v with MSI 1603 already logged, want < 2s", elapsed)
	}
	if histFast := engFast.History(); len(histFast) != 1 || histFast[0].Status != "rolled_back" {
		t.Fatalf("history after fast rb = %+v, want rolled_back", histFast)
	}
}

func TestWindowsMSIRollbackAvailableAndStart(t *testing.T) {
	t.Cleanup(updater.SetStateTrustForTest(true))
	restoreOS := updater.SetTargetOSForTest("windows")
	t.Cleanup(restoreOS)

	type msiCall struct{ msiPath, logPath string }
	var calls []msiCall
	restoreMSI := updater.SetStartMSIFnForTest(func(msiPath, logPath string, _ func(int)) error {
		calls = append(calls, msiCall{msiPath: msiPath, logPath: logPath})
		return nil
	})
	t.Cleanup(restoreMSI)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	activeVer := "0.1.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ver := activeVer
		mu.Unlock()
		if r.URL.Path == "/readyz" {
			_, _ = w.Write([]byte(`{"status":"ready"}`))
			return
		}
		_, _ = fmt.Fprintf(w, `{"version":%q}`, ver)
	}))
	defer srv.Close()

	dataDir := t.TempDir()
	cfg := updater.Config{
		Product:    release.ProductCendoryx,
		DataDir:    dataDir,
		ReadyURL:   srv.URL + "/readyz",
		VersionURL: srv.URL + "/v1/version",
		Mode:       "native",
		StateDir:   filepath.Join(dataDir, "state"),
	}
	eng := updater.NewEngine(cfg, kr, nil)
	eng.SetSkipDBForTest(true)
	eng.SetReconcileTimeoutForTest(500 * time.Millisecond)

	// Apply 0.1.0 -> 0.2.0 -> 0.3.0 to verify cache retains at most 2 MSIs (N and N-1).
	for _, step := range []struct{ from, to string }{
		{"0.0.9", "0.1.0"},
		{"0.1.0", "0.2.0"},
		{"0.2.0", "0.3.0"},
	} {
		b := buildWindowsMSIBundle(t, priv, step.to, []byte("msi-bytes-"+step.to))
		run, err := eng.ApplyBundle(context.Background(), bytes.NewReader(b), int64(len(b)), "cdx-"+step.to+".zip", "manual", step.from, nil)
		if err != nil || run.Status != "running" {
			t.Fatalf("ApplyBundle %s->%s = %+v, err=%v (want running)", step.from, step.to, run, err)
		}
		mu.Lock()
		activeVer = step.to
		mu.Unlock()
		if err := eng.ReconcilePending(context.Background()); err != nil {
			t.Fatalf("ReconcilePending %s: %v", step.to, err)
		}
	}

	cacheDir := filepath.Join(dataDir, "updater-cache")
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	var cachedNames []string
	for _, de := range entries {
		cachedNames = append(cachedNames, de.Name())
	}
	if len(cachedNames) != 2 {
		t.Fatalf("cached MSI count = %d (%v), want 2", len(cachedNames), cachedNames)
	}
	for _, want := range []string{"cendoryx-server-0.2.0-x64.msi", "cendoryx-server-0.3.0-x64.msi"} {
		if _, err := os.Stat(filepath.Join(cacheDir, want)); err != nil {
			t.Fatalf("expected cached MSI %s: %v (got %v)", want, err, cachedNames)
		}
	}

	avail, toVer := eng.RollbackAvailable()
	if !avail || toVer != "0.2.0" {
		t.Fatalf("RollbackAvailable = (%v, %q), want (true, 0.2.0)", avail, toVer)
	}

	rbRun, err := eng.Rollback(context.Background(), "rollback")
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if rbRun.Status != "running" || rbRun.Trigger != "rollback" || rbRun.FromVersion != "0.3.0" || rbRun.ToVersion != "0.2.0" {
		t.Fatalf("rbRun = %+v", rbRun)
	}
	if len(calls) != 4 {
		t.Fatalf("startMSIFn call count = %d, want 4", len(calls))
	}
	lastCall := calls[len(calls)-1]
	wantMSI := filepath.Join(cacheDir, "cendoryx-server-0.2.0-x64.msi")
	if lastCall.msiPath != wantMSI || !strings.HasPrefix(lastCall.logPath, filepath.Join(dataDir, "updater-logs")) {
		t.Fatalf("rollback startMSIFn call = %+v, want msi=%s", lastCall, wantMSI)
	}

	rawPending, err := os.ReadFile(filepath.Join(dataDir, "updater-pending.json"))
	if err != nil {
		t.Fatalf("expected updater-pending.json: %v", err)
	}
	var pending map[string]any
	if err := json.Unmarshal(rawPending, &pending); err != nil {
		t.Fatal(err)
	}
	if pending["run_id"] != rbRun.ID || pending["trigger"] != "rollback" || pending["from_version"] != "0.3.0" || pending["to_version"] != "0.2.0" || pending["msi_path"] != wantMSI {
		t.Fatalf("pending = %+v", pending)
	}
}

func buildDockerBundle(t *testing.T, priv ed25519.PrivateKey, ver string, artifacts []release.ArtifactSpec, files map[string][]byte) []byte {
	t.Helper()
	m := release.Manifest{
		FormatVersion:  release.FormatVersion,
		Product:        release.ProductCendoryx,
		Version:        ver,
		Channel:        release.ChannelPilot,
		MinFromVersion: "0.1.0",
		ReleasedAt:     "2026-11-27T12:00:00Z",
		Artifacts:      artifacts,
	}
	signed, err := release.SignManifest(m, "r1", priv)
	if err != nil {
		t.Fatal(err)
	}
	manJSON, _ := json.Marshal(signed)
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	f1, _ := zw.Create("manifest.json")
	_, _ = f1.Write(manJSON)
	for name, data := range files {
		fw, _ := zw.Create(name)
		_, _ = fw.Write(data)
	}
	_ = zw.Close()
	return zb.Bytes()
}

func TestDockerRejectsRefOutsideAllowlist(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}

	var arts []release.ArtifactSpec
	for i, v := range []string{"api", "web", "migrate"} {
		h := strings.Repeat(fmt.Sprintf("%x", i+1), 64)
		dgst := "sha256:" + h
		host := "ghcr.io/cendoryx"
		if v == "api" {
			host = "evil.registry.example/cendoryx"
		}
		arts = append(arts, release.ArtifactSpec{
			OS: "linux", Arch: "multi", Variant: v, Kind: "docker",
			Filename: fmt.Sprintf("%s/cendoryx-%s@%s", host, v, dgst), Digest: dgst, SHA256: h,
		})
	}
	bundle := buildDockerBundle(t, priv, "0.2.0", arts, nil)

	tmpDir := t.TempDir()
	envPath := filepath.Join(tmpDir, ".env")
	_ = os.WriteFile(envPath, []byte("CENDORYX_API_IMAGE=old-api\n"), 0o600)

	fd := &fakeDocker{}
	cfg := updater.Config{
		Product:        release.ProductCendoryx,
		AuthToken:      "docker-allowlist-token-123456",
		DataDir:        tmpDir,
		ReadyURL:       "http://127.0.0.1:1/readyz",
		VersionURL:     "http://127.0.0.1:1/v1/version",
		Mode:           "docker",
		ComposeFile:    filepath.Join(tmpDir, "compose.prod.yml"),
		EnvFile:        envPath,
		ImageAllowlist: []string{"ghcr.io/cendoryx/"},
	}
	eng := updater.NewEngine(cfg, kr, nil)
	eng.SetDockerRunner(fd)
	eng.SetSkipDBForTest(true)

	run, err := eng.ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "bad-reg.zip", "manual", "0.1.0", nil)
	if err == nil || run.Status != "failed" || !strings.Contains(err.Error(), "allowlist") {
		t.Fatalf("ApplyBundle = %+v, err=%v (want failed with allowlist)", run, err)
	}
	if len(fd.pulled) != 0 || len(fd.upCalls) != 0 {
		t.Fatalf("expected no docker pull/compose calls, got pulled=%v upCalls=%v", fd.pulled, fd.upCalls)
	}
}

func TestDockerRestoresEnvOnHealthFailure(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}

	digests := map[string]string{}
	var arts []release.ArtifactSpec
	for i, v := range []string{"api", "web", "migrate"} {
		h := strings.Repeat(fmt.Sprintf("%x", i+1), 64)
		dgst := "sha256:" + h
		ref := fmt.Sprintf("ghcr.io/cendoryx/cendoryx-%s@%s", v, dgst)
		digests[ref] = dgst
		arts = append(arts, release.ArtifactSpec{
			OS: "linux", Arch: "multi", Variant: v, Kind: "docker",
			Filename: ref, Digest: dgst, SHA256: h,
		})
	}
	bundle := buildDockerBundle(t, priv, "0.2.0", arts, nil)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unhealthy", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	tmpDir := t.TempDir()
	envPath := filepath.Join(tmpDir, ".env")
	origEnv := "# keep comment\nKEEP_ME=1\nCENDORYX_API_IMAGE=old-api\nCENDORYX_WEB_IMAGE=old-web\nCENDORYX_MIGRATE_IMAGE=old-migrate\n"
	_ = os.WriteFile(envPath, []byte(origEnv), 0o600)

	fd := &fakeDocker{digests: digests}
	cfg := updater.Config{
		Product:        release.ProductCendoryx,
		AuthToken:      "docker-env-restore-token-123456",
		DataDir:        tmpDir,
		ReadyURL:       srv.URL + "/readyz",
		VersionURL:     srv.URL + "/v1/version",
		Mode:           "docker",
		ComposeFile:    filepath.Join(tmpDir, "compose.prod.yml"),
		EnvFile:        envPath,
		ImageAllowlist: []string{"ghcr.io/cendoryx/"},
		HealthTimeout:  300 * time.Millisecond,
	}
	eng := updater.NewEngine(cfg, kr, nil)
	eng.SetDockerRunner(fd)
	eng.SetSkipDBForTest(true)

	run, err := eng.ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "unhealthy.zip", "manual", "0.1.0", nil)
	if err == nil || run.Status != "rolled_back" {
		t.Fatalf("ApplyBundle = %+v, err=%v (want rolled_back)", run, err)
	}
	gotEnv, _ := os.ReadFile(envPath)
	if string(gotEnv) != origEnv {
		t.Fatalf("env after rollback =\n%s\nwant:\n%s", string(gotEnv), origEnv)
	}
	if len(fd.upCalls) != 3 || strings.Join(fd.upCalls[2].services, ",") != "api,web" {
		t.Fatalf("upCalls = %+v, want migrate + api,web + rollback api,web", fd.upCalls)
	}
}

func TestDockerArchiveImageIDMismatchFails(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}

	files := map[string][]byte{}
	loadOutputs := map[string]string{}
	imageIDs := map[string]string{}
	var arts []release.ArtifactSpec
	for i, v := range []string{"api", "web", "migrate"} {
		fname := fmt.Sprintf("cendoryx-docker-%s-0.2.0-linux-%s.tar.gz", v, runtime.GOARCH)
		payload := []byte("tar-gz-" + v)
		files[fname] = payload
		sum := sha256.Sum256(payload)
		wantID := "sha256:" + strings.Repeat(fmt.Sprintf("%x", i+4), 64)
		gotID := wantID
		if v == "web" {
			gotID = "sha256:" + strings.Repeat("f", 64)
		}
		loadOutputs[fname] = "cendoryx-" + v + ":0.2.0"
		imageIDs["cendoryx-"+v+":0.2.0"] = gotID
		arts = append(arts, release.ArtifactSpec{
			OS: "linux", Arch: runtime.GOARCH, Variant: v, Kind: "docker-archive",
			Filename: fname, Digest: wantID, SizeBytes: int64(len(payload)), SHA256: hex.EncodeToString(sum[:]),
		})
	}
	bundle := buildDockerBundle(t, priv, "0.2.0", arts, files)

	tmpDir := t.TempDir()
	envPath := filepath.Join(tmpDir, ".env")
	origEnv := "CENDORYX_API_IMAGE=old-api\nCENDORYX_WEB_IMAGE=old-web\nCENDORYX_MIGRATE_IMAGE=old-migrate\n"
	_ = os.WriteFile(envPath, []byte(origEnv), 0o600)

	fd := &fakeDocker{loadOutputs: loadOutputs, imageIDs: imageIDs}
	cfg := updater.Config{
		Product:        release.ProductCendoryx,
		AuthToken:      "docker-mismatch-token-123456",
		DataDir:        tmpDir,
		ReadyURL:       "http://127.0.0.1:1/readyz",
		VersionURL:     "http://127.0.0.1:1/v1/version",
		Mode:           "docker",
		ComposeFile:    filepath.Join(tmpDir, "compose.prod.yml"),
		EnvFile:        envPath,
		ImageAllowlist: []string{"ghcr.io/cendoryx/"},
	}
	eng := updater.NewEngine(cfg, kr, nil)
	eng.SetDockerRunner(fd)
	eng.SetSkipDBForTest(true)

	run, err := eng.ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "bad-id.zip", "manual", "0.1.0", nil)
	if err == nil || run.Status != "failed" || !strings.Contains(err.Error(), "image_id mismatch") {
		t.Fatalf("ApplyBundle = %+v, err=%v (want failed with image_id mismatch)", run, err)
	}
	if len(fd.upCalls) != 0 {
		t.Fatalf("expected no compose up calls on image_id mismatch, got %+v", fd.upCalls)
	}
	gotEnv, _ := os.ReadFile(envPath)
	if string(gotEnv) != origEnv {
		t.Fatalf("env mutated on failure: %s", string(gotEnv))
	}
}

func TestDockerOfflineBundleAndManualRollback(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}

	files := map[string][]byte{}
	loadOutputs := map[string]string{}
	imageIDs := map[string]string{}
	var arts []release.ArtifactSpec
	for i, v := range []string{"api", "web", "migrate", "updater"} {
		ociHex := strings.Repeat(fmt.Sprintf("%x", i+1), 64)
		ociDigest := "sha256:" + ociHex
		arts = append(arts, release.ArtifactSpec{
			OS: "linux", Arch: "multi", Variant: v, Kind: "docker",
			Filename: fmt.Sprintf("ghcr.io/cendoryx/cendoryx-%s@%s", v, ociDigest),
			Digest:   ociDigest, SHA256: ociHex,
		})

		fname := fmt.Sprintf("cendoryx-docker-%s-0.2.0-linux-%s.tar.gz", v, runtime.GOARCH)
		payload := []byte("offline-oci-" + v)
		files[fname] = payload
		sum := sha256.Sum256(payload)
		imgID := "sha256:" + strings.Repeat(fmt.Sprintf("%x", i+8), 64)
		loadOutputs[fname] = imgID
		imageIDs[imgID] = imgID
		arts = append(arts, release.ArtifactSpec{
			OS: "linux", Arch: runtime.GOARCH, Variant: v, Kind: "docker-archive",
			Filename: fname, Digest: imgID, SizeBytes: int64(len(payload)), SHA256: hex.EncodeToString(sum[:]),
		})
	}
	bundle := buildDockerBundle(t, priv, "0.2.0", arts, files)

	tmpDir := t.TempDir()
	envPath := filepath.Join(tmpDir, ".env")
	_ = os.WriteFile(envPath, []byte(
		"CENDORYX_API_IMAGE=cendoryx-api:0.1.0\n"+
			"CENDORYX_WEB_IMAGE=cendoryx-web:0.1.0\n"+
			"CENDORYX_MIGRATE_IMAGE=cendoryx-migrate:0.1.0\n"+
			"CENDORYX_UPDATER_IMAGE=cendoryx-updater:0.1.0\n",
	), 0o600)

	var verMu sync.Mutex
	activeVer := "0.1.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verMu.Lock()
		v := activeVer
		verMu.Unlock()
		if r.URL.Path == "/readyz" {
			_, _ = w.Write([]byte(`{"status":"ready"}`))
			return
		}
		_, _ = fmt.Fprintf(w, `{"version":%q}`, v)
	}))
	defer srv.Close()

	fd := &fakeDocker{
		loadOutputs: loadOutputs,
		imageIDs:    imageIDs,
		onComposeUp: func(c composeUpCall) {
			for _, s := range c.services {
				if s != "api" {
					continue
				}
				raw, _ := os.ReadFile(envPath)
				verMu.Lock()
				if strings.Contains(string(raw), "CENDORYX_API_IMAGE=cendoryx-api:0.2.0") {
					activeVer = "0.2.0"
				} else if strings.Contains(string(raw), "CENDORYX_API_IMAGE=cendoryx-api:0.1.0") {
					activeVer = "0.1.0"
				}
				verMu.Unlock()
			}
		},
	}

	cfg := updater.Config{
		Product:        release.ProductCendoryx,
		AuthToken:      "docker-offline-rb-token-123456",
		DataDir:        tmpDir,
		ReadyURL:       srv.URL + "/readyz",
		VersionURL:     srv.URL + "/v1/version",
		Mode:           "docker",
		ComposeFile:    filepath.Join(tmpDir, "compose.prod.yml"),
		EnvFile:        envPath,
		ImageAllowlist: []string{"ghcr.io/cendoryx/"},
		HealthTimeout:  2 * time.Second,
	}
	eng := updater.NewEngine(cfg, kr, nil)
	eng.SetDockerRunner(fd)
	eng.SetSkipDBForTest(true)

	run, err := eng.ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "offline-0.2.0.zip", "manual", "0.1.0", nil)
	if err != nil || run.Status != "succeeded" {
		t.Fatalf("offline ApplyBundle = %+v, err=%v", run, err)
	}
	if len(fd.pulled) != 0 || len(fd.loaded) != 4 {
		t.Fatalf("expected 0 pulls and 4 loads, got pulled=%d loaded=%d", len(fd.pulled), len(fd.loaded))
	}
	for _, v := range []string{"api", "web", "migrate", "updater"} {
		if fd.tagged[fmt.Sprintf("cendoryx-%s:0.2.0", v)] == "" {
			t.Fatalf("expected tag cendoryx-%s:0.2.0, got %v", v, fd.tagged)
		}
	}
	if len(fd.detached) != 1 || !strings.Contains(strings.Join(fd.detached[0], " "), "compose-self-up") {
		t.Fatalf("expected RunDetached compose-self-up, got %+v", fd.detached)
	}

	avail, toVer := eng.RollbackAvailable()
	if !avail || toVer != "0.1.0" {
		t.Fatalf("RollbackAvailable = (%v, %q), want (true, 0.1.0)", avail, toVer)
	}

	rbRun, err := eng.Rollback(context.Background(), "rollback")
	if err != nil || rbRun.Status != "succeeded" {
		t.Fatalf("docker Rollback = %+v, err=%v", rbRun, err)
	}
	gotEnv, _ := os.ReadFile(envPath)
	if !strings.Contains(string(gotEnv), "CENDORYX_API_IMAGE=cendoryx-api:0.1.0") ||
		!strings.Contains(string(gotEnv), "CENDORYX_WEB_IMAGE=cendoryx-web:0.1.0") {
		t.Fatalf("env after manual rollback =\n%s", string(gotEnv))
	}
	if availAfter, _ := eng.RollbackAvailable(); availAfter {
		t.Fatal("expected RollbackAvailable == false after manual docker rollback")
	}
}

// This is the default Compose install: .env leaves the three image overrides commented out
// and Compose supplies the defaults. A manual rollback must still be available afterwards.
func TestDockerManualRollbackWithDefaultComposeEnv(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := license.ParseKeyRing("r1:" + base64.StdEncoding.EncodeToString(pub))
	if err != nil {
		t.Fatal(err)
	}

	variants := []string{"api", "web", "migrate"}
	digests := map[string]string{}
	var artifacts []release.ArtifactSpec
	for i, v := range variants {
		sumHex := strings.Repeat(fmt.Sprintf("%x", i+1), 64)
		dgst := "sha256:" + sumHex
		ref := fmt.Sprintf("ghcr.io/cendoryx/cendoryx-%s@%s", v, dgst)
		digests[ref] = dgst
		artifacts = append(artifacts, release.ArtifactSpec{
			OS: "linux", Arch: "multi", Variant: v, Kind: "docker",
			Filename: ref, Digest: dgst, SHA256: sumHex,
		})
	}
	bundle := buildDockerBundle(t, priv, "0.2.0", artifacts, nil)

	tmpDir := t.TempDir()
	envPath := filepath.Join(tmpDir, ".env")
	_ = os.WriteFile(envPath, []byte(
		"CENDORYX_MIGRATOR_DB_PASSWORD=dev\n"+
			"# Optional pinned image overrides (managed automatically by the updater sidecar).\n"+
			"# CENDORYX_API_IMAGE=cendoryx-api:local\n"+
			"# CENDORYX_WEB_IMAGE=cendoryx-web:local\n"+
			"# CENDORYX_MIGRATE_IMAGE=cendoryx-migrate:local\n",
	), 0o600)

	var verMu sync.Mutex
	activeVer := "0.1.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			_, _ = w.Write([]byte(`{"status":"ready"}`))
			return
		}
		verMu.Lock()
		v := activeVer
		verMu.Unlock()
		_, _ = fmt.Fprintf(w, `{"version":%q}`, v)
	}))
	defer srv.Close()

	fd := &fakeDocker{
		digests: digests,
		// What `docker compose config` renders for a default installation.
		composeImages: map[string]string{
			"CENDORYX_API_IMAGE":     "cendoryx-api:0.1.0",
			"CENDORYX_WEB_IMAGE":     "cendoryx-web:0.1.0",
			"CENDORYX_MIGRATE_IMAGE": "cendoryx-migrate:0.1.0",
			"CENDORYX_UPDATER_IMAGE": "cendoryx-updater:0.1.0",
		},
		onComposeUp: func(c composeUpCall) {
			for _, s := range c.services {
				if s != "api" {
					continue
				}
				raw, _ := os.ReadFile(envPath)
				verMu.Lock()
				if strings.Contains(string(raw), "CENDORYX_API_IMAGE=ghcr.io/") {
					activeVer = "0.2.0"
				} else if strings.Contains(string(raw), "CENDORYX_API_IMAGE=cendoryx-api:0.1.0") {
					activeVer = "0.1.0"
				}
				verMu.Unlock()
			}
		},
	}

	cfg := updater.Config{
		Product:        release.ProductCendoryx,
		AuthToken:      "docker-default-env-token-123456",
		DataDir:        tmpDir,
		ReadyURL:       srv.URL + "/readyz",
		VersionURL:     srv.URL + "/v1/version",
		Mode:           "docker",
		ComposeFile:    filepath.Join(tmpDir, "compose.prod.yml"),
		EnvFile:        envPath,
		ImageAllowlist: []string{"ghcr.io/cendoryx/"},
		HealthTimeout:  2 * time.Second,
	}
	eng := updater.NewEngine(cfg, kr, nil)
	eng.SetDockerRunner(fd)
	eng.SetSkipDBForTest(true)

	run, err := eng.ApplyBundle(context.Background(), bytes.NewReader(bundle), int64(len(bundle)), "default-env.zip", "manual", "0.1.0", nil)
	if err != nil || run.Status != "succeeded" {
		t.Fatalf("ApplyBundle = %+v, err=%v", run, err)
	}
	if fd.composeImagesCalls != 1 {
		t.Fatalf("compose images resolved %d times, want 1", fd.composeImagesCalls)
	}
	prev, _ := os.ReadFile(filepath.Join(tmpDir, "prev-images.env"))
	if !strings.Contains(string(prev), "CENDORYX_API_IMAGE=cendoryx-api:0.1.0") ||
		!strings.Contains(string(prev), "CENDORYX_WEB_IMAGE=cendoryx-web:0.1.0") {
		t.Fatalf("prev-images.env does not hold the Compose defaults:\n%s", string(prev))
	}

	avail, toVer := eng.RollbackAvailable()
	if !avail || toVer != "0.1.0" {
		t.Fatalf("RollbackAvailable = (%v, %q), want (true, 0.1.0)", avail, toVer)
	}

	rbRun, err := eng.Rollback(context.Background(), "rollback")
	if err != nil || rbRun.Status != "succeeded" {
		t.Fatalf("docker Rollback = %+v, err=%v", rbRun, err)
	}
	gotEnv, _ := os.ReadFile(envPath)
	if !strings.Contains(string(gotEnv), "CENDORYX_API_IMAGE=cendoryx-api:0.1.0") ||
		!strings.Contains(string(gotEnv), "CENDORYX_WEB_IMAGE=cendoryx-web:0.1.0") {
		t.Fatalf("env after manual rollback =\n%s", string(gotEnv))
	}
}

// The real runner must ask Compose which image each service actually resolves to; a wrong
// invocation (or an unsupported --images --format) would leave default installs unable to roll back.
func TestCLIDockerRunnerComposeImages(t *testing.T) {
	tmpDir := t.TempDir()
	composePath := filepath.Join(tmpDir, "compose.prod.yml")
	envPath := filepath.Join(tmpDir, ".env")
	_ = os.WriteFile(composePath, []byte(
		"services:\n"+
			"  api:\n    image: ${CENDORYX_API_IMAGE:-cendoryx-api:local}\n"+
			"  web:\n    image: ${CENDORYX_WEB_IMAGE:-cendoryx-web:local}\n"+
			"  migrate:\n    image: ${CENDORYX_MIGRATE_IMAGE:-cendoryx-migrate:local}\n"+
			"  updater:\n    image: ${CENDORYX_UPDATER_IMAGE:-cendoryx-updater:local}\n",
	), 0o600)
	_ = os.WriteFile(envPath, []byte("CENDORYX_WEB_IMAGE=cendoryx-web:0.1.0\n"), 0o600)

	got, err := (&updater.CLIDockerRunner{}).ComposeImages(context.Background(), composePath, envPath)
	if err != nil {
		t.Fatalf("ComposeImages: %v", err)
	}
	want := map[string]string{
		"CENDORYX_API_IMAGE":     "cendoryx-api:local",
		"CENDORYX_WEB_IMAGE":     "cendoryx-web:0.1.0",
		"CENDORYX_MIGRATE_IMAGE": "cendoryx-migrate:local",
		"CENDORYX_UPDATER_IMAGE": "cendoryx-updater:local",
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("ComposeImages[%s] = %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
}

// A Compose file with an obsolete `version` attribute still renders, with the warning on
// stderr. Folding stderr into the JSON made that warning fail the snapshot and cancel the
// update, so a deterministic docker shim emits both streams.
func composeImagesShim(t *testing.T, stdout, stderr string, exit int) {
	t.Helper()
	shim := t.TempDir()
	if runtime.GOOS == "windows" {
		body := "@echo off\r\n"
		if stderr != "" {
			body += "echo " + stderr + " 1>&2\r\n"
		}
		body += "echo " + stdout + "\r\n"
		body += fmt.Sprintf("exit /b %d\r\n", exit)
		_ = os.WriteFile(filepath.Join(shim, "docker.bat"), []byte(body), 0o755)
	} else {
		body := "#!/bin/sh\n"
		if stderr != "" {
			body += "echo " + stderr + " >&2\n"
		}
		body += "echo '" + stdout + "'\n"
		body += fmt.Sprintf("exit %d\n", exit)
		_ = os.WriteFile(filepath.Join(shim, "docker"), []byte(body), 0o755)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestCLIDockerRunnerComposeImagesIgnoresStderrWarnings(t *testing.T) {
	composeImagesShim(t,
		`{"services":{"api":{"image":"cendoryx-api:0.1.0"},"web":{"image":"cendoryx-web:0.1.0"},"migrate":{"image":"cendoryx-migrate:0.1.0"},"updater":{"image":"cendoryx-updater:0.1.0"}}}`,
		"warning: the attribute `version` is obsolete, it will be ignored", 0)

	got, err := (&updater.CLIDockerRunner{}).ComposeImages(context.Background(), "compose.prod.yml", ".env")
	if err != nil {
		t.Fatalf("ComposeImages with a stderr warning: %v", err)
	}
	if got["CENDORYX_API_IMAGE"] != "cendoryx-api:0.1.0" || got["CENDORYX_WEB_IMAGE"] != "cendoryx-web:0.1.0" {
		t.Fatalf("ComposeImages = %v", got)
	}
}

func TestCLIDockerRunnerComposeImagesReportsStderrOnFailure(t *testing.T) {
	composeImagesShim(t, "", "no such file: compose.prod.yml", 1)

	_, err := (&updater.CLIDockerRunner{}).ComposeImages(context.Background(), "compose.prod.yml", ".env")
	if err == nil || !strings.Contains(err.Error(), "no such file: compose.prod.yml") {
		t.Fatalf("ComposeImages error = %v, want it to carry the Compose stderr", err)
	}
}

func TestLoadConfigNonLoopbackOnlyInDocker(t *testing.T) {
	clearUpdaterEnv := func(t *testing.T) {
		t.Helper()
		for _, kv := range os.Environ() {
			k, _, _ := strings.Cut(kv, "=")
			if strings.HasPrefix(k, "CENDORYX_UPDATER_") || k == "CENDORYX_RELEASE_PUBLIC_KEYS" {
				t.Setenv(k, "")
			}
		}
		// Hermetic: never read a host-installed updater.conf (ACL-denied or stale).
		empty := filepath.Join(t.TempDir(), "updater.conf")
		if err := os.WriteFile(empty, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CENDORYX_UPDATER_CONFIG", empty)
	}

	clearUpdaterEnv(t)
	t.Setenv("CENDORYX_UPDATER_MODE", "native")
	t.Setenv("CENDORYX_UPDATER_LISTEN_ADDR", "0.0.0.0:18910")
	t.Setenv("CENDORYX_UPDATER_TOKEN", "0123456789abcdef")
	t.Setenv("CENDORYX_UPDATER_DATA_DIR", t.TempDir())
	t.Setenv("CENDORYX_UPDATER_BIN_DIR", t.TempDir())
	t.Setenv("CENDORYX_UPDATER_MIGRATIONS_DIR", t.TempDir())
	t.Setenv("CENDORYX_UPDATER_DATABASE_URL", "postgres://x")
	t.Setenv("CENDORYX_UPDATER_READY_URL", "http://127.0.0.1:8080/readyz")
	t.Setenv("CENDORYX_UPDATER_VERSION_URL", "http://127.0.0.1:8080/v1/version")
	if _, _, err := updater.LoadConfig(""); err == nil {
		t.Fatal("expected native mode to reject 0.0.0.0 listen address")
	}

	clearUpdaterEnv(t)
	t.Setenv("CENDORYX_UPDATER_MODE", "docker")
	t.Setenv("CENDORYX_UPDATER_LISTEN_ADDR", "0.0.0.0:18910")
	t.Setenv("CENDORYX_UPDATER_TOKEN", "0123456789abcdef")
	t.Setenv("CENDORYX_UPDATER_DATA_DIR", t.TempDir())
	t.Setenv("CENDORYX_UPDATER_READY_URL", "http://api:8080/readyz")
	t.Setenv("CENDORYX_UPDATER_VERSION_URL", "http://api:8080/v1/version")
	if _, _, err := updater.LoadConfig(""); err == nil {
		t.Fatal("expected docker mode without compose/env/allowlist to fail")
	}

	t.Setenv("CENDORYX_UPDATER_DOCKER_COMPOSE_FILE", "/opt/cendoryx/deploy/compose.prod.yml")
	t.Setenv("CENDORYX_UPDATER_ENV_FILE", "/opt/cendoryx/deploy/.env")
	t.Setenv("CENDORYX_UPDATER_IMAGE_ALLOWLIST", " ghcr.io/cendoryx/ , registry.local/ ")
	got, _, err := updater.LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig docker failed: %v", err)
	}
	if got.ListenAddr != "0.0.0.0:18910" || len(got.ImageAllowlist) != 2 || got.ImageAllowlist[0] != "ghcr.io/cendoryx/" || got.ImageAllowlist[1] != "registry.local/" {
		t.Fatalf("LoadConfig docker got = %+v", got)
	}
}
