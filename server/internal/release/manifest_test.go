package release_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/apkinfo"
	"github.com/cendoryx/cendoryx/server/internal/apkinfo/apkinfotest"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

func genTestReleaseKeys(t *testing.T, keyID string) (ed25519.PrivateKey, license.KeyRing) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	spec := keyID + ":" + base64.StdEncoding.EncodeToString(pub)
	kr, err := license.ParseKeyRing(spec)
	if err != nil {
		t.Fatal(err)
	}
	return priv, kr
}

func writeTestArtifact(t *testing.T, dir, name string, data []byte) release.ArtifactSpec {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return release.ArtifactSpec{
		OS:        "linux",
		Arch:      "amd64",
		Variant:   "online",
		Kind:      "tar.gz",
		Filename:  name,
		SizeBytes: int64(len(data)),
		SHA256:    hex.EncodeToString(sum[:]),
	}
}

func TestSignVerifyAndTamperRejection(t *testing.T) {
	priv, kr := genTestReleaseKeys(t, "r1")
	dir := t.TempDir()

	cert := apkinfotest.Cert()
	apkBytes := apkinfotest.APK(apkinfotest.Manifest("id.cendoryx.agent", 5, "0.2.0"), apkinfotest.SigningBlock(cert, apkinfotest.SchemeV3))
	apkInfo, err := apkinfo.Parse(bytesReaderAt(apkBytes), int64(len(apkBytes)))
	if err != nil {
		t.Fatal(err)
	}
	apkSpec := writeTestArtifact(t, dir, "cendoryx-agent-0.2.0.apk", apkBytes)
	apkSpec.OS = "android"
	apkSpec.Arch = "universal"
	apkSpec.Variant = "release"
	apkSpec.Kind = "apk"

	tgzSpec := writeTestArtifact(t, dir, "cendoryx-0.2.0-linux-amd64-online.tar.gz", []byte("tgz-payload-ok"))

	m := release.Manifest{
		FormatVersion:  release.FormatVersion,
		Product:        release.ProductCendoryx,
		Version:        "0.2.0",
		Channel:        release.ChannelPilot,
		MinFromVersion: "0.1.0",
		ReleasedAt:     "2026-11-23T12:00:00Z",
		Notes:          "Pilot release 0.2.0",
		Android: &release.AndroidMeta{
			Package:           apkInfo.Package,
			VersionCode:       apkInfo.VersionCode,
			VersionName:       apkInfo.VersionName,
			SignatureChecksum: apkInfo.SignatureChecksum(),
		},
		Artifacts: []release.ArtifactSpec{tgzSpec, apkSpec},
	}

	signed, err := release.SignManifest(m, "r1", priv)
	if err != nil {
		t.Fatalf("SignManifest: %v", err)
	}
	if err := release.VerifyManifest(signed, kr); err != nil {
		t.Fatalf("VerifyManifest: %v", err)
	}
	if err := release.VerifyArtifactsDir(signed, dir); err != nil {
		t.Fatalf("VerifyArtifactsDir: %v", err)
	}

	// Empty keyring fails closed.
	if err := release.VerifyManifest(signed, nil); !errors.Is(err, release.ErrNoReleaseKey) {
		t.Fatalf("empty keyring err = %v, want ErrNoReleaseKey", err)
	}

	// Tampering manifest version/notes/channel must fail signature verification.
	tampered := signed
	tampered.Notes = "tampered notes"
	if err := release.VerifyManifest(tampered, kr); !errors.Is(err, release.ErrInvalidSignature) {
		t.Fatalf("tampered notes err = %v, want ErrInvalidSignature", err)
	}

	// Tampering JSON round-trip artifact sha256 fails signature.
	raw, _ := json.Marshal(signed)
	var decoded release.Manifest
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	decoded.Artifacts[0].SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	if err := release.VerifyManifest(decoded, kr); !errors.Is(err, release.ErrInvalidSignature) {
		t.Fatalf("tampered artifact hash err = %v, want ErrInvalidSignature", err)
	}

	// Unknown key_id rejected.
	wrongKey := signed
	wrongSig := *signed.Signature
	wrongSig.KeyID = "r99"
	wrongKey.Signature = &wrongSig
	if err := release.VerifyManifest(wrongKey, kr); !errors.Is(err, release.ErrUnknownKey) {
		t.Fatalf("unknown key_id err = %v, want ErrUnknownKey", err)
	}

	// Modifying artifact file on disk fails VerifyArtifactsDir.
	if err := os.WriteFile(filepath.Join(dir, "cendoryx-0.2.0-linux-amd64-online.tar.gz"), []byte("corrupt-payload!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := release.VerifyArtifactsDir(signed, dir); !errors.Is(err, release.ErrArtifactMismatch) {
		t.Fatalf("corrupted file err = %v, want ErrArtifactMismatch", err)
	}
}

func TestArtifactPathTraversalAndAPKMetadataMismatchRejected(t *testing.T) {
	priv, kr := genTestReleaseKeys(t, "r1")
	dir := t.TempDir()

	cert := apkinfotest.Cert()
	apkBytes := apkinfotest.APK(apkinfotest.Manifest("id.cendoryx.agent", 3, "0.2.0"), apkinfotest.SigningBlock(cert, apkinfotest.SchemeV3))
	apkSpec := writeTestArtifact(t, dir, "cendoryx-agent.apk", apkBytes)
	apkSpec.OS = "android"
	apkSpec.Arch = "universal"
	apkSpec.Variant = "release"
	apkSpec.Kind = "apk"

	// Claim version_code 99 in manifest while APK inside is 3 -> VerifyArtifactsDir must reject.
	badManifest := release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductCendoryx,
		Version:       "0.2.0",
		Channel:       release.ChannelStable,
		ReleasedAt:    "2026-11-23T12:00:00Z",
		Android: &release.AndroidMeta{
			Package:           "id.cendoryx.agent",
			VersionCode:       99,
			VersionName:       "0.2.0",
			SignatureChecksum: "wrong-checksum",
		},
		Artifacts: []release.ArtifactSpec{apkSpec},
	}
	signedBad, err := release.SignManifest(badManifest, "r1", priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := release.VerifyManifest(signedBad, kr); err != nil {
		t.Fatal(err)
	}
	if err := release.VerifyArtifactsDir(signedBad, dir); !errors.Is(err, release.ErrArtifactMismatch) {
		t.Fatalf("APK metadata mismatch err = %v, want ErrArtifactMismatch", err)
	}

	// Path traversal filename rejected at SignManifest / VerifyManifest.
	traversal := badManifest
	traversal.Android = nil
	traversal.Artifacts[0].Filename = "../evil.tgz"
	if _, err := release.SignManifest(traversal, "r1", priv); err == nil {
		t.Fatal("expected SignManifest to reject traversal filename")
	}
}

func TestManifestDockerArchiveValidation(t *testing.T) {
	priv, kr := genTestReleaseKeys(t, "r1")
	dir := t.TempDir()

	archiveName := "cendoryx-docker-api-0.2.0-linux-amd64.tar.gz"
	archiveSpec := writeTestArtifact(t, dir, archiveName, []byte("docker-tar-gz-bytes"))
	imgDigest := "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	archiveSpec.Kind = "docker-archive"
	archiveSpec.Variant = "api"
	archiveSpec.Digest = imgDigest

	inferred, err := release.InferArtifactSpec(filepath.Join(dir, archiveName))
	if err != nil {
		t.Fatalf("InferArtifactSpec: %v", err)
	}
	if inferred.Kind != "docker-archive" || inferred.OS != "linux" || inferred.Arch != "amd64" || inferred.Variant != "api" {
		t.Fatalf("InferArtifactSpec = %+v", inferred)
	}

	ociDigest := "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	m := release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductCendoryx,
		Version:       "0.2.0",
		Channel:       release.ChannelStable,
		ReleasedAt:    "2026-11-27T12:00:00Z",
		Artifacts: []release.ArtifactSpec{
			{
				OS:       "linux",
				Arch:     "multi",
				Variant:  "api",
				Kind:     "docker",
				Filename: "ghcr.io/cendoryx/cendoryx-api@" + ociDigest,
				Digest:   ociDigest,
			},
			archiveSpec,
		},
	}
	signed, err := release.SignManifest(m, "r1", priv)
	if err != nil {
		t.Fatalf("SignManifest: %v", err)
	}
	if err := release.VerifyManifest(signed, kr); err != nil {
		t.Fatalf("VerifyManifest: %v", err)
	}
	if err := release.VerifyArtifactsDir(signed, dir); err != nil {
		t.Fatalf("VerifyArtifactsDir: %v", err)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*release.ArtifactSpec)
	}{
		{"missing digest", func(a *release.ArtifactSpec) { a.Digest = "" }},
		{"bad digest", func(a *release.ArtifactSpec) { a.Digest = "sha256:short" }},
		{"bad sha256", func(a *release.ArtifactSpec) { a.SHA256 = "abc" }},
		{"zero size", func(a *release.ArtifactSpec) { a.SizeBytes = 0 }},
		{"empty arch", func(a *release.ArtifactSpec) { a.Arch = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := m
			specCopy := archiveSpec
			tc.mutate(&specCopy)
			bad.Artifacts = []release.ArtifactSpec{specCopy}
			if err := release.ValidateManifest(bad); err == nil {
				t.Fatalf("ValidateManifest accepted %s", tc.name)
			}
		})
	}
}

