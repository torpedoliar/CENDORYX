package apkinfo_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/apkinfo"
	"github.com/cendoryx/cendoryx/server/internal/apkinfo/apkinfotest"
)

func parseBytes(b []byte) (apkinfo.Info, error) {
	return apkinfo.Parse(bytes.NewReader(b), int64(len(b)))
}

func TestParseReadsManifestAndSigningCertificate(t *testing.T) {
	cert := apkinfotest.Cert()
	for _, scheme := range []uint32{apkinfotest.SchemeV2, apkinfotest.SchemeV3} {
		raw := apkinfotest.APK(apkinfotest.Manifest("id.cendoryx.agent", 42, "1.4.2"), apkinfotest.SigningBlock(cert, scheme))
		info, err := parseBytes(raw)
		if err != nil {
			t.Fatalf("scheme %x: %v", scheme, err)
		}
		if info.Package != "id.cendoryx.agent" || info.VersionCode != 42 || info.VersionName != "1.4.2" {
			t.Fatalf("manifest = %+v", info)
		}
		sum := sha256.Sum256(cert)
		if info.SignatureChecksum() != base64.RawURLEncoding.EncodeToString(sum[:]) {
			t.Fatalf("checksum = %s", info.SignatureChecksum())
		}
		if info.SigningCertSHA256Hex() != hex.EncodeToString(sum[:]) {
			t.Fatalf("hex = %s", info.SigningCertSHA256Hex())
		}
	}
}

func TestParseExtractsSDKABIsAndLauncherActivity(t *testing.T) {
	apk, cert := apkinfotest.SignedLaunchable("com.sli.qc", 12, "2.0.0", 26, 34, "x86_64", "arm64-v8a")
	info, err := parseBytes(apk)
	if err != nil {
		t.Fatalf("parse launchable: %v", err)
	}
	if info.MinSDK == nil || *info.MinSDK != 26 || info.TargetSDK == nil || *info.TargetSDK != 34 {
		t.Fatalf("sdk = (%v, %v), want (26, 34)", info.MinSDK, info.TargetSDK)
	}
	if !info.HasLauncherActivity {
		t.Fatalf("expected HasLauncherActivity = true")
	}
	if len(info.SupportedABIs) != 2 || info.SupportedABIs[0] != "arm64-v8a" || info.SupportedABIs[1] != "x86_64" {
		t.Fatalf("abis = %v, want [arm64-v8a x86_64]", info.SupportedABIs)
	}
	if info.Scheme != 3 {
		t.Fatalf("scheme = %d, want 3", info.Scheme)
	}
	sum := sha256.Sum256(cert)
	if info.SigningCertSHA256Hex() != hex.EncodeToString(sum[:]) {
		t.Fatalf("cert hex mismatch")
	}

	disabledManifest := apkinfotest.ManifestWithOptions("com.sli.disabled", 1, "1.0", apkinfotest.ManifestOptions{
		MinSDK: 26, HasLauncherActivity: true, ActivityDisabled: true,
	})
	disabledInfo, err := parseBytes(apkinfotest.APK(disabledManifest, apkinfotest.SigningBlock(cert, apkinfotest.SchemeV2)))
	if err != nil {
		t.Fatalf("parse disabled: %v", err)
	}
	if disabledInfo.HasLauncherActivity {
		t.Fatalf("disabled launcher activity must not be marked launchable")
	}

	unexportedManifest := apkinfotest.ManifestWithOptions("com.sli.private", 1, "1.0", apkinfotest.ManifestOptions{
		MinSDK: 26, HasLauncherActivity: true, ActivityUnexported: true,
	})
	unexportedInfo, err := parseBytes(apkinfotest.APK(unexportedManifest, apkinfotest.SigningBlock(cert, apkinfotest.SchemeV2)))
	if err != nil {
		t.Fatalf("parse unexported: %v", err)
	}
	if unexportedInfo.HasLauncherActivity {
		t.Fatalf("unexported launcher activity must not be marked launchable")
	}
}

func TestParseRejectsUnsignedAndJunk(t *testing.T) {
	if _, err := parseBytes(apkinfotest.APK(apkinfotest.Manifest("id.example", 1, "1"), nil)); !errors.Is(err, apkinfo.ErrUnsigned) {
		t.Fatalf("unsigned: %v", err)
	}
	if _, err := parseBytes([]byte("not a zip at all")); !errors.Is(err, apkinfo.ErrNotAPK) {
		t.Fatalf("junk: %v", err)
	}
	var z bytes.Buffer
	zw := zip.NewWriter(&z)
	f, _ := zw.Create("readme.txt")
	_, _ = f.Write([]byte("hi"))
	_ = zw.Close()
	if _, err := parseBytes(z.Bytes()); !errors.Is(err, apkinfo.ErrNotAPK) {
		t.Fatalf("zip without manifest: %v", err)
	}
	bad := apkinfotest.APK([]byte("garbage manifest"), apkinfotest.SigningBlock(apkinfotest.Cert(), apkinfotest.SchemeV2))
	if _, err := parseBytes(bad); !errors.Is(err, apkinfo.ErrNotAPK) {
		t.Fatalf("bad manifest: %v", err)
	}
}

// The real debug build: the checksum equals what apksigner reports for its signer
// (`apksigner verify --print-certs`, "Signer #1 certificate SHA-256 digest"). Skipped when
// the agent has not been built on this machine, or when this machine's debug key is not
// the recorded one (override with CENDORYX_TEST_APK_CERT_SHA256).
func TestDebugAgentAPKMatchesApksigner(t *testing.T) {
	path := filepath.Join("..", "..", "..", "agent-android", "app", "build", "outputs", "apk", "debug", "app-debug.apk")
	want := os.Getenv("CENDORYX_TEST_APK_CERT_SHA256")
	if want == "" {
		want = "25df28c036a548e58ee52fb99a2a1d1289fbe665025ad6c453e74aa6fe3420bc"
	}
	f, err := os.Open(path)
	if err != nil {
		t.Skip("no debug agent build: " + err.Error())
	}
	defer f.Close()
	st, _ := f.Stat()
	info, err := apkinfo.Parse(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	if info.Package != "id.cendoryx.agent" || info.VersionCode < 1 {
		t.Fatalf("manifest = %+v", info)
	}
	got := hex.EncodeToString(info.SigningCertSHA256[:])
	if got != want {
		t.Skipf("debug key on this machine differs from the recorded one (%s)", got)
	}
	raw, _ := hex.DecodeString(want)
	if info.SignatureChecksum() != base64.RawURLEncoding.EncodeToString(raw) {
		t.Fatalf("checksum = %s", info.SignatureChecksum())
	}
}