type sliceReaderAt []byte

func (b sliceReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(b)) {
		return 0, errors.New("eof")
	}
	return copy(p, b[off:]), nil
}

func bytesReaderAt(b []byte) sliceReaderAt { return sliceReaderAt(b) }

func TestManifestSemver200AndPathSafety(t *testing.T) {
	priv, kr := genTestReleaseKeys(t, "r1")
	dir := t.TempDir()
	art := writeTestArtifact(t, dir, "cendoryx-1.2.3-linux-amd64.tar.gz", []byte("pkg"))

	// Valid SemVer 2.0.0 versions (including prerelease & +build) must pass canonicalization and signing.
	for _, validVer := range []string{"1.2.3", "v1.2.3", "1.2.3-rc.10", "1.2.3-alpha.1+build.42", "0.0.1+exp.sha.5114f85"} {
		m := release.Manifest{
			FormatVersion: release.FormatVersion,
			Product:       release.ProductCendoryx,
			Version:       validVer,
			Channel:       release.ChannelStable,
			ReleasedAt:    "2026-12-09T12:00:00Z",
			Notes:         strings.Repeat("n", 8192),
			Artifacts:     []release.ArtifactSpec{art},
		}
		signed, err := release.SignManifest(m, "r1", priv)
		if err != nil {
			t.Fatalf("SignManifest(%q): %v", validVer, err)
		}
		if err := release.VerifyManifest(signed, kr); err != nil {
			t.Fatalf("VerifyManifest(%q): %v", validVer, err)
		}
	}

	// Path traversal, whitespace, and malformed versions must be rejected.
	for _, badVer := range []string{
		"",
		"../1.0.0",
		"1.0.0/../../etc",
		`1.0.0\..\evil`,
		"1.0.0..1",
		"1.0.0-rc..1",
		" 1.0.0",
		"1.0.0 ",
		"1.0.0 evil",
		"1.0.0\n",
		"01.0.0",
		"1.0",
		"1.0.0-",
		"1.0.0+",
		"1.0.0-01",
		"1.0.0-.1",
		"dev",
	} {
		m := release.Manifest{
			FormatVersion: release.FormatVersion,
			Product:       release.ProductCendoryx,
			Version:       badVer,
			Channel:       release.ChannelStable,
			ReleasedAt:    "2026-12-09T12:00:00Z",
			Artifacts:     []release.ArtifactSpec{art},
		}
		if err := release.ValidateManifest(m); err == nil {
			t.Fatalf("ValidateManifest unexpectedly accepted unsafe/invalid version %q", badVer)
		}
	}

	// Release notes exceeding 8192 chars must be rejected.
	tooLongNotes := release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductCendoryx,
		Version:       "1.2.3",
		Channel:       release.ChannelStable,
		ReleasedAt:    "2026-12-09T12:00:00Z",
		Notes:         strings.Repeat("n", 8193),
		Artifacts:     []release.ArtifactSpec{art},
	}
	if err := release.ValidateManifest(tooLongNotes); err == nil {
		t.Fatal("ValidateManifest unexpectedly accepted release_notes > 8192 chars")
	}

	// SemVer 2.0.0 ordering rules: +build ignored, numeric > lexicographical, stable > prerelease.
	cmpCases := []struct {
		a, b string
		want int
	}{
		{"1.0.0+build.1", "1.0.0+build.2", 0},
		{"1.0.0", "1.0.0+20130313", 0},
		{"1.0.0-rc.10", "1.0.0-rc.2", 1},
		{"1.0.0-rc.2", "1.0.0-rc.10", -1},
		{"1.0.0", "1.0.0-rc.1", 1},
		{"1.0.0-1", "1.0.0-alpha", -1},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1},
		{"1.0.0-alpha.beta", "1.0.0-beta", -1},
		{"1.0.0-beta", "1.0.0-beta.2", -1},
		{"1.0.0-beta.2", "1.0.0-beta.11", -1},
		{"1.0.0-beta.11", "1.0.0-rc.1", -1},
		{"1.0.0-rc.1+b1", "1.0.0-rc.1+b99", 0},
		{"v1.2.3", "1.2.3", 0},
	}
	for _, tc := range cmpCases {
		got, ok := release.CompareSemver(tc.a, tc.b)
		if !ok || got != tc.want {
			t.Fatalf("CompareSemver(%q, %q) = (%d, %v), want (%d, true)", tc.a, tc.b, got, ok, tc.want)
		}
	}
}
